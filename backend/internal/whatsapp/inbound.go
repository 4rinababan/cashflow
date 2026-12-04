package whatsapp

import (
	"context"
	"time"
)

// Kind is the type of an inbound WhatsApp message as the engine sees it.
type Kind string

const (
	KindText  Kind = "text"
	KindImage Kind = "image"
	KindOther Kind = "other"
)

// InboundMessage is one queued WhatsApp message. Body, MediaRef, MediaURL and
// Caption are personal data and are cleared once the row is done or failed.
type InboundMessage struct {
	ID, WAMID, FromPhone string
	Kind                 Kind
	Body                 string
	MediaRef             string
	MediaURL             string
	Caption              string
	ReceivedAt           time.Time
}

// InboundStore is the durable inbound queue.
type InboundStore interface {
	// Enqueue inserts m; inserted is false when the wamid already exists.
	Enqueue(ctx context.Context, m InboundMessage) (inserted bool, err error)
	// ClaimNext takes the oldest pending message whose sender has nothing in
	// flight, marking it processing and counting an attempt.
	ClaimNext(ctx context.Context) (InboundMessage, bool, error)
	MarkDone(ctx context.Context, id string) error
	// MarkFailed requeues (retry && attempts < 3) or fails the row for good.
	MarkFailed(ctx context.Context, id, reason string, retry bool) error
	// RequeueStale returns processing rows claimed before olderThan to pending.
	RequeueStale(ctx context.Context, olderThan time.Time) (int, error)
	PurgeBefore(ctx context.Context, before time.Time) (int, error)
}
