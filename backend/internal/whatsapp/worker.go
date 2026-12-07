package whatsapp

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"regexp"
	"strings"
	"time"
)

const (
	// processTimeout bounds the lookup and engine phase of one message; it
	// stays well under the 5-minute stale requeue so a slow message is never
	// handed to a second worker while the first still runs.
	processTimeout = 2 * time.Minute
	// sendTimeout bounds each SendText attempt and markTimeout each
	// MarkDone/MarkFailed. Both use contexts detached from the message
	// deadline and from shutdown, so a computed reply is still delivered and
	// the row is always settled (a row left processing would be requeued and
	// the engine re-run).
	sendTimeout  = 8 * time.Second
	markTimeout  = 5 * time.Second
	idleWait     = time.Second
	requeueEvery = time.Minute
	staleAfter   = 5 * time.Minute
	purgeEvery   = time.Hour
	purgeAfter   = 30 * 24 * time.Hour
)

// sendBackoff is the wait before each send retry (3 retries after the first try).
var sendBackoff = []time.Duration{time.Second, 2 * time.Second, 4 * time.Second}

// FinishBudget is the longest the finish phase of one message can take once
// its engine work is done or cancelled: every send attempt timing out, the
// waits between them, and the final mark. With the values above it is
// 4*8s + 7s + 5s = 44s. Shutdown must wait at least this long for Run to
// return before closing the database pool.
var FinishBudget = func() time.Duration {
	d := time.Duration(len(sendBackoff)+1)*sendTimeout + markTimeout
	for _, b := range sendBackoff {
		d += b
	}
	return d
}()

// daftarRe matches the registration command. A trailing code
// from the old email flow ("DAFTAR 123456") is still accepted and ignored.
var daftarRe = regexp.MustCompile(`^(?i)daftar(\s+\d{6})?$`)

// MarkFailed reasons: fixed classes, never message content.
const (
	reasonProcessing = "processing error"
	reasonEngine     = "engine failed after max attempts"
	reasonSend       = "reply send failed"
	reasonPanic      = "panic during processing"
)

const (
	replyUnregistered    = "Nomor ini belum terdaftar di Catetin. Daftar lewat aplikasi Catetin."
	replyFinishVerify    = "Kirim *DAFTAR* untuk menghubungkan nomor ini ke Catetin."
	replyPendingExpired  = "Pendaftaran nomor ini sudah kedaluwarsa. Minta admin memperpanjangnya."
	replyUnsupportedKind = "Saat ini saya hanya bisa membaca teks dan foto struk."
)

func replyLinked(n string) string {
	return "Halo " + n + ", nomor ini sudah terhubung ke Catetin. Coba kirim: *beli kopi 25rb*"
}

func replyDailyLimit(n string) string {
	return "Batas harian tercapai, " + n + ". Lanjut besok atau catat lewat aplikasi."
}

func replyNotProcessed(n string) string {
	return "Maaf " + n + ", pesan ini belum bisa diproses. Coba lagi sebentar."
}

// Sender delivers a reply. *KirimdevClient satisfies it.
type Sender interface {
	SendText(ctx context.Context, toPhone, body, replyToWAMID string) error
}

// Worker drains the inbound queue: it resolves the sender's link, enforces
// the daily limits, runs the engine and sends the reply.
type Worker struct {
	inbound    InboundStore
	links      *LinkService
	users      UserLookup
	engine     *Engine
	sender     Sender
	usage      UsageStore
	sessions   SessionPurger
	textLimit  int
	photoLimit int
	now        func() time.Time
	// sleep waits between send retries and while idle; idle is the idle wait.
	// Both are replaced in tests.
	sleep func(ctx context.Context, d time.Duration) error
	idle  time.Duration
	// sendTimeout is the per-attempt send bound; replaced in tests.
	sendTimeout time.Duration
	// signup, when set, gets text from numbers with no link first, so a
	// "DAFTAR <code>" can confirm an app signup (see SetSignupVerifier).
	signup CodeVerifier
	// reset, when set, gets text from every number first, linked or not, so
	// a "RESET <code>" can confirm a password reset (SetResetVerifier).
	reset CodeVerifier
}

// CodeVerifier confirms an app flow (signup, password reset) by a code the
// user texts from the number being proven. handled=false means the message
// is not that flow's code and normal handling applies.
type CodeVerifier interface {
	VerifyFromWhatsApp(ctx context.Context, fromPhone, body string) (reply string, handled bool, err error)
}

// SignupVerifier is the signup flow's CodeVerifier.
type SignupVerifier = CodeVerifier

// SetSignupVerifier wires the signup flow in; call before Run.
func (w *Worker) SetSignupVerifier(v CodeVerifier) { w.signup = v }

