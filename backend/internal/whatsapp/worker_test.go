package whatsapp

import (
	"context"
	"errors"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"catetin-backend/internal/ai"
	"catetin-backend/internal/workspaces"
)

// --- fakes -----------------------------------------------------------------

type fakeInboundRow struct {
	msg    InboundMessage
	status string // pending | processing | done | failed
}

type markCall struct {
	wamid  string
	done   bool
	reason string
	retry  bool
}

// fakeInbound implements the ClaimNext rule of the real store: the oldest
// pending message whose sender has nothing in flight.
type fakeInbound struct {
	mu       sync.Mutex
	rows     []*fakeInboundRow
	marks    []markCall
	claimErr error
	doneErr  error
	requeues int
	purges   int
}

func (f *fakeInbound) add(m InboundMessage) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.rows = append(f.rows, &fakeInboundRow{msg: m, status: "pending"})
}

func (f *fakeInbound) Enqueue(_ context.Context, m InboundMessage) (bool, error) {
	f.add(m)
	return true, nil
}

func (f *fakeInbound) ClaimNext(context.Context) (InboundMessage, bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.claimErr != nil {
		return InboundMessage{}, false, f.claimErr
	}
	busy := map[string]bool{}
	for _, r := range f.rows {
		if r.status == "processing" {
			busy[r.msg.FromPhone] = true
		}
	}
	pending := []*fakeInboundRow{}
	for _, r := range f.rows {
		if r.status == "pending" && !busy[r.msg.FromPhone] {
			pending = append(pending, r)
		}
	}
	if len(pending) == 0 {
		return InboundMessage{}, false, nil
	}
	sort.SliceStable(pending, func(i, j int) bool { return pending[i].msg.ReceivedAt.Before(pending[j].msg.ReceivedAt) })
	r := pending[0]
	r.status = "processing"
	r.msg.Attempts++
	return r.msg, true, nil
}

func (f *fakeInbound) find(m InboundMessage) *fakeInboundRow {
	for _, r := range f.rows {
		if r.msg.ID == m.ID && r.status == "processing" && r.msg.Attempts == m.Attempts {
			return r
		}
	}
	return nil
}

func (f *fakeInbound) MarkDone(ctx context.Context, m InboundMessage) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return err
	}
	f.marks = append(f.marks, markCall{wamid: m.WAMID, done: true})
	if f.doneErr != nil {
		return f.doneErr
	}
	r := f.find(m)
	if r == nil {
		return ErrClaimLost
	}
	r.status = "done"
	return nil
}

func (f *fakeInbound) MarkFailed(ctx context.Context, m InboundMessage, reason string, retry bool) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return err
	}
	f.marks = append(f.marks, markCall{wamid: m.WAMID, reason: reason, retry: retry})
	r := f.find(m)
	if r == nil {
		return ErrClaimLost
	}
	if retry && r.msg.Attempts < maxAttempts {
		r.status = "pending"
	} else {
		r.status = "failed"
	}
	return nil
}

func (f *fakeInbound) RequeueStale(context.Context, time.Time) (int, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.requeues++
	return 0, nil
}

func (f *fakeInbound) PurgeBefore(context.Context, time.Time) (int, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.purges++
	return 0, nil
}

func (f *fakeInbound) status(id string) string {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, r := range f.rows {
		if r.msg.ID == id {
			return r.status
		}
	}
	return ""
}

func (f *fakeInbound) markList() []markCall {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]markCall(nil), f.marks...)
}

type sentText struct{ to, body, replyTo string }

type fakeSender struct {
	mu       sync.Mutex
	sent     []sentText
	attempts int
	err      error
	// hang makes every send block until its context ends.
	hang      bool
	deadlines []time.Duration
}

func (f *fakeSender) SendText(ctx context.Context, to, body, replyTo string) error {
	f.mu.Lock()
	f.attempts++
	if dl, ok := ctx.Deadline(); ok {
		f.deadlines = append(f.deadlines, time.Until(dl))
	} else {
		f.deadlines = append(f.deadlines, -1)
	}
	hang := f.hang
	f.mu.Unlock()
	if hang {
		<-ctx.Done()
		return ctx.Err()
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.err != nil {
		return f.err
	}
	f.sent = append(f.sent, sentText{to, body, replyTo})
	return nil
}

func (f *fakeSender) list() []sentText {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]sentText(nil), f.sent...)
}

type usageRow struct {
	userID, channel, kind, provider, status string
	at                                      time.Time
}

type fakeUsage struct {
	mu      sync.Mutex
	now     func() time.Time
	rows    []usageRow
	replied map[string]time.Time
}

func (f *fakeUsage) Count(_ context.Context, userID, channel, kind string, since time.Time) (int, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	n := 0
	for _, r := range f.rows {
		if r.userID == userID && r.channel == channel && r.kind == kind && r.status == "ok" && !r.at.Before(since) {
			n++
		}
	}
	return n, nil
}

