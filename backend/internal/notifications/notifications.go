// Package notifications serves admin broadcasts to signed-in users (the
// in-app popup and notification list), stores their browser Web Push
// subscriptions, and pushes a broadcast to those browsers when it is sent.
// Broadcasts are created and sent from the admin dashboard (internal/admin).
package notifications

import (
	"context"
	"errors"
	"time"

	"catetin-backend/internal/webpush"
)

// Notification is one broadcast as a user sees it.
type Notification struct {
	ID       string
	Title    string
	Body     string
	HasImage bool
	CTALabel string
	CTAURL   string
	SentAt   time.Time
	Read     bool
}

// ErrNotFound is a broadcast that does not exist or is not addressed to the
// user. Both look the same to the caller, so ids cannot be probed.
var ErrNotFound = errors.New("notification not found")

// Store is the persistence the user-facing handlers need.
type Store interface {
	// List returns the newest visible broadcasts (at most limit) and how
	// many visible broadcasts are unread.
	List(ctx context.Context, userID string, limit int) ([]Notification, int, error)
	// Popup returns the newest visible unread broadcast, or ErrNotFound.
	Popup(ctx context.Context, userID string) (Notification, error)
	// MarkRead records that the user saw a visible broadcast (idempotent).
	MarkRead(ctx context.Context, userID, id string) error
	// MarkAllRead marks every visible broadcast read.
	MarkAllRead(ctx context.Context, userID string) error
	// Image returns a sent broadcast's image, or ErrNotFound.
	Image(ctx context.Context, id string) ([]byte, string, error)

	SaveSubscription(ctx context.Context, userID string, sub webpush.Subscription) error
	DeleteSubscription(ctx context.Context, userID, endpoint string) error
	// Subscriptions returns the push subscriptions of everyone a sent
	// broadcast is addressed to.
	Subscriptions(ctx context.Context, broadcastID string) ([]webpush.Subscription, error)
	DeleteEndpoint(ctx context.Context, endpoint string) error
	// PushContent is the title and body of a sent broadcast, for the push.
	PushContent(ctx context.Context, broadcastID string) (title, body string, hasImage bool, err error)
}
