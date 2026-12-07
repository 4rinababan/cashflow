package notifications

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"sync"
	"time"
	"unicode/utf8"

	"catetin-backend/internal/webpush"
)

// Pusher delivers one encrypted message to one browser subscription.
// *webpush.Sender implements it; tests use a fake.
type Pusher interface {
	Send(ctx context.Context, sub webpush.Subscription, payload []byte) error
}

// Dispatcher pushes a sent broadcast to every subscribed browser of its
// audience. It runs in the background so the admin's "send" returns at once.
type Dispatcher struct {
	store   Store
	pusher  Pusher
	workers int
	timeout time.Duration
	wg      sync.WaitGroup
}

func NewDispatcher(store Store, pusher Pusher) *Dispatcher {
	return &Dispatcher{store: store, pusher: pusher, workers: 8, timeout: 5 * time.Minute}
}

// pushPayload is what the web app's service worker receives. Paths, not
// URLs: the worker resolves them against its own origin.
type pushPayload struct {
	ID    string `json:"id"`
	Title string `json:"title"`
	Body  string `json:"body"`
	Image string `json:"image,omitempty"`
}

// maxPushBody keeps the encrypted message well under push-service limits;
// the full text is in the app.
const maxPushBody = 180

func truncate(s string, n int) string {
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	r := []rune(s)
	return string(r[:n-1]) + "…"
}

// Dispatch starts pushing broadcastID in the background.
func (d *Dispatcher) Dispatch(broadcastID string) {
	d.wg.Add(1)
	go func() {
		defer d.wg.Done()
		ctx, cancel := context.WithTimeout(context.Background(), d.timeout)
		defer cancel()
		sent, gone, failed, err := d.run(ctx, broadcastID)
		if err != nil {
			slog.Error("broadcast push failed", "broadcast_id", broadcastID, "error", err)
			return
		}
		slog.Info("broadcast pushed", "broadcast_id", broadcastID, "sent", sent, "expired", gone, "failed", failed)
	}()
}

// Wait blocks until every running dispatch has finished (shutdown, tests).
func (d *Dispatcher) Wait() { d.wg.Wait() }

func (d *Dispatcher) run(ctx context.Context, broadcastID string) (sent, gone, failed int, err error) {
	title, body, hasImage, err := d.store.PushContent(ctx, broadcastID)
	if err != nil {
		return 0, 0, 0, err
	}
	p := pushPayload{ID: broadcastID, Title: title, Body: truncate(body, maxPushBody)}
	if hasImage {
		p.Image = ImagePath(broadcastID)
	}
	payload, err := json.Marshal(p)
	if err != nil {
		return 0, 0, 0, err
	}
	subs, err := d.store.Subscriptions(ctx, broadcastID)
	if err != nil {
		return 0, 0, 0, err
	}

	var mu sync.Mutex
	jobs := make(chan webpush.Subscription)
	var wg sync.WaitGroup
	for i := 0; i < d.workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for sub := range jobs {
				err := d.pusher.Send(ctx, sub, payload)
				mu.Lock()
				switch {
				case err == nil:
					sent++
				case errors.Is(err, webpush.ErrGone) || errors.Is(err, webpush.ErrInvalidSubscription):
					gone++
				default:
					failed++
				}
				mu.Unlock()
				if errors.Is(err, webpush.ErrGone) || errors.Is(err, webpush.ErrInvalidSubscription) {
					if derr := d.store.DeleteEndpoint(ctx, sub.Endpoint); derr != nil {
						slog.Error("delete expired push subscription", "error", derr)
					}
				} else if err != nil {
					slog.Warn("push send failed", "broadcast_id", broadcastID, "error", err)
				}
			}
		}()
	}
	for _, sub := range subs {
		jobs <- sub
	}
	close(jobs)
	wg.Wait()
	return sent, gone, failed, nil
}