func (f *fakeUsage) Record(_ context.Context, userID, channel, kind, provider, status string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.rows = append(f.rows, usageRow{userID, channel, kind, provider, status, f.now()})
	return nil
}

func (f *fakeUsage) ShouldReplyUnregistered(_ context.Context, phone string, now time.Time) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	last, ok := f.replied[phone]
	if ok && !last.Before(now.Add(-24*time.Hour)) {
		return false, nil
	}
	f.replied[phone] = now
	return true, nil
}

// fakeMemberCheck is the harness membership check: every user is a member
// unless notMember or err is set.
type fakeMemberCheck struct {
	mu        sync.Mutex
	notMember bool
	err       error
	calls     int
}

func (f *fakeMemberCheck) RequireMembership(_ context.Context, ws, user string) (workspaces.Member, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls++
	if f.err != nil {
		return workspaces.Member{}, f.err
	}
	if f.notMember {
		return workspaces.Member{}, workspaces.ErrNotFound
	}
	return workspaces.Member{WorkspaceID: ws, UserID: user}, nil
}

// fakeSessionPurger counts PurgeExpired calls.
type fakeSessionPurger struct {
	mu    sync.Mutex
	calls int
}

func (f *fakeSessionPurger) PurgeExpired(context.Context) (int, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls++
	return 0, nil
}

// failingSessions makes every engine session access fail.
type failingSessions struct{}

func (failingSessions) Load(context.Context, string) (Session, error) {
	return Session{}, errors.New("session store down")
}
func (failingSessions) Save(context.Context, Session) error { return errors.New("session store down") }

// --- harness ---------------------------------------------------------------

const (
	whPhone  = "+6281200000000"
	whLinkID = "link-w"
	whCode   = "123456"
)

type workerHarness struct {
	w      *Worker
	in     *fakeInbound
	links  *fakeLinkStore
	chat   *fakeChat
	sender *fakeSender
	usage  *fakeUsage
	// members backs the link service's membership check; purger counts
	// expired-session purges.
	members *fakeMemberCheck
	purger  *fakeSessionPurger
	sleeps  []time.Duration
	now     time.Time
	seq     int
}

func newWorkerHarness(t *testing.T, sessions SessionStore) *workerHarness {
	t.Helper()
	h := &workerHarness{in: &fakeInbound{}, links: newFakeLinkStore(), chat: &fakeChat{}, sender: &fakeSender{}, now: engineNow,
		members: &fakeMemberCheck{}, purger: &fakeSessionPurger{}}
	clock := func() time.Time { return h.now }
	h.usage = &fakeUsage{now: clock, replied: map[string]time.Time{}}
	if sessions == nil {
		sessions = newMemorySessionStore()
	}
	engine := NewEngine(RecordProvider(h.chat), sessions, newFakeLedger(), &fakeScanner{}, &fakePhotoSaver{}, &fakeMedia{}, 0.8, clock)
	h.w = h.newWorker(engine, clock)
	h.w.sleep = func(_ context.Context, d time.Duration) error {
		h.sleeps = append(h.sleeps, d)
		return nil
	}
	return h
}

// newWorker builds a worker over the harness stores with the given engine.
func (h *workerHarness) newWorker(engine *Engine, clock func() time.Time) *Worker {
	ls := NewLinkService(h.links, fakeUsers{}, h.members, fakeAccounts{}, clock)
	return NewWorker(h.in, ls, fakeUsers{}, engine, h.sender, h.usage, h.purger, 50, 10, clock)
}

func (h *workerHarness) addLink(status LinkStatus) {
	exp := h.now.Add(time.Hour)
	l := Link{ID: whLinkID, PhoneE164: whPhone, UserID: budi.ID, WorkspaceID: "ws-1", DefaultAccountID: "acc-kas", Status: status}
	if status == StatusPending {
		l.VerifyCodeHash, l.VerifyExpiresAt = hashCode(whCode), &exp
	}
	h.links.links[l.ID] = l
}

// msg builds a claimed message (Attempts 1) from the harness phone.
func (h *workerHarness) msg(kind Kind, body string) InboundMessage {
	h.seq++
	id := string(rune('a'+h.seq-1)) + "-in"
	return InboundMessage{ID: id, WAMID: "wamid." + id, FromPhone: "081200000000", Kind: kind, Body: body, ReceivedAt: h.now, Attempts: 1}
}

// process runs ProcessOne on m as if ClaimNext had just returned it.
func (h *workerHarness) process(t *testing.T, m InboundMessage) {
	t.Helper()
	h.in.mu.Lock()
	h.in.rows = append(h.in.rows, &fakeInboundRow{msg: m, status: "processing"})
	h.in.mu.Unlock()
	_ = h.w.ProcessOne(context.Background(), m)
}

