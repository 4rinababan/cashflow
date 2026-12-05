package whatsapp

import (
	"context"
	"errors"
	"os"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

// Runs only when WHATSAPP_PG_DSN points at a migrated SCRATCH database. It
// creates its own user, workspace, account and links (user email
// it-wa-links@example.com) and deletes them afterwards; the user delete
// cascades to the links.
func TestPostgresLinkStore_Integration(t *testing.T) {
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
		pool.Exec(ctx, `DELETE FROM workspaces WHERE name = 'it-wa-links'`)
		pool.Exec(ctx, `DELETE FROM users WHERE email = 'it-wa-links@example.com'`)
	}
	cleanup()
	t.Cleanup(cleanup)

	var userID, wsID, accID string
	must(pool.QueryRow(ctx, `INSERT INTO users (email, password_hash, display_name) VALUES ('it-wa-links@example.com', 'x', 'Budi Santoso') RETURNING id`).Scan(&userID))
	must(pool.QueryRow(ctx, `INSERT INTO workspaces (name) VALUES ('it-wa-links') RETURNING id`).Scan(&wsID))
	must(pool.QueryRow(ctx, `INSERT INTO accounts (workspace_id, created_by_user_id, name, currency) VALUES ($1, $2, 'Kas', 'IDR') RETURNING id`, wsID, userID).Scan(&accID))

	s := NewPostgresLinkStore(pool)
	const phone = "+6281200000000"
	exp := time.Now().Add(time.Hour).UTC()
	mk := func() Link {
		return Link{PhoneE164: phone, UserID: userID, WorkspaceID: wsID, DefaultAccountID: accID, Status: StatusPending, VerifyCodeHash: "abc", VerifyExpiresAt: &exp}
	}

	first, err := s.Create(ctx, mk())
	must(err)
	if first.ID == "" || first.Status != StatusPending || first.VerifyCodeHash != "abc" {
		t.Fatalf("created = %+v", first)
	}
	if _, err := s.Create(ctx, mk()); !errors.Is(err, ErrPhoneTaken) {
		t.Fatalf("duplicate: %v", err)
	}
	got, err := s.FindOpenByPhone(ctx, phone)
	if err != nil || got.ID != first.ID {
		t.Fatalf("find: %+v %v", got, err)
	}
	after, err := s.RecordAttempt(ctx, first.ID)
	if err != nil || after.VerifyAttempts != 1 {
		t.Fatalf("attempt: %+v %v", after, err)
	}

	after.Status, after.VerifyCodeHash, after.VerifyExpiresAt = StatusActive, "", nil
	must(s.Update(ctx, after))
	got, err = s.Get(ctx, first.ID)
	if err != nil || got.Status != StatusActive || got.VerifyCodeHash != "" || got.VerifyExpiresAt != nil {
		t.Fatalf("after activate: %+v %v", got, err)
	}
	if _, err := s.RecordAttempt(ctx, first.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("attempt on active: %v", err)
	}

	got.Status = StatusDeactivated
	must(s.Update(ctx, got))
	if _, err := s.FindOpenByPhone(ctx, phone); !errors.Is(err, ErrNotFound) {
		t.Fatalf("deactivated still open: %v", err)
	}
	if err := s.Update(ctx, got); !errors.Is(err, ErrNotFound) {
		t.Fatalf("update on deactivated: %v", err)
	}

	second, err := s.Create(ctx, mk())
	if err != nil {
		t.Fatalf("re-register after deactivation: %v", err)
	}
	list, err := s.List(ctx)
	must(err)
	n := 0
	for _, l := range list {
		if l.UserID == userID {
			n++
		}
	}
	if n != 2 || second.ID == first.ID {
		t.Fatalf("list own rows = %d", n)
	}
}
