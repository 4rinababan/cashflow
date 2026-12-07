package receipts

import (
	"context"
	"errors"
	"math"
	"strings"
	"testing"
	"time"

	"catetin-backend/internal/ai"
)

type fakeChat struct {
	content string
	err     error
	got     ai.Request
}

func (f *fakeChat) Complete(_ context.Context, req ai.Request) (ai.Response, error) {
	f.got = req
	if f.err != nil {
		return ai.Response{}, f.err
	}
	return ai.Response{Content: f.content, Provider: "fake"}, nil
}

func scanWith(t *testing.T, content string) (Draft, *fakeChat) {
	t.Helper()
	chat := &fakeChat{content: content}
	draft, err := NewAIScanner(chat).Scan(context.Background(), someBytes(), validJPEG)
	if err != nil {
		t.Fatalf("Scan() error = %v", err)
	}
	return draft, chat
}

func TestAIScanner_Scan_MapsNotConfiguredToErrNotConfigured(t *testing.T) {
	scanner := NewAIScanner(&fakeChat{err: ai.ErrNotConfigured})
	if _, err := scanner.Scan(context.Background(), someBytes(), validJPEG); !errors.Is(err, ErrNotConfigured) {
		t.Errorf("error = %v, want ErrNotConfigured", err)
	}
}

func TestAIScanner_Scan_SendsTheExpectedRequestAndParsesTheJSONReply(t *testing.T) {
	content := `{"merchant":"Warung Bu Tini","occurred_at":"2026-09-01","currency":"idr","total_idr":50000,"category_guess":"Food","confidence":0.87,"line_items":[{"description":"Nasi goreng","amount_idr":30000},{"description":"Es teh","amount_idr":20000}]}`
	draft, chat := scanWith(t, content)

	if chat.got.MaxTokens != maxCompletionTokens || chat.got.Temperature != extractionTemperature {
		t.Errorf("MaxTokens/Temperature = %d/%v", chat.got.MaxTokens, chat.got.Temperature)
	}
	msgs := chat.got.Messages
	if len(msgs) != 2 || msgs[0].Role != "system" || msgs[1].Role != "user" {
		t.Fatalf("messages = %+v, want [system, user]", msgs)
	}
	if msgs[0].Text != receiptSystemPrompt {
		t.Errorf("system message is not the receipt prompt")
	}
	if draft.Provider != "fake" {
		t.Errorf("Provider = %q, want the chat's serving provider", draft.Provider)
	}
	if draft.Merchant != "Warung Bu Tini" {
		t.Errorf("Merchant = %q", draft.Merchant)
	}
	if draft.Currency != "IDR" {
		t.Errorf("Currency = %q, want upper-cased IDR", draft.Currency)
	}
	if draft.TotalMinor != 5000000 {
		t.Errorf("TotalMinor = %d", draft.TotalMinor)
	}
	if draft.Confidence != 0.87 {
		t.Errorf("Confidence = %v", draft.Confidence)
	}
	if draft.OccurredAt == nil || !draft.OccurredAt.Equal(time.Date(2026, 9, 1, 0, 0, 0, 0, time.UTC)) {
		t.Errorf("OccurredAt = %v, want 2026-09-01", draft.OccurredAt)
	}
	if len(draft.LineItems) != 2 || draft.LineItems[0].Description != "Nasi goreng" || draft.LineItems[0].AmountMinor != 3000000 {
		t.Errorf("LineItems = %+v", draft.LineItems)
	}
}

func TestScan_IDRTotalIsMinorUnits(t *testing.T) {
	draft, _ := scanWith(t, `{"merchant":"X","occurred_at":"","currency":"IDR","total_idr":35000,"confidence":0.9,"line_items":[]}`)
	if draft.TotalMinor != 3500000 {
		t.Errorf("TotalMinor = %d, want 3500000", draft.TotalMinor)
	}
}

func TestAIScanner_SendsImageAsDataURL(t *testing.T) {
	_, chat := scanWith(t, `{"merchant":"X","total_idr":1}`)
	user := chat.got.Messages[1]
	if !strings.HasPrefix(user.ImageDataURL, "data:image/jpeg;base64,") {
		t.Errorf("ImageDataURL = %q, want data:image/jpeg;base64, prefix", user.ImageDataURL)
	}
	if user.Text == "" {
		t.Errorf("user text empty")
	}
}