func (h *workerHarness) lastSent(t *testing.T) sentText {
	t.Helper()
	s := h.sender.list()
	if len(s) == 0 {
		t.Fatal("nothing sent")
	}
	return s[len(s)-1]
}

func (h *workerHarness) wantLastReply(t *testing.T, want string) {
	t.Helper()
	if got := h.lastSent(t).body; got != want {
		t.Fatalf("reply = %q, want %q", got, want)
	}
}

func (h *workerHarness) wantNoAI(t *testing.T) {
	t.Helper()
	if n := len(h.chat.reqs); n != 0 {
		t.Fatalf("AI called %d times, want 0", n)
	}
}

// --- ProcessOne ------------------------------------------------------------

func TestProcessOne_UnregisteredRepliesOncePer24h(t *testing.T) {
	h := newWorkerHarness(t, nil)

	m1 := h.msg(KindText, "halo")
	h.process(t, m1)
	h.now = h.now.Add(time.Hour)
	h.process(t, h.msg(KindText, "halo lagi"))
	if n := len(h.sender.list()); n != 1 {
		t.Fatalf("sends after 1h = %d, want 1", n)
	}
	got := h.lastSent(t)
	if got.body != "Nomor ini belum terdaftar di Catetin. Daftar lewat aplikasi Catetin." || got.replyTo != m1.WAMID || got.to != m1.FromPhone {
		t.Fatalf("sent = %+v", got)
	}

	h.now = h.now.Add(24 * time.Hour) // 25 h after the first reply
	h.process(t, h.msg(KindText, "halo?"))
	if n := len(h.sender.list()); n != 2 {
		t.Fatalf("sends after 25h = %d, want 2", n)
	}
	h.wantNoAI(t)
	for _, mc := range h.in.markList() {
		if !mc.done {
			t.Fatalf("mark = %+v, want done", mc)
		}
	}
	if len(h.usage.rows) != 0 {
		t.Fatalf("usage rows = %+v", h.usage.rows)
	}
}

func TestProcessOne_PendingOnlyAcceptsDaftar(t *testing.T) {
	h := newWorkerHarness(t, nil)
	h.addLink(StatusPending)

	h.process(t, h.msg(KindText, "beli kopi 25rb"))
	h.wantLastReply(t, "Kirim *DAFTAR* untuk menghubungkan nomor ini ke Catetin.")
	h.process(t, h.msg(KindImage, ""))
	h.wantLastReply(t, "Kirim *DAFTAR* untuk menghubungkan nomor ini ke Catetin.")
	h.process(t, h.msg(KindText, "daftar 1234567"))
	h.wantLastReply(t, "Kirim *DAFTAR* untuk menghubungkan nomor ini ke Catetin.")

	if l := h.links.links[whLinkID]; l.Status != StatusPending {
		t.Fatalf("link = %+v", l)
	}
	h.wantNoAI(t)
}

func TestProcessOne_DaftarActivates(t *testing.T) {
	h := newWorkerHarness(t, nil)
	h.addLink(StatusPending)

	m := h.msg(KindText, "  daftar   "+whCode+" ")
	h.process(t, m)
	got := h.lastSent(t)
	if got.body != "Halo Budi Santoso, nomor ini sudah terhubung ke Catetin. Coba kirim: *beli kopi 25rb*" || got.replyTo != m.WAMID {
		t.Fatalf("sent = %+v", got)
	}
	if l := h.links.links[whLinkID]; l.Status != StatusActive {
		t.Fatalf("status = %s", l.Status)
	}
	if mc := h.in.markList(); len(mc) != 1 || !mc[0].done {
		t.Fatalf("marks = %+v", mc)
	}
	h.wantNoAI(t)
}

func TestProcessOne_PlainDaftarActivates(t *testing.T) {
	h := newWorkerHarness(t, nil)
	h.addLink(StatusPending)
	h.process(t, h.msg(KindText, "DAFTAR"))
	h.wantLastReply(t, "Halo Budi Santoso, nomor ini sudah terhubung ke Catetin. Coba kirim: *beli kopi 25rb*")
	if l := h.links.links[whLinkID]; l.Status != StatusActive {
		t.Fatalf("status = %s", l.Status)
	}
	h.wantNoAI(t)
}

func TestProcessOne_DaftarFromRemovedMemberDeactivates(t *testing.T) {
	h := newWorkerHarness(t, nil)
	h.addLink(StatusPending)
	h.members.notMember = true
	h.process(t, h.msg(KindText, "daftar"))
	h.wantLastReply(t, "Nomor ini belum terdaftar di Catetin. Daftar lewat aplikasi Catetin.")
	if l := h.links.links[whLinkID]; l.Status != StatusDeactivated {
		t.Fatalf("status = %s", l.Status)
	}
}

