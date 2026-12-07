package whatsapp

import (
	"context"
	"os"
	"testing"
	"time"

	"catetin-backend/internal/ledger"

	"github.com/jackc/pgx/v5/pgxpool"
)

// Runs only when WHATSAPP_PG_DSN points at a migrated SCRATCH database. It
// creates its own user, workspace, account and link (user email
// it-wa-sessions@example.com) and deletes them afterwards; the deletes
// cascade to the link and its session row.
func TestPostgresSessionStore_Integration(t *testing.T) {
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
	cleanup := func() {
		pool.Exec(ctx, `DELETE FROM workspaces WHERE name = 'it-wa-sessions'`)
		pool.Exec(ctx, `DELETE FROM users WHERE email = 'it-wa-sessions@example.com'`)
	}
	cleanup()
	t.Cleanup(cleanup)

	var userID, wsID, accID, linkID string
	must(pool.QueryRow(ctx, `INSERT INTO users (phone_e164, email, password_hash, display_name) VALUES ('+6281299920004', 'it-wa-sessions@example.com', 'x', 'Budi') RETURNING id`).Scan(&userID))
	must(pool.QueryRow(ctx, `INSERT INTO workspaces (name) VALUES ('it-wa-sessions') RETURNING id`).Scan(&wsID))
	must(pool.QueryRow(ctx, `INSERT INTO accounts (workspace_id, created_by_user_id, name, currency) VALUES ($1, $2, 'Kas', 'IDR') RETURNING id`, wsID, userID).Scan(&accID))
	must(pool.QueryRow(ctx, `INSERT INTO whatsapp_links (phone_e164, user_id, workspace_id, default_account_id, status) VALUES ('+6281200000099', $1, $2, $3, 'active') RETURNING id`, userID, wsID, accID).Scan(&linkID))

	s := NewPostgresSessionStore(pool)
	empty, err := s.Load(ctx, linkID)
	must(err)
	if empty.LinkID != linkID || empty.Pending != nil || len(empty.History) != 0 || !empty.ExpiresAt.IsZero() {
		t.Fatalf("missing row = %+v", empty)
	}

	exp := time.Now().Add(30 * time.Minute).UTC().Truncate(time.Microsecond)
	at := time.Now().UTC().Truncate(time.Microsecond)
	in := Session{
		LinkID:  linkID,
		History: []Turn{{Role: "user", Text: "beli es 2000"}, {Role: "assistant", Text: "ok"}},
		Pending: &Pending{
			Items:        []DraftItem{{Direction: ledger.DirectionExpense, AmountMinor: 200000, OccurredOn: "2026-11-30", Category: "Food", Account: "Kas", Note: "es", AmountInText: true}},
			Missing:      []string{},
			SourceWAMID:  "wamid.it",
			NeedsConfirm: true,
			FromPhoto:    true,
			Merchant:     "Kopi Kenangan",
			AskedAt:      at,
		},
		LastTxIDs: []string{"a", "b"},
		LastTxAt:  &at,
		ExpiresAt: exp,
	}
	must(s.Save(ctx, in))
	got, err := s.Load(ctx, linkID)
	must(err)
	if len(got.History) != 2 || got.History[0].Text != "beli es 2000" || got.Pending == nil ||
		got.Pending.Items[0].AmountMinor != 200000 || !got.Pending.Items[0].AmountInText || !got.Pending.NeedsConfirm ||
		got.Pending.SourceWAMID != "wamid.it" || !got.Pending.FromPhoto || got.Pending.Merchant != "Kopi Kenangan" || !got.Pending.AskedAt.Equal(at) || len(got.LastTxIDs) != 2 || got.LastTxAt == nil ||
		!got.LastTxAt.Equal(at) || !got.ExpiresAt.Equal(exp) {
		t.Fatalf("round trip = %+v", got)
	}

	// Second save on the same link updates the row (upsert) and can clear
	// pending and the last transaction.
	in.Pending, in.LastTxIDs, in.LastTxAt = nil, nil, nil
	must(s.Save(ctx, in))
	got, err = s.Load(ctx, linkID)
	must(err)
	if got.Pending != nil || len(got.LastTxIDs) != 0 || got.LastTxAt != nil {
		t.Fatalf("after clear = %+v", got)
	}
	var n int
	must(pool.QueryRow(ctx, `SELECT count(*) FROM whatsapp_sessions WHERE link_id = $1`, linkID).Scan(&n))
	if n != 1 {
		t.Fatalf("rows = %d", n)
	}

	// PurgeExpired deletes an expired session and keeps the live one above.
	var oldLinkID string
	must(pool.QueryRow(ctx, `INSERT INTO whatsapp_links (phone_e164, user_id, workspace_id, default_account_id, status) VALUES ('+6281200000098', $1, $2, $3, 'deactivated') RETURNING id`, userID, wsID, accID).Scan(&oldLinkID))
	must(s.Save(ctx, Session{LinkID: oldLinkID, ExpiresAt: time.Now().Add(-time.Minute)}))
	purged, err := s.PurgeExpired(ctx)
	must(err)
	if purged < 1 {
		t.Fatalf("purged = %d, want >= 1", purged)
	}
	must(pool.QueryRow(ctx, `SELECT count(*) FROM whatsapp_sessions WHERE link_id = $1`, oldLinkID).Scan(&n))
	if n != 0 {
		t.Fatalf("expired session kept")
	}
	must(pool.QueryRow(ctx, `SELECT count(*) FROM whatsapp_sessions WHERE link_id = $1`, linkID).Scan(&n))
	if n != 1 {
		t.Fatalf("live session purged")
	}
}