// SetResetVerifier wires the password reset flow in; call before Run.
func (w *Worker) SetResetVerifier(v CodeVerifier) { w.reset = v }

func NewWorker(inbound InboundStore, links *LinkService, users UserLookup, engine *Engine, sender Sender, usage UsageStore, sessions SessionPurger, textLimit, photoLimit int, now func() time.Time) *Worker {
	if now == nil {
		now = time.Now
	}
	return &Worker{
		inbound: inbound, links: links, users: users, engine: engine, sender: sender, usage: usage, sessions: sessions,
		textLimit: textLimit, photoLimit: photoLimit, now: now, sleep: sleepCtx, idle: idleWait, sendTimeout: sendTimeout,
	}
}

// Run processes messages one at a time until ctx is done. It requeues stale
// claims every minute and, every hour, purges finished rows older than 30
// days and expired sessions (both steps also once at start).
func (w *Worker) Run(ctx context.Context) {
	var lastRequeue, lastPurge time.Time
	for ctx.Err() == nil {
		now := w.now()
		if lastRequeue.IsZero() || now.Sub(lastRequeue) >= requeueEvery {
			lastRequeue = now
			if n, err := w.inbound.RequeueStale(ctx, now.Add(-staleAfter)); err != nil {
				slog.Error("whatsapp worker: requeue stale failed", "error", err)
			} else if n > 0 {
				slog.Warn("whatsapp worker: requeued stale messages", "count", n)
			}
		}
		if lastPurge.IsZero() || now.Sub(lastPurge) >= purgeEvery {
			lastPurge = now
			if _, err := w.inbound.PurgeBefore(ctx, now.Add(-purgeAfter)); err != nil {
				slog.Error("whatsapp worker: purge failed", "error", err)
			}
			if _, err := w.sessions.PurgeExpired(ctx); err != nil {
				slog.Error("whatsapp worker: expired session purge failed", "error", err)
			}
		}

		m, ok, err := w.inbound.ClaimNext(ctx)
		if err != nil && ctx.Err() == nil {
			slog.Error("whatsapp worker: claim failed", "error", err)
		}
		if err != nil || !ok {
			_ = w.sleep(ctx, w.idle)
			continue
		}
		if err := w.ProcessOne(ctx, m); err != nil {
			slog.Error("whatsapp worker: message processing failed", "wamid", m.WAMID, "error", err)
		}
	}
}

// outcome is what the decision phase produced for one message.
type outcome struct {
	reply string // empty: nothing to send
	// failed marks a final engine failure: the reply is the failure notice
	// and the row ends failed instead of done.
	failed bool
}

// ProcessOne handles a message exactly as ClaimNext returned it (spec §7.3)
// and always settles its row: done, failed, or back to pending for a retry.
//
// A panic while deciding (e.g. in the engine) is recovered: the message is
// failed for good, since running it again would likely panic again.
func (w *Worker) ProcessOne(ctx context.Context, m InboundMessage) error {
	out, panicked, err := w.decideSafely(ctx, m)
	// detached outlives the message deadline and shutdown; every use below
	// adds its own short timeout.
	detached := context.WithoutCancel(ctx)
	if panicked {
		return w.settle(m, w.mark(detached, m, false, reasonPanic), err)
	}
	if err != nil {
		return w.settle(m, w.mark(detached, m, true, reasonProcessing), err)
	}
	if out.reply != "" {
		if serr := w.send(detached, m, out.reply); serr != nil {
			// The engine already ran: never retry the message itself.
			return w.settle(m, w.mark(detached, m, false, reasonSend), fmt.Errorf("send reply: %w", serr))
		}
	}
	if out.failed {
		return w.settle(m, w.mark(detached, m, false, reasonEngine), nil)
	}
	return w.settle(m, w.markDone(detached, m), nil)
}

// decideSafely runs decide under the message deadline and turns a panic into
// an error. Only the wamid and the panic value are logged, never the body.
func (w *Worker) decideSafely(ctx context.Context, m InboundMessage) (out outcome, panicked bool, err error) {
	procCtx, cancel := context.WithTimeout(ctx, processTimeout)
	defer cancel()
	defer func() {
		if r := recover(); r != nil {
			slog.Error("whatsapp worker: panic while processing message", "wamid", m.WAMID, "panic", fmt.Sprint(r))
			out, panicked, err = outcome{}, true, fmt.Errorf("panic: %v", r)
		}
	}()
	out, err = w.decide(procCtx, m)
	return out, false, err
}

func (w *Worker) markDone(ctx context.Context, m InboundMessage) error {
	ctx, cancel := context.WithTimeout(ctx, markTimeout)
	defer cancel()
	return w.inbound.MarkDone(ctx, m)
}