func TestProcessOne_ExpiredPending(t *testing.T) {
	h := newWorkerHarness(t, nil)
	h.addLink(StatusPending)
	h.now = h.now.Add(2 * time.Hour)
	h.process(t, h.msg(KindText, "DAFTAR"))
	h.wantLastReply(t, "Pendaftaran nomor ini sudah kedaluwarsa. Minta admin memperpanjangnya.")
	if l := h.links.links[whLinkID]; l.Status != StatusPending {
		t.Fatalf("status = %s", l.Status)
	}
}

func TestProcessOne_DailyTextLimit(t *testing.T) {
	h := newWorkerHarness(t, nil)
	h.addLink(StatusActive)
	// Yesterday's rows (Jakarta) do not count.
	for i := 0; i < 10; i++ {
		h.usage.rows = append(h.usage.rows, usageRow{budi.ID, "whatsapp", "text", "fake", "ok", Today(h.now).Add(-time.Minute)})
	}
	for i := 0; i < 49; i++ {
		h.usage.rows = append(h.usage.rows, usageRow{budi.ID, "whatsapp", "text", "fake", "ok", h.now})
	}
	// Photo rows do not count against the text limit.
	h.usage.rows = append(h.usage.rows, usageRow{budi.ID, "whatsapp", "photo", "fake", "ok", h.now})

	h.chat.replies = []string{aiJSON("smalltalk", 0.9, "Halo!")}
	m50 := h.msg(KindText, "halo")
	h.process(t, m50)
	if len(h.chat.reqs) != 1 {
		t.Fatalf("50th message: AI calls = %d, want 1", len(h.chat.reqs))
	}
	last := h.usage.rows[len(h.usage.rows)-1]
	if last != (usageRow{budi.ID, "whatsapp", "text", "fake", "ok", h.now}) {
		t.Fatalf("recorded = %+v", last)
	}
	if got := h.lastSent(t); got.replyTo != m50.WAMID {
		t.Fatalf("reply not quoting the message: %+v", got)
	}

	rows := len(h.usage.rows)
	h.process(t, h.msg(KindText, "beli kopi 25rb"))
	h.wantLastReply(t, "Batas harian tercapai, Budi Santoso. Lanjut besok atau catat lewat aplikasi.")
	if len(h.chat.reqs) != 1 {
		t.Fatalf("51st message called the AI")
	}
	if len(h.usage.rows) != rows {
		t.Fatalf("limit-rejected message was recorded")
	}
}

func TestProcessOne_DailyPhotoLimit(t *testing.T) {
	h := newWorkerHarness(t, nil)
	h.addLink(StatusActive)
	for i := 0; i < 10; i++ {
		h.usage.rows = append(h.usage.rows, usageRow{budi.ID, "whatsapp", "photo", "fake", "ok", h.now})
	}
	h.process(t, h.msg(KindImage, ""))
	h.wantLastReply(t, "Batas harian tercapai, Budi Santoso. Lanjut besok atau catat lewat aplikasi.")
}

func TestProcessOne_VoiceNoteGetsHelp(t *testing.T) {
	h := newWorkerHarness(t, nil)
	h.addLink(StatusActive)
	h.process(t, h.msg(KindOther, ""))
	h.wantLastReply(t, "Saat ini saya hanya bisa membaca teks dan foto struk.")
	h.wantNoAI(t)
	if len(h.usage.rows) != 0 {
		t.Fatalf("usage rows = %+v", h.usage.rows)
	}
}

func TestProcessOne_AIBusyRecordsFailedWithProviderNone(t *testing.T) {
	h := newWorkerHarness(t, nil)
	h.addLink(StatusActive)
	h.chat.err = errors.New("all providers down")
	h.process(t, h.msg(KindText, "beli kopi 25rb"))
	if len(h.usage.rows) != 1 {
		t.Fatalf("usage rows = %+v", h.usage.rows)
	}
	if r := h.usage.rows[0]; r.provider != "none" || r.status != "failed" || r.kind != "text" {
		t.Fatalf("recorded = %+v", r)
	}
}

func TestProcessOne_SendFailureDoesNotRerunEngine(t *testing.T) {
	h := newWorkerHarness(t, nil)
	h.addLink(StatusActive)
	h.sender.err = errors.New("kirimdev 503")
	h.chat.replies = []string{aiJSON("smalltalk", 0.9, "Halo!")}

	m := h.msg(KindText, "halo")
	h.process(t, m)

	if len(h.chat.reqs) != 1 {
		t.Fatalf("AI calls = %d, want 1", len(h.chat.reqs))
	}
	if h.sender.attempts != 4 {
		t.Fatalf("send attempts = %d, want 4", h.sender.attempts)
	}
	want := []time.Duration{time.Second, 2 * time.Second, 4 * time.Second}
	if len(h.sleeps) != 3 || h.sleeps[0] != want[0] || h.sleeps[1] != want[1] || h.sleeps[2] != want[2] {
		t.Fatalf("backoff = %v, want %v", h.sleeps, want)
	}
	mc := h.in.markList()
	if len(mc) != 1 || mc[0].done || mc[0].retry {
		t.Fatalf("marks = %+v, want one MarkFailed(retry=false)", mc)
	}
	if len(h.usage.rows) != 1 || h.usage.rows[0].status != "ok" {
		t.Fatalf("usage = %+v", h.usage.rows)
	}
}

