package whatsapp

import (
	"context"
	"time"

	"cashflow-backend/internal/ledger"
)

// Turn is one stored conversation turn. Role is "user" or "assistant"; Text
// is truncated to maxTurnRunes.
type Turn struct {
	Role string `json:"role"`
	Text string `json:"text"`
}

// DraftItem is one transaction waiting for missing details or a "ya".
// Category and Account hold names (resolved names once validated); the IDs
// are re-resolved against the workspace's own lists at post time, so the
// model never supplies an ID. OccurredOn is the model's ISO date until it
// validates, then the resolved date.
type DraftItem struct {
	Direction      ledger.Direction `json:"direction"`
	AmountMinor    int64            `json:"amount_minor"`
	OccurredOn     string           `json:"occurred_on"`
	Category       string           `json:"category"`
	Account        string           `json:"account"`
	Note           string           `json:"note"`
	ReceiptPhotoID string           `json:"receipt_photo_id,omitempty"`
	// AmountInText records whether AmountMinor appeared in the message that
	// supplied it. It is fixed when the amount is set, so an amount is never
	// re-checked against a later message.
	AmountInText bool `json:"amount_in_text"`
	// Missing lists this item's fields that are absent or invalid.
	Missing []string `json:"missing,omitempty"`
}

// Pending is the draft carried between messages.
type Pending struct {
	Items        []DraftItem `json:"items"`
	Missing      []string    `json:"missing"`
	NeedsConfirm bool        `json:"needs_confirm"`
	FromPhoto    bool        `json:"from_photo"`
	SourceWAMID  string      `json:"source_wamid"`
	// Merchant is the cleaned merchant name of a photo draft, shown in its
	// confirm question; empty for text drafts.
	Merchant string `json:"merchant,omitempty"`
	// AskedAt is when the confirm question for this draft was last produced
	// (engine clock). A photo draft is posted only by a "ya" received after
	// it, so the user has seen the scanned values.
	AskedAt time.Time `json:"asked_at"`
	// PostingWAMID is set, and saved, before the first item is created: it is
	// the wamid of the message whose handling is posting this draft. A retry
	// of that message resumes from this draft without calling the AI.
	PostingWAMID string `json:"posting_wamid,omitempty"`
}

// Session is the short-lived conversation state of one link.
type Session struct {
	LinkID    string
	History   []Turn
	Pending   *Pending
	LastTxIDs []string
	LastTxAt  *time.Time
	ExpiresAt time.Time
}

// SessionStore persists sessions. Load of a missing row returns an empty
// Session with LinkID set.
type SessionStore interface {
	Load(ctx context.Context, linkID string) (Session, error)
	Save(ctx context.Context, s Session) error
}

// SessionPurger removes expired sessions; the worker calls it periodically so
// conversation state is not kept past its expiry.
type SessionPurger interface {
	PurgeExpired(ctx context.Context) (int, error)
}
