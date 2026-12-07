// Package receipts turns a photographed receipt into a draft transaction via
// an AI model, never saving anything to the ledger itself —
// the caller (the existing POST /transactions endpoint) does that once the
// user reviews and confirms. See docs/adr/0002-ai-receipt-scanning.md.
package receipts

import (
	"context"
	"time"
)

// LineItem is one line the model read off the receipt.
type LineItem struct {
	Description string
	AmountMinor int64
}

// Draft is what a scan returns: never a database row, only a suggestion for
// the app to pre-fill into the manual "new transaction" form (Phase 3) —
// the user must still press Save.
type Draft struct {
	Merchant      string
	OccurredAt    *time.Time
	Currency      string
	TotalMinor    int64
	CategoryGuess string
	LineItems     []LineItem
	// Confidence is the model's own 0.0-1.0 estimate that the extraction is
	// correct. The server never rejects a low-confidence result outright —
	// docs/adr/0002 requires falling back gracefully, not blocking the user —
	// it is passed through so the app can flag it for extra scrutiny.
	Confidence float64
	// ReceiptPhotoID is set only when the scanned photo was stored for the app
	// to attach to the transaction it creates; empty otherwise.
	ReceiptPhotoID string
	// Provider names the AI provider/model that read the receipt, for the
	// ai_usage audit row. Never sent to the app.
	Provider string
}

// photoSource is the receiptstore source label for photos scanned in the app.
const photoSource = "app"

// PhotoSaver stores a scanned photo and returns its id. Implemented by an
// adapter in main so this package does not import receiptstore.
type PhotoSaver interface {
	Save(ctx context.Context, workspaceID, userID, source string, image []byte) (string, error)
}

// MembershipChecker returns ErrNotWorkspaceMember when the user is not in the
// workspace; any other error is an infrastructure failure.
type MembershipChecker interface {
	RequireMembership(ctx context.Context, workspaceID, userID string) error
}

// ScanStatus is what got recorded about one scan attempt, for rate-limiting
// and abuse visibility only — never the extracted content itself.
type ScanStatus string

const (
	ScanStatusOK     ScanStatus = "ok"
	ScanStatusFailed ScanStatus = "failed"
)

// providerNone is the ai_usage provider for a scan no provider answered.
const providerNone = "none"

// ScanRecord is one audit-log row. Provider is the AI provider that served
// the scan, or providerNone when it failed.
type ScanRecord struct {
	UserID    string
	Status    ScanStatus
	ErrorCode string
	Provider  string
}

// ScanStore persists the audit log used to enforce the per-user daily limit
// (and, in Postgres, the shared ai_usage row the admin dashboard reads).
type ScanStore interface {
	CountSince(ctx context.Context, userID string, since time.Time) (int, error)
	Record(ctx context.Context, r ScanRecord) error
}

// Scanner calls out to the AI model. AIScanner is the real
// implementation; tests use a fake so they never need a live API key.
type Scanner interface {
	Scan(ctx context.Context, image []byte, mimeType string) (Draft, error)
}