func TestProcessOne_EngineErrorRetriesThenSendsFailureReply(t *testing.T) {
	h := newWorkerHarness(t, failingSessions{})
	h.addLink(StatusActive)

	m := h.msg(KindText, "beli kopi 25rb")
	h.process(t, m)
	if mc := h.in.markList(); len(mc) != 1 || mc[0].done || !mc[0].retry {
		t.Fatalf("first attempt marks = %+v, want MarkFailed(retry=true)", mc)
	}
	if len(h.sender.list()) != 0 || len(h.usage.rows) != 0 {
		t.Fatalf("non-final failure sent %v / recorded %v", h.sender.list(), h.usage.rows)
	}

	m.Attempts = maxAttempts
	h.process(t, m)
	h.wantLastReply(t, "Maaf Budi Santoso, pesan ini belum bisa diproses. Coba lagi sebentar.")
	mc := h.in.markList()
	if last := mc[len(mc)-1]; last.done || last.retry {
		t.Fatalf("final mark = %+v, want MarkFailed(retry=false)", last)
	}
	if len(h.usage.rows) != 1 || h.usage.rows[0].status != "failed" || h.usage.rows[0].provider != "none" {
		t.Fatalf("usage = %+v", h.usage.rows)
	}
}

func TestProcessOne_ClaimLostIsDiscarded(t *testing.T) {
	h := newWorkerHarness(t, nil)
	h.in.doneErr = ErrClaimLost
	m := h.msg(KindText, "halo")
	h.in.rows = append(h.in.rows, &fakeInboundRow{msg: m, status: "processing"})
	if err := h.w.ProcessOne(context.Background(), m); err != nil {
		t.Fatalf("ProcessOne = %v, want nil", err)
	}
}

// --- Run ---------------------------------------------------------------------

// orderChat records message bodies in arrival order and, on the first call,
// checks that the same phone's next message cannot be claimed meanwhile.
type orderChat struct {
	mu      sync.Mutex
	in      *fakeInbound
	bodies  []string
	claimed bool
}

func (c *orderChat) Complete(ctx context.Context, r ai.Request) (ai.Response, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	last := r.Messages[len(r.Messages)-1].Text
	c.bodies = append(c.bodies, last)
	if _, ok, _ := c.in.ClaimNext(ctx); ok {
		c.claimed = true
	}
	return ai.Response{Content: aiJSON("smalltalk", 0.9, "ok"), Provider: "fake"}, nil
}

func TestWorker_SamePhoneProcessedInOrder(t *testing.T) {
	h := newWorkerHarness(t, nil)
	h.addLink(StatusActive)
	chat := &orderChat{in: h.in}
	clock := func() time.Time { return h.now }
	engine := NewEngine(RecordProvider(chat), newMemorySessionStore(), newFakeLedger(), &fakeScanner{}, &fakePhotoSaver{}, &fakeMedia{}, 0.8, clock)
	w := h.newWorker(engine, clock)
	w.idle = time.Millisecond

	h.in.add(InboundMessage{ID: "2", WAMID: "wamid.2", FromPhone: "081200000000", Kind: KindText, Body: "10rb", ReceivedAt: engineNow.Add(time.Second)})
	h.in.add(InboundMessage{ID: "1", WAMID: "wamid.1", FromPhone: "081200000000", Kind: KindText, Body: "beli mie", ReceivedAt: engineNow})

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { w.Run(ctx); close(done) }()
	deadline := time.After(5 * time.Second)
	for len(h.sender.list()) < 2 {
		select {
		case <-deadline:
			cancel()
			t.Fatalf("timed out; sent = %v", h.sender.list())
		case <-time.After(5 * time.Millisecond):
		}
	}
	cancel()
	<-done

	chat.mu.Lock()
	defer chat.mu.Unlock()
	if chat.claimed {
		t.Fatal("second message of the same phone was claimed while the first was processing")
	}
	if len(chat.bodies) != 2 || !strings.Contains(chat.bodies[0], "beli mie") || !strings.Contains(chat.bodies[1], "10rb") {
		t.Fatalf("engine order = %q", chat.bodies)
	}
	if s := h.sender.list(); s[0].replyTo != "wamid.1" || s[1].replyTo != "wamid.2" {
		t.Fatalf("replies = %+v", s)
	}
}