func TestAIScanner_Scan_ExtractsJSONEvenWithSurroundingProseOrAFence(t *testing.T) {
	content := "Sure, here you go:\n```json\n{\"merchant\":\"Toko Aman\",\"occurred_at\":\"2026-01-05\",\"currency\":\"IDR\",\"total_idr\":100,\"confidence\":0.5,\"line_items\":[]}\n```"
	draft, _ := scanWith(t, content)
	if draft.Merchant != "Toko Aman" {
		t.Errorf("Merchant = %q, want the model's reply parsed despite the surrounding fence/prose", draft.Merchant)
	}
}

func TestAIScanner_Scan_HandlesAnUnparseableDateGracefully(t *testing.T) {
	draft, _ := scanWith(t, `{"merchant":"?","occurred_at":"","total_idr":0,"confidence":0.1,"line_items":[]}`)
	if draft.OccurredAt != nil {
		t.Errorf("OccurredAt = %v, want nil for an unparseable/blank date", draft.OccurredAt)
	}
}

func TestAIScanner_Scan_PropagatesChainError(t *testing.T) {
	boom := errors.New("boom")
	_, err := NewAIScanner(&fakeChat{err: boom}).Scan(context.Background(), someBytes(), validJPEG)
	if !errors.Is(err, boom) || errors.Is(err, ErrNotConfigured) {
		t.Errorf("error = %v, want wrapped boom", err)
	}
}

func TestAIScanner_Scan_RejectsNonJSONReply(t *testing.T) {
	_, err := NewAIScanner(&fakeChat{content: "not json at all"}).Scan(context.Background(), someBytes(), validJPEG)
	if err == nil {
		t.Fatal("Scan() error = nil, want parse error")
	}
}

func TestToDraft_DateTruncatedAndValidated(t *testing.T) {
	d := receiptExtraction{OccurredAt: "2026-10-13 14:05"}.toDraft()
	if d.OccurredAt == nil || !d.OccurredAt.Equal(time.Date(2026, 10, 13, 0, 0, 0, 0, time.UTC)) {
		t.Errorf("OccurredAt = %v, want 2026-10-13", d.OccurredAt)
	}
	if d := (receiptExtraction{OccurredAt: "13/10/2026"}).toDraft(); d.OccurredAt != nil {
		t.Errorf("OccurredAt = %v, want nil for 13/10/2026", d.OccurredAt)
	}
}

func TestToDraft_StripsTokoLabel(t *testing.T) {
	cases := map[string]string{
		"Toko : Warung Sari": "Warung Sari",
		"toko:Warung Sari":   "Warung Sari",
		"  TOKO :  Sari  ":   "Sari",
		"Toko Aman":          "Toko Aman",
	}
	for in, want := range cases {
		if got := (receiptExtraction{Merchant: in}).toDraft().Merchant; got != want {
			t.Errorf("merchant %q -> %q, want %q", in, got, want)
		}
	}
}

func TestIdrToMinor_Bounds(t *testing.T) {
	cases := []struct{ in, want int64 }{
		{-5, 0},
		{0, 0},
		{1, 100},
		{1_000_000_000, 100_000_000_000},
		{1_000_000_001, 0},
		{math.MaxInt64, 0},
		{math.MinInt64, 0},
	}
	for _, c := range cases {
		if got := idrToMinor(c.in); got != c.want {
			t.Errorf("idrToMinor(%d) = %d, want %d", c.in, got, c.want)
		}
	}
}

func TestToDraft_GuardsTotalAndLineItems(t *testing.T) {
	d := receiptExtraction{TotalIDR: math.MaxInt64, LineItems: []receiptLineItemDTO{{AmountIDR: -1}, {AmountIDR: 500}}}.toDraft()
	if d.TotalMinor != 0 || d.LineItems[0].AmountMinor != 0 || d.LineItems[1].AmountMinor != 50000 {
		t.Errorf("draft = %+v", d)
	}
}

func TestScan_LegacyTotalMinorIsDropped(t *testing.T) {
	draft, _ := scanWith(t, `{"merchant":"X","total_minor":3500000}`)
	if draft.TotalMinor != 0 {
		t.Errorf("TotalMinor = %d, want 0 (legacy field ignored)", draft.TotalMinor)
	}
	draft, _ = scanWith(t, `{"merchant":"X","total_idr":35000,"total_minor":999}`)
	if draft.TotalMinor != 3500000 {
		t.Errorf("TotalMinor = %d, want 3500000 (total_idr wins)", draft.TotalMinor)
	}
}
