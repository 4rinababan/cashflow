package whatsapp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"testing"
	"time"

	"cashflow-backend/internal/ai"
	"cashflow-backend/internal/ledger"
	"cashflow-backend/internal/receipts"
	"cashflow-backend/internal/receiptstore"
)

var engineNow = time.Date(2026, 12, 4, 3, 0, 0, 0, time.UTC) // Jumat 10:00 WIB

type harness struct {
	e       *Engine
	chat    *fakeChat
	led     *fakeLedger
	store   *memorySessionStore
	scanner *fakeScanner
	photos  *fakePhotoSaver
	media   *fakeMedia
	waits   []time.Duration
	now     time.Time
	link    Link
	seq     int
}

func newHarness() *harness {
	h := &harness{chat: &fakeChat{}, led: newFakeLedger(), store: newMemorySessionStore(), now: engineNow,
		scanner: &fakeScanner{}, photos: &fakePhotoSaver{}, media: &fakeMedia{}}
	h.link = Link{ID: "link-1", PhoneE164: "+6281200000000", UserID: "user-1", WorkspaceID: "ws-1", DefaultAccountID: "acc-kas", Status: StatusActive}
	h.e = NewEngine(h.chat, h.store, h.led, h.scanner, h.photos, h.media, 0.8, func() time.Time { return h.now })
	h.e.wait = func(_ context.Context, d time.Duration) error {
		h.waits = append(h.waits, d)
		return nil
	}
	return h
}

// send handles text as a new message (fresh wamid) with the given scripted
// model replies queued first.
func (h *harness) send(t *testing.T, text string, aiReplies ...string) string {
	t.Helper()
	h.seq++
	return h.sendAs(t, fmt.Sprintf("wamid.%d", h.seq), text, aiReplies...)
}

func (h *harness) sendAs(t *testing.T, wamid, text string, aiReplies ...string) string {
	t.Helper()
	h.chat.replies = append(h.chat.replies, aiReplies...)
	reply, err := h.e.HandleText(context.Background(), h.link, "Budi", InboundMessage{ID: "in-" + wamid, WAMID: wamid, FromPhone: h.link.PhoneE164, Kind: KindText, Body: text, ReceivedAt: h.now})
	if err != nil {
		t.Fatalf("HandleText(%q): %v", text, err)
	}
	return reply
}