func TestWorker_StopsOnContextCancel(t *testing.T) {
	h := newWorkerHarness(t, nil)
	h.w.sleep = sleepCtx
	h.w.idle = time.Hour // only cancellation can end the idle wait
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { h.w.Run(ctx); close(done) }()
	time.Sleep(20 * time.Millisecond)
	cancel()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("Run did not return after cancel")
	}
	h.in.mu.Lock()
	defer h.in.mu.Unlock()
	if h.in.requeues != 1 || h.in.purges != 1 {
		t.Fatalf("requeues = %d, purges = %d, want 1 each at start", h.in.requeues, h.in.purges)
	}
	h.purger.mu.Lock()
	defer h.purger.mu.Unlock()
	if h.purger.calls != 1 {
		t.Fatalf("expired-session purges = %d, want 1 at start", h.purger.calls)
	}
}

// --- fix round 1 -------------------------------------------------------------

// panicOnceChat panics on its first call, then answers smalltalk.
type panicOnceChat struct {
	mu    sync.Mutex
	calls int
}

func (c *panicOnceChat) Complete(context.Context, ai.Request) (ai.Response, error) {
	c.mu.Lock()
	c.calls++
	n := c.calls
	c.mu.Unlock()
	if n == 1 {
		panic("engine bug")
	}
	return ai.Response{Content: aiJSON("smalltalk", 0.9, "ok"), Provider: "fake"}, nil
}

func TestWorker_PanicIsRecoveredAndRowFailed(t *testing.T) {
	h := newWorkerHarness(t, nil)
	h.addLink(StatusActive)
	clock := func() time.Time { return h.now }
	chat := &panicOnceChat{}
	engine := NewEngine(RecordProvider(chat), newMemorySessionStore(), newFakeLedger(), &fakeScanner{}, &fakePhotoSaver{}, &fakeMedia{}, 0.8, clock)
	w := h.newWorker(engine, clock)
	w.idle = time.Millisecond

	h.in.add(InboundMessage{ID: "p1", WAMID: "wamid.p1", FromPhone: "081200000000", Kind: KindText, Body: "beli mie", ReceivedAt: engineNow})
	h.in.add(InboundMessage{ID: "p2", WAMID: "wamid.p2", FromPhone: "081200000000", Kind: KindText, Body: "halo", ReceivedAt: engineNow.Add(time.Second)})

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { w.Run(ctx); close(done) }()
	deadline := time.After(5 * time.Second)
	for h.in.status("p2") != "done" {
		select {
		case <-deadline:
			cancel()
			t.Fatalf("second message not processed; p1=%s p2=%s", h.in.status("p1"), h.in.status("p2"))
		case <-time.After(5 * time.Millisecond):
		}
	}
	cancel()
	<-done
	if st := h.in.status("p1"); st != "failed" {
		t.Fatalf("panicking message status = %s, want failed", st)
	}
	for _, mc := range h.in.markList() {
		if mc.wamid == "wamid.p1" && mc.retry {
			t.Fatalf("panicking message requeued: %+v", mc)
		}
	}
	if s := h.sender.list(); len(s) != 1 || s[0].replyTo != "wamid.p2" {
		t.Fatalf("sent = %+v", s)
	}
}

func TestProcessOne_HangingSenderSettlesRow(t *testing.T) {
	h := newWorkerHarness(t, nil)
	h.addLink(StatusActive)
	h.sender.hang = true
	h.w.sendTimeout = 20 * time.Millisecond
	h.chat.replies = []string{aiJSON("smalltalk", 0.9, "Halo!")}

	m := h.msg(KindText, "halo")
	h.process(t, m)

	if st := h.in.status(m.ID); st != "failed" {
		t.Fatalf("row status = %s, want failed", st)
	}
	if len(h.chat.reqs) != 1 {
		t.Fatalf("AI calls = %d, want 1", len(h.chat.reqs))
	}
	if h.sender.attempts != 4 {
		t.Fatalf("send attempts = %d, want 4", h.sender.attempts)
	}
	for _, d := range h.sender.deadlines {
		if d < 0 || d > 20*time.Millisecond {
			t.Fatalf("send attempt deadline %v, want own <= 20ms", d)
		}
	}
}

func TestProcessOne_ShortcutBypassesLimit(t *testing.T) {
	h := newWorkerHarness(t, nil)
	h.addLink(StatusActive)
	for i := 0; i < 50; i++ {
		h.usage.rows = append(h.usage.rows, usageRow{budi.ID, "whatsapp", "text", "fake", "ok", h.now})
	}
	h.process(t, h.msg(KindText, "Ya"))
	h.wantLastReply(t, "Tidak ada transaksi yang menunggu konfirmasi, Budi Santoso.")
	h.process(t, h.msg(KindText, "daftar "+whCode))
	h.wantLastReply(t, "Halo Budi Santoso, nomor ini sudah terhubung ke Catetin. Coba kirim: *beli kopi 25rb*")
	h.wantNoAI(t)
	if len(h.usage.rows) != 50 {
		t.Fatalf("shortcut/DAFTAR recorded usage: %d rows", len(h.usage.rows))
	}
	h.process(t, h.msg(KindText, "beli kopi 25rb"))
	h.wantLastReply(t, "Batas harian tercapai, Budi Santoso. Lanjut besok atau catat lewat aplikasi.")
}

