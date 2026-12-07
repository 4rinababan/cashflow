package ledger

import (
	"context"
	"time"
)

// Source records which channel created a transaction.
type Source string

const (
	SourceApp      Source = "app"
	SourceWhatsApp Source = "whatsapp"
)

// Valid reports whether s is a known source.
func (s Source) Valid() bool { return s == SourceApp || s == SourceWhatsApp }

// Transaction is one posted income or expense. Amounts are fixed-point
// (AmountMinor, integer minor currency units) — never a float, per
// docs/business-rules.md. Deleting one is a soft delete (DeletedAt set) so
// reports can still be reconstructed from history. Scoped by WorkspaceID
// like Account/Category — any member of the workspace can see/edit it,
// not just whoever created it; CreatedByUserID is who actually did,
// recorded for display only.
type Transaction struct {
	ID              string
	WorkspaceID     string
	CreatedByUserID string
	AccountID       string
	CategoryID      string
	Direction       Direction
	AmountMinor     int64
	Currency        string
	OccurredAt      time.Time
	Note            string
	// IdempotencyKey is optional and client-generated (offline replay); the
	// same key within one workspace always resolves to the same transaction.
	IdempotencyKey string
	// Source is the channel that created it (zero value is treated as app).
	Source Source
	// HasReceipt is true when a receipt photo is attached (read-only; derived
	// from receipt_photos, never written through the transaction store).
	HasReceipt bool
	DeletedAt  *time.Time
	CreatedAt  time.Time
	UpdatedAt  *time.Time
}

// TransactionFilter narrows ListByWorkspace. Zero values mean "no filter" for
// AccountID/CategoryID/Direction/From/To; Limit/Offset are normalized by
// Service before reaching the store.
type TransactionFilter struct {
	AccountID  string
	CategoryID string
	// Direction is "" (both) or a Valid direction; the handler rejects any
	// other value before it gets here.
	Direction Direction
	From      *time.Time
	To        *time.Time
	Limit     int
	Offset    int
}

// TransactionStore persists transactions, scoped by WorkspaceID like the
// other stores. ListByWorkspace returns the page plus the total matching
// count (for pagination), never including soft-deleted rows.
//
// Create, when t.IdempotencyKey is set and a transaction with that key
// already exists in t.WorkspaceID, returns that existing transaction instead
// of inserting a new one (deleted or not: a replay must never resurrect or
// duplicate it).
type TransactionStore interface {
	Create(ctx context.Context, t Transaction) (Transaction, error)
	// GetByIdempotencyKey returns the transaction (deleted or not) that key
	// resolved to in the workspace, or ErrNotFound.
	GetByIdempotencyKey(ctx context.Context, workspaceID, key string) (Transaction, error)
	GetByID(ctx context.Context, workspaceID, id string) (Transaction, error)
	ListByWorkspace(ctx context.Context, workspaceID string, filter TransactionFilter) ([]Transaction, int, error)
	Update(ctx context.Context, t Transaction) (Transaction, error)
	// SoftDelete marks the transaction deleted and, in the same statement,
	// hard-deletes its receipt photo row so the object is tombstoned for the
	// sweep.
	SoftDelete(ctx context.Context, workspaceID, id string) error
}

// PhotoAttacher is the slice of receipt storage the ledger needs. Implemented
// by an adapter around internal/receiptstore in cmd/api.
type PhotoAttacher interface {
	CheckAttachable(ctx context.Context, workspaceID, photoID string) error
	Attach(ctx context.Context, workspaceID, photoID, txID string) error
}

// ReceiptURLs issues short-lived URLs for a transaction's receipt photo. It
// returns ErrNotFound when the transaction has no photo.
type ReceiptURLs interface {
	URLForTransaction(ctx context.Context, workspaceID, txID string) (string, time.Time, error)
}
