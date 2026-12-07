package notifications

import (
	"context"
	"errors"
	"os"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"

	"catetin-backend/internal/webpush"
)

// Runs only when NOTIFICATIONS_PG_DSN points at a migrated SCRATCH database.
// It creates three users (it-notif-*@example.com) and their broadcasts, and
// removes them again.
func TestPostgresStoreVisibility_Integration(t *testing.T) {
	dsn := os.Getenv("NOTIFICATIONS_PG_DSN")
	if dsn == "" {
		t.Skip("NOTIFICATIONS_PG_DSN not set")
	}
	ctx := context.Background()
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	cleanup := func() {
		pool.Exec(ctx, `DELETE FROM broadcasts WHERE title LIKE 'IT notif %'`)
		pool.Exec(ctx, `DELETE FROM users WHERE email LIKE 'it-notif-%@example.com'`)
	}
	cleanup()
	t.Cleanup(cleanup)

	user := func(email, phone, age string) string {
		var id string
		must(pool.QueryRow(ctx, `INSERT INTO users (email, password_hash, display_name, phone_e164, created_at)
			VALUES ($1, 'x', 'IT', $2, now() - $3::interval) RETURNING id`, email, phone, age).Scan(&id))
		return id
	}
	oldUser := user("it-notif-old@example.com", "+6281200000091", "10 days")
	target := user("it-notif-target@example.com", "+6281200000092", "10 days")
	newUser := user("it-notif-new@example.com", "+6281200000093", "0 days")

	broadcast := func(title, audience, status, extra string) string {
		var id string
		q := `INSERT INTO broadcasts (title, body, audience, status, sent_at` + extra + `) VALUES ($1, 'isi', $2, $3,
			CASE WHEN $3 = 'sent' THEN now() - interval '1 day' END`
		if extra != "" {
			q += `, now() - interval '1 hour'`
		}
		must(pool.QueryRow(ctx, q+`) RETURNING id`, title, audience, status).Scan(&id))
		return id
	}
	all := broadcast("IT notif all", "all", "sent", "")
	draft := broadcast("IT notif draft", "all", "draft", "")
	expired := broadcast("IT notif expired", "all", "sent", ", expires_at")
	selected := broadcast("IT notif selected", "selected", "sent", "")
	_, err = pool.Exec(ctx, `INSERT INTO broadcast_recipients (broadcast_id, user_id) VALUES ($1, $2)`, selected, target)
	must(err)
	_, err = pool.Exec(ctx, `UPDATE broadcasts SET image = '\x89504e47', image_type = 'image/png' WHERE id = $1`, all)
	must(err)

	s := NewPostgresStore(pool)
	titles := func(userID string) map[string]bool {
		list, _, err := s.List(ctx, userID, 50)
		must(err)
		out := map[string]bool{}
		for _, n := range list {
			out[n.Title] = true
		}
		return out
	}
	if got := titles(oldUser); !got["IT notif all"] || got["IT notif draft"] || got["IT notif expired"] || got["IT notif selected"] {
		t.Errorf("old user sees %v", got)
	}
	if got := titles(target); !got["IT notif all"] || !got["IT notif selected"] {
		t.Errorf("target sees %v", got)
	}
	if got := titles(newUser); got["IT notif all"] {
		t.Errorf("a user who joined after the send should not get it: %v", got)
	}

	if err := s.MarkRead(ctx, oldUser, selected); !errors.Is(err, ErrNotFound) {
		t.Errorf("marking someone else's broadcast = %v, want ErrNotFound", err)
	}
	if err := s.MarkRead(ctx, oldUser, draft); !errors.Is(err, ErrNotFound) {
		t.Errorf("marking a draft = %v, want ErrNotFound", err)
	}
	if err := s.MarkRead(ctx, oldUser, expired); !errors.Is(err, ErrNotFound) {
		t.Errorf("marking an expired broadcast = %v, want ErrNotFound", err)
	}
	must(s.MarkRead(ctx, oldUser, all))
	must(s.MarkRead(ctx, oldUser, all)) // idempotent
	if _, err := s.Popup(ctx, oldUser); !errors.Is(err, ErrNotFound) {
		t.Errorf("popup after reading the only one = %v", err)
	}
	if n, err := s.Popup(ctx, target); err != nil || n.Read {
		t.Errorf("target popup = %+v, %v", n, err)
	}
	must(s.MarkAllRead(ctx, target))
	if _, unread, _ := s.List(ctx, target, 50); unread != 0 {
		t.Errorf("unread after read-all = %d", unread)
	}

	if _, _, err := s.Image(ctx, all); err != nil {
		t.Errorf("image of sent broadcast: %v", err)
	}
	if _, _, err := s.Image(ctx, draft); !errors.Is(err, ErrNotFound) {
		t.Errorf("image of draft = %v, want ErrNotFound", err)
	}

	// Subscriptions: the selected broadcast reaches only the target.
	for _, u := range []struct{ id, ep string }{{oldUser, "https://fcm.googleapis.com/it-old"}, {target, "https://fcm.googleapis.com/it-target"}} {
		must(s.SaveSubscription(ctx, u.id, webpush.Subscription{Endpoint: u.ep, P256dh: "k", Auth: "a"}))
	}
	subs, err := s.Subscriptions(ctx, selected)
	must(err)
	if len(subs) != 1 || subs[0].Endpoint != "https://fcm.googleapis.com/it-target" {
		t.Errorf("selected subs = %+v", subs)
	}
	subs, err = s.Subscriptions(ctx, all)
	must(err)
	if len(subs) != 2 {
		t.Errorf("all subs = %d, want 2", len(subs))
	}
	// Another account on the same browser takes the endpoint over.
	must(s.SaveSubscription(ctx, target, webpush.Subscription{Endpoint: "https://fcm.googleapis.com/it-old", P256dh: "k2", Auth: "a2"}))
	must(s.DeleteSubscription(ctx, oldUser, "https://fcm.googleapis.com/it-old"))
	subs, _ = s.Subscriptions(ctx, selected)
	if len(subs) != 2 {
		t.Errorf("after takeover the old owner must not be able to delete it; subs = %+v", subs)
	}
	must(s.DeleteEndpoint(ctx, "https://fcm.googleapis.com/it-old"))
	must(s.DeleteEndpoint(ctx, "https://fcm.googleapis.com/it-target"))
}