func (h *harness) session(t *testing.T) Session {
	t.Helper()
	s, err := h.store.Load(context.Background(), h.link.ID)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func item(dir string, idr any, date, cat, note string) map[string]any {
	m := map[string]any{"direction": nil, "amount_idr": idr, "occurred_on": nil, "category": nil, "account": nil, "note": note}
	if dir != "" {
		m["direction"] = dir
	}
	if date != "" {
		m["occurred_on"] = date
	}
	if cat != "" {
		m["category"] = cat
	}
	return m
}

func aiJSON(intent string, conf float64, reply string, items ...map[string]any) string {
	if items == nil {
		items = []map[string]any{}
	}
	b, _ := json.Marshal(map[string]any{"intent": intent, "items": items, "missing": []string{}, "confidence": conf, "reply": reply})
	return string(b)
}

func jakartaDate(t *testing.T, tm time.Time) string {
	t.Helper()
	return tm.In(Jakarta).Format("2006-01-02")
}

func TestHandleText_CompleteTextAutoPosts(t *testing.T) {
	h := newHarness()
	reply := h.send(t, "beli es 2000 senin kemarin", aiJSON("create", 0.95, "", item("expense", 2000, "2026-11-30", "Food", "es")))

	if len(h.led.inserted) != 1 {
		t.Fatalf("creates = %d, want 1", len(h.led.inserted))
	}
	in := h.led.inserted[0]
	if in.Direction != ledger.DirectionExpense || in.AmountMinor != 200000 || in.Source != ledger.SourceWhatsApp ||
		in.Currency != "IDR" || in.AccountID != "acc-kas" || in.CategoryID != "cat-food" || in.Note != "es" {
		t.Fatalf("create input = %+v", in)
	}
	if got := jakartaDate(t, in.OccurredAt); got != "2026-11-30" {
		t.Fatalf("occurred = %s", got)
	}
	if in.IdempotencyKey != IdempotencyKey("wamid.1", 0) {
		t.Fatalf("key = %q", in.IdempotencyKey)
	}
	tx := h.led.txs["tx-1"]
	if tx.CreatedByUserID != "user-1" {
		t.Fatalf("created by = %q", tx.CreatedByUserID)
	}
	if !strings.HasPrefix(reply, "✅ Tercatat, Budi:") {
		t.Fatalf("reply = %q", reply)
	}
	for _, want := range []string{"Pengeluaran Food Rp2.000", "30 Nov 2026", "akun Kas", "Ketik *batal* dalam 15 menit untuk membatalkan."} {
		if !strings.Contains(reply, want) {
			t.Fatalf("reply %q missing %q", reply, want)
		}
	}
	s := h.session(t)
	if len(s.LastTxIDs) != 1 || s.LastTxIDs[0] != "tx-1" || s.LastTxAt == nil || s.Pending != nil {
		t.Fatalf("session = %+v", s)
	}
	if !s.ExpiresAt.Equal(engineNow.Add(30 * time.Minute)) {
		t.Fatalf("expires = %v", s.ExpiresAt)
	}

	// Request shape: system prompt without the user's text, user text only in
	// the last user message.
	req := h.chat.reqs[0]
	if req.MaxTokens != 2000 || req.Temperature != 0.1 {
		t.Fatalf("req params = %d %v", req.MaxTokens, req.Temperature)
	}
	if req.Messages[0].Role != "system" || strings.Contains(req.Messages[0].Text, "beli es") {
		t.Fatalf("system message wrong or contains user text")
	}
	last := req.Messages[len(req.Messages)-1]
	if last.Role != "user" || !strings.Contains(last.Text, "beli es 2000 senin kemarin") {
		t.Fatalf("last message = %+v", last)
	}
}

func TestHandleText_MissingAmountAsksThenAnswerPosts(t *testing.T) {
	h := newHarness()
	reply := h.send(t, "saya beli mie tadi", aiJSON("create", 0.9, "", item("expense", nil, "", "Food", "mie")))
	if len(h.led.inserted) != 0 {
		t.Fatalf("posted without amount")
	}
	if reply != "Berapa totalnya, Budi?" {
		t.Fatalf("reply = %q", reply)
	}
	s := h.session(t)
	if s.Pending == nil || len(s.Pending.Missing) != 1 || s.Pending.Missing[0] != "amount" {
		t.Fatalf("pending = %+v", s.Pending)
	}

	reply = h.send(t, "10rb", aiJSON("answer", 0.9, "", item("", 10000, "", "", "")))
	if len(h.led.inserted) != 1 {
		t.Fatalf("creates = %d, want 1 (reply %q)", len(h.led.inserted), reply)
	}
	in := h.led.inserted[0]
	if in.AmountMinor != 1000000 || in.Note != "mie" || in.CategoryID != "cat-food" || in.Direction != ledger.DirectionExpense {
		t.Fatalf("create = %+v", in)
	}
	if jakartaDate(t, in.OccurredAt) != "2026-12-04" {
		t.Fatalf("date = %v", in.OccurredAt)
	}
	if !strings.HasPrefix(reply, "✅ Tercatat, Budi:") {
		t.Fatalf("reply = %q", reply)
	}
	// The pending draft reached the model with the second message.
	last := h.chat.reqs[1].Messages[len(h.chat.reqs[1].Messages)-1]
	if !strings.Contains(last.Text, "mie") || !strings.Contains(last.Text, "10rb") {
		t.Fatalf("second user message lacks draft or text: %q", last.Text)
	}
	if h.session(t).Pending != nil {
		t.Fatalf("pending not cleared")
	}
}

func TestHandleText_AnswerAmountNotInAnswerNeedsConfirm(t *testing.T) {
	h := newHarness()
	h.send(t, "saya beli mie tadi", aiJSON("create", 0.9, "", item("expense", nil, "", "Food", "mie")))
	reply := h.send(t, "sepuluh ribu", aiJSON("answer", 0.9, "", item("", 10000, "", "", "")))
	if len(h.led.inserted) != 0 || !strings.HasSuffix(reply, "Simpan? (ya/tidak)") {
		t.Fatalf("creates=%d reply=%q", len(h.led.inserted), reply)
	}
}

func TestHandleText_AmountNotInTextNeedsConfirm(t *testing.T) {
	h := newHarness()
	reply := h.send(t, "beli kopi dua puluh ribu", aiJSON("create", 0.95, "", item("expense", 20000, "2026-12-04", "Food", "kopi")))
	if len(h.led.inserted) != 0 {
		t.Fatalf("auto-posted an amount not in the text")
	}
	if !strings.HasPrefix(reply, "Budi, saya catat ini ya:\n") || !strings.HasSuffix(reply, "\nSimpan? (ya/tidak)") || !strings.Contains(reply, "Rp20.000") {
		t.Fatalf("reply = %q", reply)
	}
	if s := h.session(t); s.Pending == nil || !s.Pending.NeedsConfirm {
		t.Fatalf("pending = %+v", s.Pending)
	}

	reply = h.send(t, "Ya")
	if len(h.led.inserted) != 1 || h.led.inserted[0].AmountMinor != 2000000 {
		t.Fatalf("confirm did not post: %+v", h.led.inserted)
	}
	if h.led.inserted[0].IdempotencyKey != IdempotencyKey("wamid.1", 0) {
		t.Fatalf("confirm key should come from the draft's message")
	}
	if !strings.HasPrefix(reply, "✅ Tercatat, Budi:") || len(h.chat.reqs) != 1 {
		t.Fatalf("reply = %q, ai calls = %d", reply, len(h.chat.reqs))
	}
}

func TestHandleText_LowConfidenceNeedsConfirm(t *testing.T) {
	h := newHarness()
	reply := h.send(t, "beli es 2000", aiJSON("create", 0.6, "", item("expense", 2000, "", "Food", "es")))
	if len(h.led.inserted) != 0 || !strings.HasSuffix(reply, "Simpan? (ya/tidak)") {
		t.Fatalf("creates=%d reply=%q", len(h.led.inserted), reply)
	}
}

func TestHandleText_YaWithNothingPending(t *testing.T) {
	h := newHarness()
	reply := h.send(t, "  ok ")
	if reply != "Tidak ada transaksi yang menunggu konfirmasi, Budi." {
		t.Fatalf("reply = %q", reply)
	}
	if len(h.chat.reqs) != 0 {
		t.Fatalf("shortcut called the AI")
	}
}

func TestHandleText_YaAfterExpiryNothingPending(t *testing.T) {
	h := newHarness()
	h.send(t, "beli es 2000", aiJSON("create", 0.6, "", item("expense", 2000, "", "Food", "es")))
	h.now = h.now.Add(31 * time.Minute)
	reply := h.send(t, "ya")
	if reply != "Tidak ada transaksi yang menunggu konfirmasi, Budi." || len(h.led.inserted) != 0 {
		t.Fatalf("reply=%q creates=%d", reply, len(h.led.inserted))
	}
}

func TestHandleText_TidakDropsPending(t *testing.T) {
	h := newHarness()
	h.send(t, "beli es 2000", aiJSON("create", 0.6, "", item("expense", 2000, "", "Food", "es")))
	if reply := h.send(t, "tidak"); reply != "Oke, tidak jadi dicatat." {
		t.Fatalf("reply = %q", reply)
	}
	if h.session(t).Pending != nil {
		t.Fatalf("pending kept")
	}
	if reply := h.send(t, "ya"); reply != "Tidak ada transaksi yang menunggu konfirmasi, Budi." || len(h.led.inserted) != 0 {
		t.Fatalf("reply=%q creates=%d", reply, len(h.led.inserted))
	}
}

func TestHandleText_BatalWithin15Min(t *testing.T) {
	h := newHarness()
	h.send(t, "beli es 2000", aiJSON("create", 0.95, "", item("expense", 2000, "", "Food", "es")))
	h.now = h.now.Add(10 * time.Minute)
	reply := h.send(t, "Batal")
	if !strings.HasPrefix(reply, "↩️ Dibatalkan: ") || !strings.Contains(reply, "Rp2.000") {
		t.Fatalf("reply = %q", reply)
	}
	if h.led.txs["tx-1"].DeletedAt == nil {
		t.Fatalf("not deleted")
	}
	if s := h.session(t); len(s.LastTxIDs) != 0 || s.LastTxAt != nil {
		t.Fatalf("last tx not cleared: %+v", s)
	}
}

func TestHandleText_BatalAfter15Min(t *testing.T) {
	h := newHarness()
	h.send(t, "beli es 2000", aiJSON("create", 0.95, "", item("expense", 2000, "", "Food", "es")))
	h.now = h.now.Add(16 * time.Minute)
	reply := h.send(t, "batal")
	if reply != "Transaksi itu sudah lewat 15 menit. Ubah atau hapus lewat aplikasi ya, Budi." {
		t.Fatalf("reply = %q", reply)
	}
	if h.led.txs["tx-1"].DeletedAt != nil {
		t.Fatalf("deleted after 15 min")
	}
}

func TestHandleText_BatalOnlyOwnWhatsAppTransactions(t *testing.T) {
	cases := map[string]ledger.Transaction{
		"app source": {ID: "tx-app", WorkspaceID: "ws-1", CreatedByUserID: "user-1", Source: ledger.SourceApp, AmountMinor: 100000, Direction: ledger.DirectionExpense},
		"other user": {ID: "tx-app", WorkspaceID: "ws-1", CreatedByUserID: "user-2", Source: ledger.SourceWhatsApp, AmountMinor: 100000, Direction: ledger.DirectionExpense},
	}
	for name, tx := range cases {
		t.Run(name, func(t *testing.T) {
			h := newHarness()
			h.led.put(tx)
			at := h.now.Add(-time.Minute)
			if err := h.store.Save(context.Background(), Session{LinkID: h.link.ID, LastTxIDs: []string{tx.ID}, LastTxAt: &at, ExpiresAt: h.now.Add(10 * time.Minute)}); err != nil {
				t.Fatal(err)
			}
			reply := h.send(t, "undo")
			if reply != "Transaksi itu sudah lewat 15 menit. Ubah atau hapus lewat aplikasi ya, Budi." {
				t.Fatalf("reply = %q", reply)
			}
			if h.led.txs[tx.ID].DeletedAt != nil {
				t.Fatalf("deleted a transaction not created by this link via WhatsApp")
			}
		})
	}
}

func TestHandleText_MultipleItems(t *testing.T) {
	h := newHarness()
	reply := h.send(t, "makan 35rb dan parkir 5000", aiJSON("create", 0.9, "",
		item("expense", 35000, "", "Food", "makan"), item("expense", 5000, "", "Transport", "parkir")))
	if len(h.led.inserted) != 2 {
		t.Fatalf("creates = %d", len(h.led.inserted))
	}
	if h.led.inserted[0].IdempotencyKey != IdempotencyKey("wamid.1", 0) || h.led.inserted[1].IdempotencyKey != IdempotencyKey("wamid.1", 1) {
		t.Fatalf("keys wrong")
	}
	if h.led.inserted[0].AmountMinor != 3500000 || h.led.inserted[1].AmountMinor != 500000 {
		t.Fatalf("amounts wrong: %+v", h.led.inserted)
	}
	if !strings.Contains(reply, "Food Rp35.000") || !strings.Contains(reply, "Transport Rp5.000") || strings.Count(reply, "\n") < 3 {
		t.Fatalf("reply = %q", reply)
	}
	if s := h.session(t); len(s.LastTxIDs) != 2 {
		t.Fatalf("last tx = %v", s.LastTxIDs)
	}
}

func TestHandleText_SixItemsKeepsFive(t *testing.T) {
	h := newHarness()
	var items []map[string]any
	for i := 1; i <= 6; i++ {
		items = append(items, item("expense", i*1000, "", "Food", fmt.Sprintf("x%d", i)))
	}
	reply := h.send(t, "a 1000 b 2000 c 3000 d 4000 e 5000 f 6000", aiJSON("create", 0.9, "", items...))
	if len(h.led.inserted) != 5 {
		t.Fatalf("creates = %d, want 5", len(h.led.inserted))
	}
	if !strings.Contains(reply, "5 transaksi") {
		t.Fatalf("reply does not mention the cap: %q", reply)
	}
}

func TestHandleText_FutureDateAsksDate(t *testing.T) {
	h := newHarness()
	reply := h.send(t, "beli es 2000 besok", aiJSON("create", 0.95, "", item("expense", 2000, "2026-12-05", "Food", "es")))
	if len(h.led.inserted) != 0 || reply != "Tanggalnya kapan, Budi? Contoh: kemarin, 30 Nov." {
		t.Fatalf("creates=%d reply=%q", len(h.led.inserted), reply)
	}
	reply = h.send(t, "kemarin", aiJSON("answer", 0.9, "", item("", nil, "2026-12-03", "", "")))
	if len(h.led.inserted) != 1 || jakartaDate(t, h.led.inserted[0].OccurredAt) != "2026-12-03" {
		t.Fatalf("answer did not post: %q %+v", reply, h.led.inserted)
	}
}

func TestHandleText_AmountOverCapRejected(t *testing.T) {
	h := newHarness()
	reply := h.send(t, "beli rumah 2000000000", aiJSON("create", 0.95, "Tercatat!", item("expense", 2000000000, "", "Other Expense", "rumah")))
	if len(h.led.inserted) != 0 || reply != "Berapa totalnya, Budi?" {
		t.Fatalf("creates=%d reply=%q", len(h.led.inserted), reply)
	}
}

func TestHandleText_AIErrorRepliesBusy(t *testing.T) {
	for name, setup := range map[string]func(*fakeChat){
		"provider error": func(c *fakeChat) { c.err = &ai.StatusError{Provider: "x", Code: 503} },
		"unparseable":    func(c *fakeChat) { c.replies = []string{"maaf saya tidak paham"} },
	} {
		t.Run(name, func(t *testing.T) {
			h := newHarness()
			h.send(t, "beli es 2000", aiJSON("create", 0.6, "", item("expense", 2000, "", "Food", "es")))
			setup(h.chat)
			reply := h.send(t, "parkir 5000")
			if reply != "Maaf Budi, AI sedang sibuk. Coba lagi sebentar atau catat lewat aplikasi." {
				t.Fatalf("reply = %q", reply)
			}
			s := h.session(t)
			if s.Pending == nil || s.Pending.Items[0].AmountMinor != 200000 {
				t.Fatalf("pending changed: %+v", s.Pending)
			}
			if len(s.History) != 4 || s.History[2].Text != "parkir 5000" || s.History[3].Role != "assistant" {
				t.Fatalf("history = %+v", s.History)
			}
		})
	}
}

func TestHandleText_HistoryKeepsLastTen(t *testing.T) {
	h := newHarness()
	for i := 1; i <= 7; i++ {
		h.send(t, fmt.Sprintf("halo %d", i), aiJSON("smalltalk", 1, fmt.Sprintf("hai %d", i)))
	}
	s := h.session(t)
	if len(s.History) != 10 {
		t.Fatalf("history len = %d", len(s.History))
	}
	if s.History[0].Text != "halo 3" || s.History[9].Text != "hai 7" || s.History[9].Role != "assistant" {
		t.Fatalf("history = %+v", s.History)
	}
	// The 7th request carried the 10 stored turns plus system and current.
	if got := len(h.chat.reqs[6].Messages); got != 12 {
		t.Fatalf("messages in 7th request = %d", got)
	}
	long := strings.Repeat("a", 600)
	h.send(t, long, aiJSON("smalltalk", 1, ""))
	s = h.session(t)
	if n := len([]rune(s.History[8].Text)); n != 500 {
		t.Fatalf("turn not truncated: %d", n)
	}
	if !strings.HasPrefix(s.History[9].Text, "Saya bisa bantu mencatat") {
		t.Fatalf("empty smalltalk reply fallback = %q", s.History[9].Text)
	}
}

func TestHandleText_DuplicateWAMIDDoesNotDoublePost(t *testing.T) {
	h := newHarness()
	js := aiJSON("create", 0.95, "", item("expense", 2000, "", "Food", "es"))
	h.sendAs(t, "wamid.dup", "beli es 2000", js)
	reply := h.sendAs(t, "wamid.dup", "beli es 2000", js)
	if h.led.live() != 1 || len(h.led.inserted) != 1 {
		t.Fatalf("transactions = %d", h.led.live())
	}
	if !strings.HasPrefix(reply, "✅ Tercatat, Budi:") {
		t.Fatalf("replay reply = %q", reply)
	}
	if s := h.session(t); len(s.LastTxIDs) != 1 {
		t.Fatalf("last tx ids = %v", s.LastTxIDs)
	}
}

func TestHandleText_ModelCannotPickForeignCategoryOrAccount(t *testing.T) {
	h := newHarness()
	it := item("expense", 2000, "", "cat-of-other-workspace", "es")
	it["account"] = "acc-other"
	h.send(t, "beli es 2000", aiJSON("create", 0.95, "", it))
	if len(h.led.inserted) != 1 {
		t.Fatalf("creates = %d", len(h.led.inserted))
	}
	in := h.led.inserted[0]
	if in.CategoryID != "cat-other-exp" || in.AccountID != "acc-kas" {
		t.Fatalf("resolved outside workspace lists: %+v", in)
	}
}

func TestIdempotencyKey_Format(t *testing.T) {
	k := IdempotencyKey("wamid.HBgM==", 3)
	if !regexp.MustCompile(`^[0-9a-f]{64}$`).MatchString(k) || k == IdempotencyKey("wamid.HBgM==", 4) {
		t.Fatalf("key = %q", k)
	}
}

func TestIntentPrompt_ContainsJakartaDateAndCategories(t *testing.T) {
	led := newFakeLedger()
	p := intentSystemPrompt(engineNow, "Budi", led.cats, led.accounts)
	for _, want := range []string{"Jumat, 4 Desember 2026", "2026-12-04", `"Food" (expense)`, `"Salary" (income)`, `"Kas"`, `"BCA"`, "Budi", "amount_idr"} {
		if !strings.Contains(p, want) {
			t.Fatalf("prompt missing %q:\n%s", want, p)
		}
	}
	for _, unwanted := range []string{"Hobi", "Dompet Lama"} {
		if strings.Contains(p, unwanted) {
			t.Fatalf("prompt lists archived %q", unwanted)
		}
	}
}

func TestParseIntent_RejectsGarbage(t *testing.T) {
	if _, err := parseIntent("no json here"); err == nil {
		t.Fatal("want error")
	}
	got, err := parseIntent("```json\n{\"intent\":\"create\",\"items\":[{\"amount_idr\":\"2000\"}],\"confidence\":\"0.9\"}\n```")
	if err != nil || got.Intent != "create" || len(got.Items) != 1 || got.Confidence != 0.9 {
		t.Fatalf("got %+v %v", got, err)
	}
}

func TestHandleText_AnswerToConfirmDraftNeverAutoPosts(t *testing.T) {
	h := newHarness()
	h.send(t, "beli es 2000", aiJSON("create", 0.6, "", item("expense", 2000, "", "Food", "es")))
	reply := h.send(t, "itu buat es teh", aiJSON("answer", 0.99, "", item("expense", 2000, "", "Food", "es teh")))
	if len(h.led.inserted) != 0 || !strings.HasSuffix(reply, "Simpan? (ya/tidak)") {
		t.Fatalf("creates=%d reply=%q", len(h.led.inserted), reply)
	}
}

func (h *harness) handle(wamid, text string, aiReplies ...string) (string, error) {
	h.chat.replies = append(h.chat.replies, aiReplies...)
	return h.e.HandleText(context.Background(), h.link, "Budi", InboundMessage{WAMID: wamid, FromPhone: h.link.PhoneE164, Kind: KindText, Body: text, ReceivedAt: h.now})
}

func TestHandleText_PartialPostRetryResumesFromStoredDraft(t *testing.T) {
	h := newHarness()
	h.led.failNote, h.led.failCount = "parkir", 1
	text := "makan 35rb dan parkir 5000"
	first := aiJSON("create", 0.9, "", item("expense", 35000, "", "Food", "makan"), item("expense", 5000, "", "Transport", "parkir"))
	if _, err := h.handle("wamid.multi", text, first); err == nil {
		t.Fatal("want error from the failed second item")
	}
	s := h.session(t)
	if len(s.LastTxIDs) != 1 || s.Pending == nil || s.Pending.PostingWAMID != "wamid.multi" {
		t.Fatalf("progress not saved: %+v", s)
	}

	// A reordered model reply on retry must not be used.
	reordered := aiJSON("create", 0.9, "", item("expense", 5000, "", "Transport", "parkir"), item("expense", 35000, "", "Food", "makan"))
	reply, err := h.handle("wamid.multi", text, reordered)
	if err != nil {
		t.Fatal(err)
	}
	if len(h.chat.reqs) != 1 {
		t.Fatalf("retry called the AI (%d calls)", len(h.chat.reqs))
	}
	if h.led.live() != 2 || len(h.led.inserted) != 2 || h.led.inserted[0].Note != "makan" || h.led.inserted[1].Note != "parkir" {
		t.Fatalf("inserted = %+v", h.led.inserted)
	}
	if !strings.HasPrefix(reply, "✅ Tercatat, Budi:") || !strings.Contains(reply, "Rp35.000") || !strings.Contains(reply, "Rp5.000") {
		t.Fatalf("reply = %q", reply)
	}
	s = h.session(t)
	if s.Pending != nil || len(s.LastTxIDs) != 2 || len(s.History) != 2 {
		t.Fatalf("session after resume = %+v", s)
	}
}

func TestHandleText_PartialPostFailureCanBeUndone(t *testing.T) {
	h := newHarness()
	h.led.failNote, h.led.failCount = "parkir", 100
	js := aiJSON("create", 0.9, "", item("expense", 35000, "", "Food", "makan"), item("expense", 5000, "", "Transport", "parkir"))
	if _, err := h.handle("wamid.multi", "makan 35rb dan parkir 5000", js); err == nil {
		t.Fatal("want error")
	}
	if _, err := h.handle("wamid.multi", "makan 35rb dan parkir 5000"); err == nil {
		t.Fatal("want error on retry too")
	}
	if s := h.session(t); len(s.LastTxIDs) != 1 || s.LastTxIDs[0] != "tx-1" {
		t.Fatalf("last tx = %v", s.LastTxIDs)
	}
	reply, err := h.e.FailedPostReply(context.Background(), h.link, "Budi", "wamid.multi")
	if err != nil || !strings.HasPrefix(reply, "⚠️ Sebagian tercatat, Budi:") || !strings.Contains(reply, "Rp35.000") || strings.Contains(reply, "Rp5.000") {
		t.Fatalf("failure reply = %q %v", reply, err)
	}
	if h.session(t).Pending != nil {
		t.Fatal("draft not cleared after final failure")
	}
	if r, _ := h.e.FailedPostReply(context.Background(), h.link, "Budi", "wamid.other"); r != "" {
		t.Fatalf("unrelated wamid reply = %q", r)
	}
	if reply := h.send(t, "batal"); !strings.HasPrefix(reply, "↩️ Dibatalkan: ") || h.led.txs["tx-1"].DeletedAt == nil {
		t.Fatalf("batal reply = %q", reply)
	}
}

func TestHandleText_LowConfidenceModelConfirmAsksAgain(t *testing.T) {
	h := newHarness()
	h.send(t, "beli es 2000", aiJSON("create", 0.6, "", item("expense", 2000, "", "Food", "es")))
	reply := h.send(t, "oke deh kayaknya", aiJSON("confirm", 0.5, ""))
	if len(h.led.inserted) != 0 || !strings.HasPrefix(reply, "Budi, saya catat ini ya:\n") || !strings.HasSuffix(reply, "Simpan? (ya/tidak)") {
		t.Fatalf("creates=%d reply=%q", len(h.led.inserted), reply)
	}
	h.send(t, "oke simpan aja deh", aiJSON("confirm", 0.95, ""))
	if len(h.led.inserted) != 1 {
		t.Fatalf("confident model confirm did not post")
	}
}

func TestHandleText_LowConfidenceModelCancelAsksForBatal(t *testing.T) {
	h := newHarness()
	h.send(t, "beli es 2000", aiJSON("create", 0.95, "", item("expense", 2000, "", "Food", "es")))
	reply := h.send(t, "hapus yang tadi kali ya", aiJSON("cancel_last", 0.5, ""))
	if reply != "Ketik *batal* untuk membatalkan transaksi terakhir, Budi." || h.led.txs["tx-1"].DeletedAt != nil {
		t.Fatalf("reply=%q deleted=%v", reply, h.led.txs["tx-1"].DeletedAt != nil)
	}
}

// ----- receipt photos (HandleImage) -----

// jpegBytes is a minimal JPEG header: enough for content sniffing.
var jpegBytes = append([]byte{0xFF, 0xD8, 0xFF, 0xE0, 0x00, 0x10, 'J', 'F', 'I', 'F', 0x00}, make([]byte, 64)...)

type fakeScanner struct {
	draft receipts.Draft
	err   error
	calls int
	mime  string
}

func (f *fakeScanner) Scan(_ context.Context, image []byte, mimeType string) (receipts.Draft, error) {
	f.calls++
	f.mime = mimeType
	if f.err != nil {
		return receipts.Draft{}, f.err
	}
	return f.draft, nil
}

type savedPhoto struct{ workspaceID, userID, source string }

type fakePhotoSaver struct {
	err   error
	saved []savedPhoto
}

func (f *fakePhotoSaver) Save(_ context.Context, workspaceID, userID, source string, image []byte) (string, error) {
	if f.err != nil {
		return "", f.err
	}
	f.saved = append(f.saved, savedPhoto{workspaceID, userID, source})
	return fmt.Sprintf("photo-%d", len(f.saved)), nil
}

// fakeMedia returns errs in order (one per call), then data.
type fakeMedia struct {
	data     []byte
	errs     []error
	calls    int
	maxBytes int64
}

func (f *fakeMedia) DownloadMedia(_ context.Context, wamid string, maxBytes int64) ([]byte, error) {
	f.calls++
	f.maxBytes = maxBytes
	if len(f.errs) > 0 {
		err := f.errs[0]
		f.errs = f.errs[1:]
		return nil, err
	}
	return f.data, nil
}

func kopiDraft(conf float64) receipts.Draft {
	d := time.Date(2026, 11, 17, 0, 0, 0, 0, time.UTC)
	return receipts.Draft{Merchant: "Kopi Kenangan", OccurredAt: &d, Currency: "IDR", TotalMinor: 5450000, CategoryGuess: "Food", Confidence: conf}
}

func (h *harness) image(t *testing.T, wamid, caption string, aiReplies ...string) string {
	t.Helper()
	h.chat.replies = append(h.chat.replies, aiReplies...)
	reply, err := h.e.HandleImage(context.Background(), h.link, "Budi", InboundMessage{WAMID: wamid, FromPhone: h.link.PhoneE164, Kind: KindImage, MediaRef: "media-1", Caption: caption, ReceivedAt: h.now})
	if err != nil {
		t.Fatalf("HandleImage: %v", err)
	}
	return reply
}

func photoHarness(d receipts.Draft) *harness {
	h := newHarness()
	h.media.data = jpegBytes
	h.scanner.draft = d
	return h
}

func TestHandleImage_AlwaysAsksConfirm(t *testing.T) {
	h := photoHarness(kopiDraft(0.99))
	reply := h.image(t, "wamid.photo", "")

	want := "Struk *Kopi Kenangan* terbaca:\n- Pengeluaran Food Rp54.500, 17 Nov 2026, akun Kas.\nSimpan? (ya/tidak)"
	if reply != want {
		t.Fatalf("reply = %q, want %q", reply, want)
	}
	if len(h.led.inserted) != 0 {
		t.Fatalf("photo auto-posted (%d creates)", len(h.led.inserted))
	}
	if len(h.chat.reqs) != 0 {
		t.Fatalf("text model called without a caption")
	}
	if h.media.maxBytes != receiptstore.MaxImageBytes {
		t.Fatalf("download cap = %d", h.media.maxBytes)
	}
	if len(h.photos.saved) != 1 || h.photos.saved[0] != (savedPhoto{"ws-1", "user-1", "whatsapp"}) {
		t.Fatalf("saved = %+v", h.photos.saved)
	}
	if h.scanner.mime != "image/jpeg" {
		t.Fatalf("scan mime = %q", h.scanner.mime)
	}
	p := h.session(t).Pending
	if p == nil || !p.FromPhoto || !p.NeedsConfirm || p.SourceWAMID != "wamid.photo" || len(p.Items) != 1 {
		t.Fatalf("pending = %+v", p)
	}
	if it := p.Items[0]; it.ReceiptPhotoID != "photo-1" || it.AmountMinor != 5450000 || it.Direction != ledger.DirectionExpense || it.Category != "Food" || it.Account != "Kas" || it.OccurredOn != "2026-11-17" {
		t.Fatalf("item = %+v", it)
	}
}

func TestHandleImage_YaPostsWithPhotoAttached(t *testing.T) {
	h := photoHarness(kopiDraft(0.9))
	h.image(t, "wamid.photo", "")
	reply := h.sendAs(t, "wamid.ya", "ya")

	if len(h.led.inserted) != 1 {
		t.Fatalf("creates = %d", len(h.led.inserted))
	}
	in := h.led.inserted[0]
	if in.ReceiptPhotoID != "photo-1" || in.AmountMinor != 5450000 || in.CategoryID != "cat-food" || in.AccountID != "acc-kas" ||
		in.Source != ledger.SourceWhatsApp || in.Note != "Kopi Kenangan" || in.IdempotencyKey != IdempotencyKey("wamid.photo", 0) {
		t.Fatalf("create input = %+v", in)
	}
	if got := jakartaDate(t, in.OccurredAt); got != "2026-11-17" {
		t.Fatalf("occurred = %s", got)
	}
	if !strings.HasPrefix(reply, "✅ Tercatat, Budi:") {
		t.Fatalf("reply = %q", reply)
	}
	if s := h.session(t); s.Pending != nil || len(s.LastTxIDs) != 1 {
		t.Fatalf("session = %+v", s)
	}
}

func TestHandleImage_ScanFailureRepliesUnreadable(t *testing.T) {
	h := photoHarness(receipts.Draft{})
	h.scanner.err = receipts.ErrScanFailed
	reply := h.image(t, "wamid.photo", "")

	if reply != "Struknya kurang terbaca, Budi. Ketik saja, misal: *beli kopi 54500 kemarin*." {
		t.Fatalf("reply = %q", reply)
	}
	if len(h.photos.saved) != 1 {
		t.Fatalf("photo should be stored before the scan (left for the sweep)")
	}
	if s := h.session(t); s.Pending != nil {
		t.Fatalf("pending = %+v", s.Pending)
	}
}

func TestHandleImage_NotAnImage(t *testing.T) {
	h := photoHarness(kopiDraft(0.9))
	h.media.data = []byte("%PDF-1.4 not a photo")
	reply := h.image(t, "wamid.photo", "")

	if reply != "Kirim foto struk (JPG/PNG) ya, Budi." {
		t.Fatalf("reply = %q", reply)
	}
	if len(h.photos.saved) != 0 || h.scanner.calls != 0 {
		t.Fatalf("saved=%d scans=%d", len(h.photos.saved), h.scanner.calls)
	}
}

func TestHandleImage_CaptionSetsAccount(t *testing.T) {
	h := photoHarness(kopiDraft(0.9))
	it := item("expense", nil, "", "", "")
	it["account"] = "BCA"
	reply := h.image(t, "wamid.photo", "pakai BCA", aiJSON("answer", 0.9, "", it))

	if !strings.Contains(reply, "Pengeluaran Food Rp54.500, 17 Nov 2026, akun BCA.") {
		t.Fatalf("reply = %q", reply)
	}
	if len(h.led.inserted) != 0 {
		t.Fatalf("caption posted the photo")
	}
	last := h.chat.reqs[0].Messages[len(h.chat.reqs[0].Messages)-1]
	if !strings.Contains(last.Text, "pakai BCA") || !strings.Contains(last.Text, "Draf tertunda") {
		t.Fatalf("caption request = %q", last.Text)
	}
	h.send(t, "ya")
	if len(h.led.inserted) != 1 || h.led.inserted[0].AccountID != "acc-bca" {
		t.Fatalf("inserted = %+v", h.led.inserted)
	}
}

func TestHandleImage_CaptionCannotChangeAmount(t *testing.T) {
	h := photoHarness(kopiDraft(0.9))
	reply := h.image(t, "wamid.photo", "totalnya 99rb", aiJSON("create", 0.95, "", item("expense", 99000, "", "Food", "kopi")))

	if !strings.Contains(reply, "Rp54.500") || strings.Contains(reply, "Rp99.000") {
		t.Fatalf("reply = %q", reply)
	}
	if p := h.session(t).Pending; p == nil || p.Items[0].AmountMinor != 5450000 {
		t.Fatalf("pending = %+v", p)
	}
	if len(h.led.inserted) != 0 {
		t.Fatalf("caption posted the photo")
	}
}

func TestHandleImage_CaptionConfirmOrCancelDoesNothing(t *testing.T) {
	h := photoHarness(kopiDraft(0.9))
	h.send(t, "beli es 2000", aiJSON("create", 0.95, "", item("expense", 2000, "", "Food", "es")))
	if len(h.led.inserted) != 1 {
		t.Fatal("setup: text did not post")
	}

	reply := h.image(t, "wamid.photo", "ya", aiJSON("confirm", 0.99, "Siap!"))
	if len(h.led.inserted) != 1 || !strings.HasPrefix(reply, "Struk *Kopi Kenangan* terbaca:") {
		t.Fatalf("caption confirm acted: creates=%d reply=%q", len(h.led.inserted), reply)
	}
	reply = h.image(t, "wamid.photo2", "batal", aiJSON("cancel_last", 0.99, ""))
	if h.led.txs["tx-1"].DeletedAt != nil || !strings.HasPrefix(reply, "Struk *Kopi Kenangan* terbaca:") {
		t.Fatalf("caption cancel deleted: reply=%q", reply)
	}
	if p := h.session(t).Pending; p == nil || !p.FromPhoto {
		t.Fatalf("pending = %+v", p)
	}
}

func TestHandleImage_ModelConfirmNeedsLiteralYa(t *testing.T) {
	h := photoHarness(kopiDraft(0.9))
	h.image(t, "wamid.photo", "")
	reply := h.send(t, "sip lanjutkan", aiJSON("confirm", 0.99, ""))
	if len(h.led.inserted) != 0 || !strings.HasPrefix(reply, "Struk *Kopi Kenangan* terbaca:") {
		t.Fatalf("model confirm posted a photo: creates=%d reply=%q", len(h.led.inserted), reply)
	}
	h.send(t, "ya")
	if len(h.led.inserted) != 1 {
		t.Fatalf("literal ya did not post")
	}
}

func TestHandleImage_IllegibleTotalAsksAmount(t *testing.T) {
	d := kopiDraft(0.4)
	d.TotalMinor, d.Merchant = 0, ""
	h := photoHarness(d)
	reply := h.image(t, "wamid.photo", "")
	if reply != "Berapa totalnya, Budi?" {
		t.Fatalf("reply = %q", reply)
	}
	p := h.session(t).Pending
	if p == nil || !p.FromPhoto || !p.NeedsConfirm || len(p.Missing) != 1 || p.Missing[0] != "amount" {
		t.Fatalf("pending = %+v", p)
	}

	reply = h.send(t, "54500", aiJSON("answer", 0.95, "", item("", 54500, "", "", "")))
	if len(h.led.inserted) != 0 {
		t.Fatalf("answer auto-posted a photo draft")
	}
	if !strings.HasPrefix(reply, "Struk terbaca:\n- Pengeluaran Food Rp54.500") || !strings.HasSuffix(reply, "Simpan? (ya/tidak)") {
		t.Fatalf("reply = %q", reply)
	}
	if it := h.session(t).Pending.Items[0]; !it.AmountInText || it.ReceiptPhotoID != "photo-1" {
		t.Fatalf("item = %+v", it)
	}
	h.send(t, "ya")
	if len(h.led.inserted) != 1 || h.led.inserted[0].ReceiptPhotoID != "photo-1" || h.led.inserted[0].AmountMinor != 5450000 {
		t.Fatalf("inserted = %+v", h.led.inserted)
	}
}

func TestHandleImage_DownloadRetriesWhileNotReady(t *testing.T) {
	h := photoHarness(kopiDraft(0.9))
	h.media.errs = []error{&StatusError{Code: 404}, &StatusError{Code: 404}}
	reply := h.image(t, "wamid.photo", "")
	if !strings.HasPrefix(reply, "Struk *Kopi Kenangan* terbaca:") || h.media.calls != 3 {
		t.Fatalf("calls=%d reply=%q", h.media.calls, reply)
	}
	if len(h.waits) != 2 || h.waits[0] != 3*time.Second {
		t.Fatalf("waits = %v", h.waits)
	}
}

func TestHandleImage_DownloadGivesUpAfterThreeRetries(t *testing.T) {
	h := photoHarness(kopiDraft(0.9))
	nf := &StatusError{Code: 404}
	h.media.errs = []error{nf, nf, nf, nf, nf}
	reply := h.image(t, "wamid.photo", "")
	if reply != "Maaf Budi, foto belum bisa diproses. Coba lagi sebentar." {
		t.Fatalf("reply = %q", reply)
	}
	if h.media.calls != 4 || len(h.waits) != 3 || len(h.photos.saved) != 0 {
		t.Fatalf("calls=%d waits=%d saved=%d", h.media.calls, len(h.waits), len(h.photos.saved))
	}
}

func TestHandleImage_DownloadOtherErrorNoRetry(t *testing.T) {
	h := photoHarness(kopiDraft(0.9))
	h.media.errs = []error{&StatusError{Code: 401}}
	reply := h.image(t, "wamid.photo", "")
	if reply != "Maaf Budi, foto belum bisa diproses. Coba lagi sebentar." || h.media.calls != 1 || len(h.waits) != 0 {
		t.Fatalf("calls=%d reply=%q", h.media.calls, reply)
	}
}

func TestHandleImage_StorageDownSkipsScan(t *testing.T) {
	h := photoHarness(kopiDraft(0.9))
	h.photos.err = errors.New("r2 down")
	reply := h.image(t, "wamid.photo", "")
	if reply != "Maaf Budi, foto belum bisa diproses. Coba lagi sebentar." || h.scanner.calls != 0 {
		t.Fatalf("scans=%d reply=%q", h.scanner.calls, reply)
	}
}

func TestHandleImage_NewPhotoReplacesPending(t *testing.T) {
	h := photoHarness(kopiDraft(0.9))
	h.image(t, "wamid.photo1", "")
	d := kopiDraft(0.9)
	d.Merchant, d.TotalMinor = "Warung Bu Sri", 2000000
	h.scanner.draft = d
	reply := h.image(t, "wamid.photo2", "")
	if !strings.HasPrefix(reply, "Struk *Warung Bu Sri* terbaca:") {
		t.Fatalf("reply = %q", reply)
	}
	h.send(t, "ya")
	if len(h.led.inserted) != 1 || h.led.inserted[0].ReceiptPhotoID != "photo-2" || h.led.inserted[0].AmountMinor != 2000000 {
		t.Fatalf("inserted = %+v", h.led.inserted)
	}
}

func TestHandleText_YaMarksItsOwnWAMIDForFailedPostReply(t *testing.T) {
	h := newHarness()
	h.send(t, "beli es 2000", aiJSON("create", 0.5, "", item("expense", 2000, "", "Food", "es")))
	s := h.session(t)
	s.Pending.PostingWAMID = "wamid.stale"
	if err := h.store.Save(context.Background(), s); err != nil {
		t.Fatal(err)
	}
	h.led.failNote, h.led.failCount = "es", 100
	if _, err := h.handle("wamid.ya", "ya"); err == nil {
		t.Fatal("want post error")
	}
	if p := h.session(t).Pending; p == nil || p.PostingWAMID != "wamid.ya" {
		t.Fatalf("pending = %+v", p)
	}
	reply, err := h.e.FailedPostReply(context.Background(), h.link, "Budi", "wamid.ya")
	if err != nil || reply == "" {
		t.Fatalf("failed-post reply = %q %v", reply, err)
	}
}

func (h *harness) sendAt(t *testing.T, wamid, text string, receivedAt time.Time) string {
	t.Helper()
	reply, err := h.e.HandleText(context.Background(), h.link, "Budi", InboundMessage{WAMID: wamid, FromPhone: h.link.PhoneE164, Kind: KindText, Body: text, ReceivedAt: receivedAt})
	if err != nil {
		t.Fatalf("HandleText(%q): %v", text, err)
	}
	return reply
}

func TestHandleImage_YaReceivedBeforeQuestionDoesNotPost(t *testing.T) {
	h := photoHarness(kopiDraft(0.9))
	h.image(t, "wamid.photo", "")
	if p := h.session(t).Pending; p == nil || !p.AskedAt.Equal(engineNow) {
		t.Fatalf("asked at not recorded: %+v", p)
	}

	// "ya" typed during the scan (received before the question was sent).
	h.now = engineNow.Add(2 * time.Second)
	reply := h.sendAt(t, "wamid.early", "ya", engineNow.Add(-5*time.Second))
	if len(h.led.inserted) != 0 {
		t.Fatalf("early ya posted the photo draft")
	}
	if !strings.HasPrefix(reply, "Struk *Kopi Kenangan* terbaca:\n") || !strings.HasSuffix(reply, "Simpan? (ya/tidak)") {
		t.Fatalf("reply = %q", reply)
	}

	h.now = engineNow.Add(time.Minute)
	if reply := h.sendAt(t, "wamid.ya", "ya", engineNow.Add(time.Minute)); !strings.HasPrefix(reply, "✅ Tercatat, Budi:") {
		t.Fatalf("reply = %q", reply)
	}
	if len(h.led.inserted) != 1 || h.led.inserted[0].ReceiptPhotoID != "photo-1" {
		t.Fatalf("inserted = %+v", h.led.inserted)
	}
}
