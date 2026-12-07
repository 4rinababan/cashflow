package whatsapp

import (
	"context"
	"os"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

// Runs only when WHATSAPP_PG_DSN points at a migrated SCRATCH database. It
// creates its own user (it-wa-usage@example.com; its ai_usage rows cascade
// on delete) and its own unregistered-reply phone, and removes both.
func TestPostgresUsageStore_Integration(t *testing.T) {
	dsn := os.Getenv("WHATSAPP_PG_DSN")
	if dsn == "" {
		t.Skip("WHATSAPP_PG_DSN not set")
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
	const phone = "+6281200000098"
	cleanup := func() {
		pool.Exec(ctx, `DELETE FROM users WHERE email = 'it-wa-usage@example.com'`)
		pool.Exec(ctx, `DELETE FROM whatsapp_unregistered_replies WHERE phone_e164 = $1`, phone)
	}
	cleanup()
	t.Cleanup(cleanup)

	var userID string
	must(pool.QueryRow(ctx, `INSERT INTO users (phone_e164, email, password_hash, display_name) VALUES ('+6281299920001', 'it-wa-usage@example.com', 'x', 'Budi') RETURNING id`).Scan(&userID))

	s := NewPostgresUsageStore(pool)
	since := time.Now().Add(-time.Minute)
	must(s.Record(ctx, userID, "whatsapp", "text", "workers-ai-text", "ok"))
	must(s.Record(ctx, userID, "whatsapp", "text", "none", "failed"))
	must(s.Record(ctx, userID, "whatsapp", "photo", "gemini", "ok"))
	must(s.Record(ctx, userID, "app", "text", "gemini", "ok"))
	// Failed rows and a row from before since do not count.
	_, err = pool.Exec(ctx, `INSERT INTO ai_usage (user_id, channel, kind, provider, status, created_at) VALUES ($1, 'whatsapp', 'text', 'gemini', 'ok', now() - interval '2 days')`, userID)
	must(err)

	for _, c := range []struct {
		channel, kind string
		want          int
	}{{"whatsapp", "text", 1}, {"whatsapp", "photo", 1}, {"app", "text", 1}, {"app", "photo", 0}} {
		n, err := s.Count(ctx, userID, c.channel, c.kind, since)
		must(err)
		if n != c.want {
			t.Fatalf("Count(%s, %s) = %d, want %d", c.channel, c.kind, n, c.want)
		}
	}
	if err := s.Record(ctx, userID, "whatsapp", "voice", "none", "ok"); err == nil {
		t.Fatal("Record accepted an unknown kind")
	}

	t0 := time.Now().UTC().Truncate(time.Microsecond)
	for _, c := range []struct {
		at   time.Time
		want bool
	}{
		{t0, true},
		{t0.Add(time.Hour), false},
		{t0.Add(24 * time.Hour), false},
		{t0.Add(25 * time.Hour), true},
		{t0.Add(26 * time.Hour), false},
	} {
		got, err := s.ShouldReplyUnregistered(ctx, phone, c.at)
		must(err)
		if got != c.want {
			t.Fatalf("ShouldReplyUnregistered at +%v = %v, want %v", c.at.Sub(t0), got, c.want)
		}
	}
}
