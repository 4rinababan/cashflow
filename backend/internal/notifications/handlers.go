package notifications

import (
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"regexp"
	"strconv"
	"time"

	"catetin-backend/internal/auth"
	"catetin-backend/internal/webpush"
)

const listLimit = 50

var uuidPattern = regexp.MustCompile(`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`)

type notificationResponse struct {
	ID       string  `json:"id"`
	Title    string  `json:"title"`
	Body     string  `json:"body"`
	ImageURL *string `json:"imageUrl"`
	CTALabel *string `json:"ctaLabel"`
	CTAURL   *string `json:"ctaUrl"`
	SentAt   string  `json:"sentAt"`
	Read     bool    `json:"read"`
}

// ImagePath is where a sent broadcast's image is served (public: the OS
// shows it in push notifications without the user's token).
func ImagePath(id string) string { return "/broadcast-images/" + id }

func toResponse(n Notification) notificationResponse {
	r := notificationResponse{ID: n.ID, Title: n.Title, Body: n.Body, SentAt: n.SentAt.UTC().Format(time.RFC3339), Read: n.Read}
	if n.HasImage {
		p := ImagePath(n.ID)
		r.ImageURL = &p
	}
	if n.CTAURL != "" {
		label, url := n.CTALabel, n.CTAURL
		r.CTALabel, r.CTAURL = &label, &url
	}
	return r
}

func writeJSON(w http.ResponseWriter, status int, body any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(body)
}

func serverError(w http.ResponseWriter, what string, err error) {
	slog.Error("notifications: "+what, "error", err)
	writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "internal error"})
}

func userID(w http.ResponseWriter, r *http.Request) (string, bool) {
	id, ok := auth.UserIDFromContext(r.Context())
	if !ok {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "unauthorized"})
	}
	return id, ok
}

// ListHandler serves GET /notifications: the newest 50 and the unread count.
func ListHandler(store Store) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		uid, ok := userID(w, r)
		if !ok {
			return
		}
		list, unread, err := store.List(r.Context(), uid, listLimit)
		if err != nil {
			serverError(w, "list", err)
			return
		}
		items := make([]notificationResponse, 0, len(list))
		for _, n := range list {
			items = append(items, toResponse(n))
		}
		writeJSON(w, http.StatusOK, map[string]any{"notifications": items, "unread": unread})
	}
}

// PopupHandler serves GET /notifications/popup: the newest unread broadcast,
// or 204 when there is none.
func PopupHandler(store Store) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		uid, ok := userID(w, r)
		if !ok {
			return
		}
		n, err := store.Popup(r.Context(), uid)
		if errors.Is(err, ErrNotFound) {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		if err != nil {
			serverError(w, "popup", err)
			return
		}
		writeJSON(w, http.StatusOK, toResponse(n))
	}
}

// ReadHandler serves POST /notifications/{id}/read.
func ReadHandler(store Store) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		uid, ok := userID(w, r)
		if !ok {
			return
		}
		id := r.PathValue("id")
		if !uuidPattern.MatchString(id) {
			writeJSON(w, http.StatusNotFound, map[string]string{"error": "not found"})
			return
		}
		err := store.MarkRead(r.Context(), uid, id)
		if errors.Is(err, ErrNotFound) {
			writeJSON(w, http.StatusNotFound, map[string]string{"error": "not found"})
			return
		}
		if err != nil {
			serverError(w, "mark read", err)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	}
}

// ReadAllHandler serves POST /notifications/read-all.
func ReadAllHandler(store Store) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		uid, ok := userID(w, r)
		if !ok {
			return
		}
		if err := store.MarkAllRead(r.Context(), uid); err != nil {
			serverError(w, "mark all read", err)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	}
}

// ImageHandler serves GET /broadcast-images/{id}. Public on purpose: push
// notifications and <img> tags fetch it without the user's token. Only sent
// broadcasts are served, and ids are random UUIDs.
func ImageHandler(store Store) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		id := r.PathValue("id")
		if !uuidPattern.MatchString(id) {
			http.NotFound(w, r)
			return
		}
		data, ctype, err := store.Image(r.Context(), id)
		if errors.Is(err, ErrNotFound) {
			http.NotFound(w, r)
			return
		}
		if err != nil {
			slog.Error("notifications: image", "error", err)
			http.Error(w, "internal error", http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", ctype)
		w.Header().Set("Content-Length", strconv.Itoa(len(data)))
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Content-Security-Policy", "default-src 'none'")
		w.Header().Set("Cache-Control", "public, max-age=86400")
		_, _ = w.Write(data)
	}
}

// PushKeyHandler serves GET /push/web/key: the VAPID public key, or 503
// when Web Push is not configured.
func PushKeyHandler(publicKey string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if publicKey == "" {
			writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "push notifications are not configured"})
			return
		}
		writeJSON(w, http.StatusOK, map[string]string{"publicKey": publicKey})
	}
}

type subscriptionRequest struct {
	Endpoint string `json:"endpoint"`
	Keys     struct {
		P256dh string `json:"p256dh"`
		Auth   string `json:"auth"`
	} `json:"keys"`
}

const maxSubscriptionBody = 4096

// SubscribeHandler serves POST /push/web/subscriptions with the browser's
// PushSubscription JSON. The endpoint must be a known push service.
func SubscribeHandler(store Store) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		uid, ok := userID(w, r)
		if !ok {
			return
		}
		var req subscriptionRequest
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxSubscriptionBody)).Decode(&req); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid request body"})
			return
		}
		if !webpush.ValidEndpoint(req.Endpoint) || !webpush.ValidKeys(req.Keys.P256dh, req.Keys.Auth) {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid push subscription"})
			return
		}
		sub := webpush.Subscription{Endpoint: req.Endpoint, P256dh: req.Keys.P256dh, Auth: req.Keys.Auth}
		if err := store.SaveSubscription(r.Context(), uid, sub); err != nil {
			serverError(w, "save subscription", err)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	}
}

// UnsubscribeHandler serves DELETE /push/web/subscriptions {"endpoint": ...};
// it only ever removes the caller's own subscription.
func UnsubscribeHandler(store Store) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		uid, ok := userID(w, r)
		if !ok {
			return
		}
		var req struct {
			Endpoint string `json:"endpoint"`
		}
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxSubscriptionBody)).Decode(&req); err != nil || req.Endpoint == "" || len(req.Endpoint) > 1024 {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid request body"})
			return
		}
		if err := store.DeleteSubscription(r.Context(), uid, req.Endpoint); err != nil {
			serverError(w, "delete subscription", err)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	}
}