func TestProcessOne_FailedRowsDoNotCountTowardLimit(t *testing.T) {
	h := newWorkerHarness(t, nil)
	h.addLink(StatusActive)
	for i := 0; i < 49; i++ {
		h.usage.rows = append(h.usage.rows, usageRow{budi.ID, "whatsapp", "text", "fake", "ok", h.now})
	}
	for i := 0; i < 20; i++ {
		h.usage.rows = append(h.usage.rows, usageRow{budi.ID, "whatsapp", "text", "none", "failed", h.now})
	}
	h.chat.replies = []string{aiJSON("smalltalk", 0.9, "Halo!")}
	h.process(t, h.msg(KindText, "halo"))
	if len(h.chat.reqs) != 1 {
		t.Fatalf("AI calls = %d, want 1 (failed rows must not use the limit)", len(h.chat.reqs))
	}
}

// --- final review fixes --------------------------------------------------------

func TestProcessOne_RemovedMemberIsTreatedAsUnregistered(t *testing.T) {
	h := newWorkerHarness(t, nil)
	h.addLink(StatusActive)
	h.members.notMember = true
	h.chat.replies = []string{aiJSON("smalltalk", 0.9, "Halo!")}

	m := h.msg(KindText, "beli kopi 25rb")
	h.process(t, m)
	h.wantNoAI(t)
	got := h.lastSent(t)
	if got.body != "Nomor ini belum terdaftar di Catetin. Daftar lewat aplikasi Catetin." || got.replyTo != m.WAMID {
		t.Fatalf("sent = %+v", got)
	}
	if l := h.links.links[whLinkID]; l.Status != StatusDeactivated {
		t.Fatalf("link status = %s, want deactivated", l.Status)
	}
	if mc := h.in.markList(); len(mc) != 1 || !mc[0].done {
		t.Fatalf("marks = %+v, want done", mc)
	}

	// Later messages (DAFTAR and shortcuts included) follow the
	// once-per-24h unregistered rule and never reach the engine.
	h.now = h.now.Add(time.Hour)
	h.process(t, h.msg(KindText, "daftar "+whCode))
	h.process(t, h.msg(KindText, "ya"))
	if n := len(h.sender.list()); n != 1 {
		t.Fatalf("sends = %d, want 1 (once per 24h)", n)
	}
	h.wantNoAI(t)
	if len(h.usage.rows) != 0 {
		t.Fatalf("usage rows = %+v", h.usage.rows)
	}
}

func TestProcessOne_RemovedMemberShortcutNotHandled(t *testing.T) {
	h := newWorkerHarness(t, nil)
	h.addLink(StatusActive)
	h.members.notMember = true

	h.process(t, h.msg(KindText, "daftar "+whCode))
	h.wantLastReply(t, "Nomor ini belum terdaftar di Catetin. Daftar lewat aplikasi Catetin.")
	if l := h.links.links[whLinkID]; l.Status != StatusDeactivated {
		t.Fatalf("link status = %s, want deactivated", l.Status)
	}
}

func TestProcessOne_MembershipCheckErrorFailsClosed(t *testing.T) {
	h := newWorkerHarness(t, nil)
	h.addLink(StatusActive)
	h.members.err = errors.New("db down")
	h.chat.replies = []string{aiJSON("smalltalk", 0.9, "Halo!")}

	m := h.msg(KindText, "beli kopi 25rb")
	h.process(t, m)
	h.wantNoAI(t)
	if n := len(h.sender.list()); n != 0 {
		t.Fatalf("sent %d replies, want none", n)
	}
	if mc := h.in.markList(); len(mc) != 1 || mc[0].done || !mc[0].retry || mc[0].reason != reasonProcessing {
		t.Fatalf("marks = %+v, want MarkFailed(retry=true)", mc)
	}
	if st := h.in.status(m.ID); st != "pending" {
		t.Fatalf("row status = %s, want pending (retried)", st)
	}
	if l := h.links.links[whLinkID]; l.Status != StatusActive {
		t.Fatalf("link status = %s, want active", l.Status)
	}
}

func TestProcessOne_NoAICallRecordsNoUsage(t *testing.T) {
	h := newWorkerHarness(t, nil)
	h.addLink(StatusActive)

	h.process(t, h.msg(KindText, "   "))
	h.wantNoAI(t)
	if len(h.sender.list()) != 1 {
		t.Fatalf("no reply to the empty message")
	}
	if len(h.usage.rows) != 0 {
		t.Fatalf("usage rows = %+v, want none without an AI call", h.usage.rows)
	}
}

