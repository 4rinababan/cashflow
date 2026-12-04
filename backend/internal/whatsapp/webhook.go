package whatsapp

import (
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"strconv"
	"time"
)

const (
	maxWebhookBody = 1 << 20
	eventReceived  = "message.received"
)

// webhookPayload is the Meta Cloud API envelope KirimDev forwards. Unknown
// fields are ignored. Shape comes from the documented format; re-check it
// against real captures.
type webhookPayload struct {
	Entry []struct {
		Changes []struct {
			Value struct {
				Messages []webhookMessage `json:"messages"`
			} `json:"value"`
		} `json:"changes"`
	} `json:"entry"`
	Kirim struct {
		MediaURL string `json:"media_url"`
	} `json:"kirim"`
}

type webhookMessage struct {
	From      string `json:"from"`
	ID        string `json:"id"`
	Timestamp string `json:"timestamp"`
	Type      string `json:"type"`
	Text      struct {
		Body string `json:"body"`
	} `json:"text"`
	Image struct {
		ID      string `json:"id"`
		Caption string `json:"caption"`
	} `json:"image"`
}

// WebhookHandler verifies and queues KirimDev deliveries. Order: size cap,
// signature, event filter, parse, enqueue. It does no AI work.
func WebhookHandler(store InboundStore, secrets []string, now func() time.Time) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxWebhookBody))
		if err != nil {
			var mbe *http.MaxBytesError
			if errors.As(err, &mbe) {
				http.Error(w, "payload too large", http.StatusRequestEntityTooLarge)
				return
			}
			http.Error(w, "bad request", http.StatusBadRequest)
			return
		}
		if VerifySignature(r.Header.Get("X-Kirim-Signature"), body, secrets, now()) != nil {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		if r.Header.Get("X-Kirim-Event") != eventReceived {
			w.WriteHeader(http.StatusOK)
			return
		}
		var p webhookPayload
		if err := json.Unmarshal(body, &p); err != nil {
			http.Error(w, "bad request", http.StatusBadRequest)
			return
		}
		for _, e := range p.Entry {
			for _, c := range e.Changes {
				for _, m := range c.Value.Messages {
					if m.ID == "" || m.From == "" {
						continue
					}
					msg := toInbound(m, p.Kirim.MediaURL, now())
					if _, err := store.Enqueue(r.Context(), msg); err != nil {
						slog.Error("whatsapp enqueue failed", "wamid", msg.WAMID, "phone", maskPhone(msg.FromPhone), "error", err)
						http.Error(w, "internal error", http.StatusInternalServerError)
						return
					}
				}
			}
		}
		w.WriteHeader(http.StatusOK)
	}
}

func toInbound(m webhookMessage, mediaURL string, now time.Time) InboundMessage {
	msg := InboundMessage{WAMID: m.ID, FromPhone: m.From, Kind: KindOther, ReceivedAt: now}
	if ts, err := strconv.ParseInt(m.Timestamp, 10, 64); err == nil && ts > 0 {
		msg.ReceivedAt = time.Unix(ts, 0).UTC()
	}
	switch m.Type {
	case "text":
		msg.Kind, msg.Body = KindText, m.Text.Body
	case "image":
		msg.Kind, msg.MediaRef, msg.Caption, msg.MediaURL = KindImage, m.Image.ID, m.Image.Caption, mediaURL
	}
	return msg
}

// maskPhone keeps only the last four digits for logs.
func maskPhone(p string) string {
	if len(p) <= 4 {
		return "****"
	}
	return "****" + p[len(p)-4:]
}
