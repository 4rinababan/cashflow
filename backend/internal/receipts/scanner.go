package receipts

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"catetin-backend/internal/ai"
)

// maxCompletionTokens is generous on purpose: a reasoning-style model spends
// part of its token budget "thinking" before it emits any visible content, so
// a low cap truncates the answer mid-JSON rather than the reasoning. This is
// not theoretical — live-testing against Gemini (gemini-flash-latest) with
// 1500 reliably cut the JSON off after ~4 fields with finish_reason=length;
// raising it to 6000 (real usage on a 3-line-item receipt: ~3250 tokens of
// reasoning + answer combined) fixed it. Mirrors the same lesson already
// learned the hard way in this workspace's other OpenAI-compatible
// integration (Task Management's ChatAiAssistant).
const maxCompletionTokens = 6000

// extractionTemperature is low: reading a receipt correctly rewards
// consistency over creativity.
const extractionTemperature = 0.2

// AIScanner reads a receipt image through an ai.Chat (typically a fallback
// chain of vision-capable providers) and asks for a plain JSON reply rather
// than relying on provider tool/function-calling, which is inconsistent
// across providers. See docs/adr/0002-ai-receipt-scanning.md.
type AIScanner struct {
	chat ai.Chat
}

// NewAIScanner builds a scanner over chat. When no provider in chat is
// configured, Scan returns ErrNotConfigured.
func NewAIScanner(chat ai.Chat) *AIScanner {
	return &AIScanner{chat: chat}
}

func (s *AIScanner) Scan(ctx context.Context, image []byte, mimeType string) (Draft, error) {
	dataURL := fmt.Sprintf("data:%s;base64,%s", mimeType, base64.StdEncoding.EncodeToString(image))
	resp, err := s.chat.Complete(ctx, ai.Request{
		Messages: []ai.Message{
			{Role: "system", Text: receiptSystemPrompt},
			{Role: "user", Text: "Extract this receipt's fields as instructed.", ImageDataURL: dataURL},
		},
		MaxTokens:   maxCompletionTokens,
		Temperature: extractionTemperature,
	})
	if err != nil {
		if errors.Is(err, ai.ErrNotConfigured) {
			return Draft{}, ErrNotConfigured
		}
		return Draft{}, fmt.Errorf("receipt AI call: %w", err)
	}

	var extracted receiptExtraction
	if err := json.Unmarshal([]byte(ai.ExtractJSON(resp.Content)), &extracted); err != nil {
		return Draft{}, fmt.Errorf("parse extracted JSON: %w", err)
	}
	draft := extracted.toDraft()
	draft.Provider = resp.Provider
	if draft.Provider == "" {
		draft.Provider = "unknown"
	}
	return draft, nil
}

// ----- the extraction prompt and its parsed JSON shape -----

const receiptSystemPrompt = `You read photos of purchase receipts for a personal expense-tracking app. Reply with ONLY a JSON object — no prose, no explanation, no markdown code fence.

Keys:
  merchant        string, the store/merchant name
  occurred_at     string, ISO date YYYY-MM-DD (infer the year if only day/month is printed); empty string if illegible
  currency        string, ISO 4217 currency code; empty string if you cannot tell
  total_idr       integer, the total amount as a whole number exactly as printed on the receipt, with no multiplication or scaling. In Indonesian receipts "." is a thousands separator, not a decimal point: a printed "Rp 35.000" or "35000" becomes 35000. Do not drop or add zeros. 0 if illegible.
  category_guess  string, one of: Food, Transport, Bills, Shopping, Health, Entertainment, Other
  line_items      array of {"description": string, "amount_idr": integer} — amount_idr follows the same "whole number exactly as printed" rule as total_idr above; empty array if none are legible
  confidence      number from 0.0 to 1.0: how confident you are the fields above are correct

Never fabricate a value you cannot actually read — use an empty string, 0, or an empty list instead, and lower confidence accordingly.`

type receiptExtraction struct {
	Merchant      string               `json:"merchant"`
	OccurredAt    string               `json:"occurred_at"`
	Currency      string               `json:"currency"`
	TotalIDR      int64                `json:"total_idr"`
	CategoryGuess string               `json:"category_guess"`
	LineItems     []receiptLineItemDTO `json:"line_items"`
	Confidence    float64              `json:"confidence"`
}

type receiptLineItemDTO struct {
	Description string `json:"description"`
	AmountIDR   int64  `json:"amount_idr"`
}

// minorPerUnit converts the whole-rupiah amounts the model reads into the
// two-decimal fixed-point minor units the Draft and API use.
const minorPerUnit = 100

// maxIDR bounds a believable single receipt amount (one billion rupiah).
const maxIDR = 1_000_000_000

// idrToMinor converts a model-read whole-rupiah amount to minor units. Values
// outside 1..maxIDR (zero, negative, absurdly large) are treated as illegible
// and become 0 so the user confirms/edits the draft; they are never clamped,
// and the bound also rules out int64 overflow.
func idrToMinor(v int64) int64 {
	if v < 1 || v > maxIDR {
		return 0
	}
	return v * minorPerUnit
}

func (e receiptExtraction) toDraft() Draft {
	d := Draft{
		Merchant:      cleanMerchant(e.Merchant),
		Currency:      strings.ToUpper(strings.TrimSpace(e.Currency)),
		TotalMinor:    idrToMinor(e.TotalIDR),
		CategoryGuess: e.CategoryGuess,
		Confidence:    e.Confidence,
	}
	// Models sometimes append a time ("2026-10-13 14:05"); keep the date part.
	date := strings.TrimSpace(e.OccurredAt)
	if len(date) > 10 {
		date = date[:10]
	}
	if parsed, err := time.Parse("2006-01-02", date); err == nil {
		d.OccurredAt = &parsed
	}
	for _, li := range e.LineItems {
		d.LineItems = append(d.LineItems, LineItem{Description: li.Description, AmountMinor: idrToMinor(li.AmountIDR)})
	}
	return d
}

// cleanMerchant trims spaces and a leading "Toko :" / "Toko:" label that
// vision models copy from the receipt header.
func cleanMerchant(s string) string {
	s = strings.TrimSpace(s)
	if len(s) >= 4 && strings.EqualFold(s[:4], "toko") {
		rest := strings.TrimLeft(s[4:], " ")
		if strings.HasPrefix(rest, ":") {
			return strings.TrimSpace(rest[1:])
		}
	}
	return s
}