func (w *Worker) mark(ctx context.Context, m InboundMessage, retry bool, reason string) error {
	ctx, cancel := context.WithTimeout(ctx, markTimeout)
	defer cancel()
	return w.inbound.MarkFailed(ctx, m, reason, retry)
}

// settle combines the processing error with the result of marking the row.
// A lost claim means another worker owns the row now: the result is dropped.
func (w *Worker) settle(m InboundMessage, markErr, procErr error) error {
	if errors.Is(markErr, ErrClaimLost) {
		slog.Warn("whatsapp worker: claim lost, result discarded", "wamid", m.WAMID)
		return nil
	}
	return errors.Join(procErr, markErr)
}

// send tries the reply once plus one retry per sendBackoff entry, each
// attempt bounded by its own sendTimeout.
func (w *Worker) send(ctx context.Context, m InboundMessage, body string) error {
	for i := 0; ; i++ {
		attemptCtx, cancel := context.WithTimeout(ctx, w.sendTimeout)
		err := w.sender.SendText(attemptCtx, m.FromPhone, body, m.WAMID)
		cancel()
		if err == nil {
			return nil
		}
		slog.Warn("whatsapp worker: send failed", "wamid", m.WAMID, "try", i+1, "error", err)
		if i >= len(sendBackoff) {
			return err
		}
		if serr := w.sleep(ctx, sendBackoff[i]); serr != nil {
			return err
		}
	}
}

// decide resolves the sender and produces the reply. An error means nothing
// was answered and the message should be retried.
func (w *Worker) decide(ctx context.Context, m InboundMessage) (outcome, error) {
	phone, err := NormalizePhone(m.FromPhone)
	if err != nil {
		slog.Warn("whatsapp worker: sender phone not valid, ignored", "wamid", m.WAMID)
		return outcome{}, nil
	}
	if w.reset != nil && m.Kind == KindText {
		// A forgotten password can belong to a linked number too.
		reply, handled, rerr := w.reset.VerifyFromWhatsApp(ctx, phone, m.Body)
		if rerr != nil {
			return outcome{}, fmt.Errorf("password reset verify: %w", rerr)
		}
		if handled {
			return outcome{reply: reply}, nil
		}
	}
	link, err := w.links.FindOpenByPhone(ctx, phone)
	if errors.Is(err, ErrNotFound) {
		if w.signup != nil && m.Kind == KindText {
			reply, handled, serr := w.signup.VerifyFromWhatsApp(ctx, phone, m.Body)
			if serr != nil {
				return outcome{}, fmt.Errorf("signup verify: %w", serr)
			}
			if handled {
				return outcome{reply: reply}, nil
			}
		}
		return w.unregistered(ctx, phone)
	}
	if err != nil {
		return outcome{}, fmt.Errorf("find link: %w", err)
	}
	switch link.Status {
	case StatusPending:
		return w.pending(ctx, m, phone, link)
	case StatusActive:
		// The ledger trusts the link's workspace, so membership is re-checked
		// for every message before anything (engine, DAFTAR, shortcuts) runs.
		err := w.links.CheckMembership(ctx, link)
		if errors.Is(err, ErrNotWorkspaceMember) {
			return w.removedMember(ctx, phone, link)
		}
		if err != nil {
			return outcome{}, fmt.Errorf("check workspace membership: %w", err)
		}
		return w.active(ctx, m, link)
	default:
		return w.unregistered(ctx, phone)
	}
}

// removedMember deactivates the link of a user who left the workspace and
// answers as for an unregistered number. If the deactivation fails the
// message is retried, so the link is never used meanwhile.
func (w *Worker) removedMember(ctx context.Context, phone string, link Link) (outcome, error) {
	if err := w.links.Deactivate(ctx, link.ID); err != nil {
		return outcome{}, fmt.Errorf("deactivate link of removed member: %w", err)
	}
	slog.Info("whatsapp worker: link deactivated, user no longer a workspace member", "link_id", link.ID, "phone", maskPhone(phone))
	return w.unregistered(ctx, phone)
}

func (w *Worker) unregistered(ctx context.Context, phone string) (outcome, error) {
	ok, err := w.usage.ShouldReplyUnregistered(ctx, phone, w.now())
	if err != nil {
		return outcome{}, fmt.Errorf("unregistered reply slot: %w", err)
	}
	if !ok {
		return outcome{}, nil
	}
	return outcome{reply: replyUnregistered}, nil
}

