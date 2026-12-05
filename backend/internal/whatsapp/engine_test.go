package whatsapp

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
	"testing"
	"time"

	"cashflow-backend/internal/ai"
	"cashflow-backend/internal/ledger"
)

var engineNow = time.Date(2026, 12, 4, 3, 0, 0, 0, time.UTC) // Jumat 10:00 WIB

type harness struct {
	e     *Engine
	chat  *fakeChat
	led   *fakeLedger
	store *memorySessionStore
	now   time.Time
	link  Link
	seq   int
}

func newHarness() *harness {
	h := &harness{chat: &fakeChat{}, led: newFakeLedger(), store: newMemorySessionStore(), now: engineNow}
	h.link = Link{ID: "link-1", PhoneE164: "+6281200000000", UserID: "user-1", WorkspaceID: "ws-1", DefaultAccountID: "acc-kas", Status: StatusActive}
	h.e = NewEngine(h.chat, h.store, h.led, 0.8, func() time.Time { return h.now })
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
