package whatsapp

import (
	"context"
	"sync"
	"time"

	"cashflow-backend/internal/ai"
)

// ai_usage values written by the worker.
const (
	usageChannel   = "whatsapp"
	usageKindText  = "text"
	usageKindPhoto = "photo"
	usageStatusOK  = "ok"
	usageFailed    = "failed"
	providerNone   = "none"
)

// UsageStore backs the per-user daily limits, the ai_usage audit rows and the
// once-per-24h reply to unregistered numbers.
type UsageStore interface {
	// Count returns the user's status 'ok' ai_usage rows for channel and kind
	// created at or after since (failed calls, e.g. during an AI outage, do
	// not use up the daily limit).
	Count(ctx context.Context, userID, channel, kind string, since time.Time) (int, error)
	Record(ctx context.Context, userID, channel, kind, provider, status string) error
	// ShouldReplyUnregistered atomically claims the reply slot of phone: true
	// at most once per 24 h per number.
	ShouldReplyUnregistered(ctx context.Context, phone string, now time.Time) (bool, error)
}

// providerProbe collects, for one message, which AI provider answered. It is
// carried in the context so concurrent messages never share one.
type providerProbe struct {
	mu        sync.Mutex
	provider  string
	attempted bool
}

type probeKey struct{}

func withProviderProbe(ctx context.Context) (context.Context, *providerProbe) {
	p := &providerProbe{}
	return context.WithValue(ctx, probeKey{}, p), p
}

func (p *providerProbe) observe(provider string, err error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.attempted = true
	if err == nil {
		if provider == "" {
			provider = "unknown"
		}
		p.provider = provider
	}
}

// result returns the provider of the last successful AI call ("none" when no
// call succeeded) and whether calls were made but none succeeded.
func (p *providerProbe) result() (provider string, aiFailed bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.provider == "" {
		return providerNone, p.attempted
	}
	return p.provider, false
}

// called reports whether any AI call was made for the message.
func (p *providerProbe) called() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.attempted
}

// ProviderRecorder wraps an ai.Chat and reports each call's outcome to the
// probe in the request context (if any), so the worker can record which
// provider served a message. Without a probe it is a plain pass-through.
type ProviderRecorder struct{ next ai.Chat }

func RecordProvider(next ai.Chat) *ProviderRecorder { return &ProviderRecorder{next: next} }

func (r *ProviderRecorder) Complete(ctx context.Context, req ai.Request) (ai.Response, error) {
	resp, err := r.next.Complete(ctx, req)
	if p, ok := ctx.Value(probeKey{}).(*providerProbe); ok {
		p.observe(resp.Provider, err)
	}
	return resp, err
}