// pending accepts only DAFTAR, which activates the link; no AI is involved.
func (w *Worker) pending(ctx context.Context, m InboundMessage, phone string, link Link) (outcome, error) {
	if m.Kind != KindText || !daftarRe.MatchString(strings.TrimSpace(m.Body)) {
		return outcome{reply: replyFinishVerify}, nil
	}
	// Looked up first: once Activate succeeds a retry would no longer see
	// the link pending.
	u, err := w.users.GetByID(ctx, link.UserID)
	if err != nil {
		return outcome{}, fmt.Errorf("get link user: %w", err)
	}
	_, err = w.links.Activate(ctx, phone)
	switch {
	case err == nil:
		slog.Info("whatsapp worker: link activated", "link_id", link.ID, "phone", maskPhone(phone))
		return outcome{reply: replyLinked(u.DisplayName)}, nil
	case errors.Is(err, ErrPendingExpired):
		return outcome{reply: replyPendingExpired}, nil
	case errors.Is(err, ErrNotWorkspaceMember):
		return w.removedMember(ctx, phone, link)
	case errors.Is(err, ErrNotFound):
		// Deactivated meanwhile.
		return w.unregistered(ctx, phone)
	default:
		return outcome{}, fmt.Errorf("activate link: %w", err)
	}
}

func (w *Worker) active(ctx context.Context, m InboundMessage, link Link) (outcome, error) {
	u, err := w.users.GetByID(ctx, link.UserID)
	if err != nil {
		return outcome{}, fmt.Errorf("get link user: %w", err)
	}
	name := u.DisplayName

	var kind string
	var limit int
	switch m.Kind {
	case KindText:
		body := strings.TrimSpace(m.Body)
		if daftarRe.MatchString(body) {
			// Already linked: answer without the engine, the limit or a usage row.
			return outcome{reply: replyLinked(name)}, nil
		}
		if shortcut(body) != "" {
			// ya/tidak/batal are handled literally by the engine without an AI
			// call, so they bypass the limit and are not recorded.
			reply, err := w.engine.HandleText(ctx, link, name, m)
			if err != nil {
				return w.engineFailed(ctx, m, link, name, err, "", nil)
			}
			return outcome{reply: reply}, nil
		}
		kind, limit = usageKindText, w.textLimit
	case KindImage:
		kind, limit = usageKindPhoto, w.photoLimit
	default:
		return outcome{reply: replyUnsupportedKind}, nil
	}
	used, err := w.usage.Count(ctx, link.UserID, usageChannel, kind, Today(w.now()))
	if err != nil {
		return outcome{}, fmt.Errorf("count usage: %w", err)
	}
	if used >= limit {
		return outcome{reply: replyDailyLimit(name)}, nil
	}

	engCtx, probe := withProviderProbe(ctx)
	var reply string
	if m.Kind == KindText {
		reply, err = w.engine.HandleText(engCtx, link, name, m)
	} else {
		reply, err = w.engine.HandleImage(engCtx, link, name, m)
	}
	if err != nil {
		return w.engineFailed(ctx, m, link, name, err, kind, probe)
	}
	// A message answered without any AI call (e.g. the empty-text tip) is
	// not recorded, so it does not use up the daily limit.
	if probe.called() {
		w.record(ctx, link.UserID, kind, probe, false)
	}
	return outcome{reply: reply}, nil
}

// engineFailed handles an engine error: requeue on shutdown or while
// attempts remain; on the final attempt record the failure (when kind is
// set), and answer with the engine's failed-post notice or a generic one.
func (w *Worker) engineFailed(ctx context.Context, m InboundMessage, link Link, name string, err error, kind string, probe *providerProbe) (outcome, error) {
	// Shutdown (not our own deadline): requeue quietly, record nothing.
	if errors.Is(ctx.Err(), context.Canceled) || m.Attempts < maxAttempts {
		return outcome{}, fmt.Errorf("engine: %w", err)
	}
	slog.Error("whatsapp worker: engine failed on final attempt", "wamid", m.WAMID, "error", err)
	if kind != "" {
		w.record(ctx, link.UserID, kind, probe, true)
	}
	notice, ferr := w.engine.FailedPostReply(ctx, link, name, m.WAMID)
	if ferr != nil {
		slog.Error("whatsapp worker: failed-post reply unavailable", "wamid", m.WAMID, "error", ferr)
	}
	if notice == "" {
		notice = replyNotProcessed(name)
	}
	return outcome{reply: notice, failed: true}, nil
}

// record writes the message's ai_usage row. A write failure is logged, not
// returned: the engine already ran and must not run again for it.
func (w *Worker) record(ctx context.Context, userID, kind string, probe *providerProbe, engineFailed bool) {
	provider, aiFailed := probe.result()
	status := usageStatusOK
	if engineFailed || aiFailed {
		status = usageFailed
	}
	if err := w.usage.Record(ctx, userID, usageChannel, kind, provider, status); err != nil {
		slog.Error("whatsapp worker: record usage failed", "user_id", userID, "error", err)
	}
}
