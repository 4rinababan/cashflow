package whatsapp

import (
	"context"
	"errors"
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
	// Attempts is the attempt number a claim holds; set by ClaimNext.
	Attempts int
}

// InboundStore is the durable inbound queue.
type InboundStore interface {
	// Enqueue inserts m; inserted is false when the wamid already exists.
	Enqueue(ctx context.Context, m InboundMessage) (inserted bool, err error)
	// ClaimNext takes the oldest pending message whose sender has nothing in
	// flight, marking it processing and counting an attempt.
	ClaimNext(ctx context.Context) (InboundMessage, bool, error)
	// MarkDone and MarkFailed take the message exactly as ClaimNext returned it
	// (ID and Attempts identify the claim). They only act while that claim is
	// still current and return ErrClaimLost otherwise, e.g. after RequeueStale
	// handed the row to another worker.
	MarkDone(ctx context.Context, claimed InboundMessage) error
	// MarkFailed requeues (retry && attempts < 3) or fails the row for good.
	MarkFailed(ctx context.Context, claimed InboundMessage, reason string, retry bool) error
	// RequeueStale returns processing rows claimed before olderThan to pending.
	RequeueStale(ctx context.Context, olderThan time.Time) (int, error)
	PurgeBefore(ctx context.Context, before time.Time) (int, error)
}

// ErrClaimLost means the row is no longer held by the caller's claim (it was
// requeued, re-claimed or already finished). The caller must discard its
// result and not send a reply.
var ErrClaimLost = errors.New("inbound claim lost")