// --- signup verification ---------------------------------------------------

type fakeSignup struct {
	calls   []string // "phone|body"
	reply   string
	handled bool
	err     error
}

func (f *fakeSignup) VerifyFromWhatsApp(_ context.Context, phone, body string) (string, bool, error) {
	f.calls = append(f.calls, phone+"|"+body)
	return f.reply, f.handled, f.err
}

func TestProcessOne_UnlinkedNumberTextGoesToSignupFirst(t *testing.T) {
	h := newWorkerHarness(t, nil)
	sv := &fakeSignup{reply: "Nomor terverifikasi", handled: true}
	h.w.SetSignupVerifier(sv)

	h.process(t, h.msg(KindText, "DAFTAR 123456"))
	h.wantLastReply(t, "Nomor terverifikasi")
	if len(sv.calls) != 1 || sv.calls[0] != whPhone+"|DAFTAR 123456" {
		t.Fatalf("signup calls = %v, want the normalized sender and the body", sv.calls)
	}
	h.wantNoAI(t)
}

func TestProcessOne_UnlinkedNumberNonSignupTextGetsTheUnregisteredReply(t *testing.T) {
	h := newWorkerHarness(t, nil)
	sv := &fakeSignup{handled: false}
	h.w.SetSignupVerifier(sv)

	h.process(t, h.msg(KindText, "halo"))
	h.wantLastReply(t, "Nomor ini belum terdaftar di Catetin. Daftar lewat aplikasi Catetin.")

	// Photos never reach signup.
	h.now = h.now.Add(25 * time.Hour)
	h.process(t, h.msg(KindImage, ""))
	if len(sv.calls) != 1 {
		t.Fatalf("signup calls = %v, want only the text message", sv.calls)
	}
}

func TestProcessOne_SignupErrorLeavesTheMessageForRetry(t *testing.T) {
	h := newWorkerHarness(t, nil)
	h.w.SetSignupVerifier(&fakeSignup{handled: true, err: errors.New("db down")})

	h.process(t, h.msg(KindText, "DAFTAR 123456"))
	if n := len(h.sender.list()); n != 0 {
		t.Fatalf("sent %d replies, want none while signup errors", n)
	}
	for _, mc := range h.in.markList() {
		if mc.done {
			t.Fatalf("mark = %+v, want not done", mc)
		}
	}
}

func TestProcessOne_LinkedNumberNeverReachesSignup(t *testing.T) {
	h := newWorkerHarness(t, nil)
	h.addLink(StatusPending)
	sv := &fakeSignup{handled: true, reply: "x"}
	h.w.SetSignupVerifier(sv)

	h.process(t, h.msg(KindText, "DAFTAR 123456"))
	if len(sv.calls) != 0 {
		t.Fatalf("signup calls = %v, want none for a linked number", sv.calls)
	}
}

// --- password reset verification -------------------------------------------

func TestProcessOne_LinkedNumberResetCodeGoesToReset(t *testing.T) {
	h := newWorkerHarness(t, nil)
	h.addLink(StatusActive)
	rv := &fakeSignup{reply: "Nomor terverifikasi", handled: true}
	h.w.SetResetVerifier(rv)

	h.process(t, h.msg(KindText, "RESET 123456"))
	h.wantLastReply(t, "Nomor terverifikasi")
	if len(rv.calls) != 1 || rv.calls[0] != whPhone+"|RESET 123456" {
		t.Fatalf("reset calls = %v, want the normalized sender and the body", rv.calls)
	}
	h.wantNoAI(t)
}

func TestProcessOne_UnlinkedNumberNonResetTextStillReachesSignup(t *testing.T) {
	h := newWorkerHarness(t, nil)
	rv := &fakeSignup{handled: false}
	sv := &fakeSignup{reply: "signup", handled: true}
	h.w.SetResetVerifier(rv)
	h.w.SetSignupVerifier(sv)

	h.process(t, h.msg(KindText, "DAFTAR 123456"))
	h.wantLastReply(t, "signup")
	if len(rv.calls) != 1 || len(sv.calls) != 1 {
		t.Fatalf("reset calls = %v, signup calls = %v; want one each", rv.calls, sv.calls)
	}
}

func TestProcessOne_ResetErrorLeavesTheMessageForRetry(t *testing.T) {
	h := newWorkerHarness(t, nil)
	h.w.SetResetVerifier(&fakeSignup{handled: true, err: errors.New("db down")})

	h.process(t, h.msg(KindText, "RESET 123456"))
	if n := len(h.sender.list()); n != 0 {
		t.Fatalf("sent %d replies, want none while reset errors", n)
	}
}
