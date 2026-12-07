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
	must(pool.QueryRow(ctx, `INSERT INTO users (phone_e164, email, password_hash, display_name) VALUES ('+6281299920002', 'it-wa-links@example.com', 'x', 'Budi Santoso') RETURNING id`).Scan(&userID))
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

	must(s.Activate(ctx, first.ID, "abc"))
	got, err = s.Get(ctx, first.ID)
	if err != nil || got.Status != StatusActive || got.VerifyCodeHash != "" || got.VerifyExpiresAt != nil {
		t.Fatalf("after activate: %+v %v", got, err)
	}

	must(s.Deactivate(ctx, first.ID))
	if _, err := s.FindOpenByPhone(ctx, phone); !errors.Is(err, ErrNotFound) {
		t.Fatalf("deactivated still open: %v", err)
	}
	if err := s.Deactivate(ctx, first.ID); !errors.Is(err, ErrLinkStateChanged) {
		t.Fatalf("deactivate again: %v", err)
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

	// A link created active (signup) gets activated_at and no token material.
	must(s.Deactivate(ctx, second.ID))
	active, err := s.Create(ctx, Link{PhoneE164: phone, UserID: userID, WorkspaceID: wsID, DefaultAccountID: accID, Status: StatusActive})
	must(err)
	var activatedAt *time.Time
	must(pool.QueryRow(ctx, `SELECT activated_at FROM whatsapp_links WHERE id = $1`, active.ID).Scan(&activatedAt))
	if active.Status != StatusActive || active.VerifyCodeHash != "" || active.VerifyExpiresAt != nil || activatedAt == nil {
		t.Fatalf("created active = %+v, activated_at = %v", active, activatedAt)
	}
	var pendingActivatedAt *time.Time
	must(pool.QueryRow(ctx, `SELECT activated_at FROM whatsapp_links WHERE id = $1`, second.ID).Scan(&pendingActivatedAt))
	if pendingActivatedAt != nil {
		t.Fatalf("a link created pending has activated_at = %v", pendingActivatedAt)
	}
}

func TestPostgresLinkStore_CompareAndSetIntegration(t *testing.T) {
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
		pool.Exec(ctx, `DELETE FROM workspaces WHERE name = 'it-wa-cas'`)
		pool.Exec(ctx, `DELETE FROM users WHERE email = 'it-wa-cas@example.com'`)
	}
	cleanup()
	t.Cleanup(cleanup)
	var userID, wsID, accID string
	must(pool.QueryRow(ctx, `INSERT INTO users (phone_e164, email, password_hash, display_name) VALUES ('+6281299920003', 'it-wa-cas@example.com', 'x', 'Budi Santoso') RETURNING id`).Scan(&userID))
	must(pool.QueryRow(ctx, `INSERT INTO workspaces (name) VALUES ('it-wa-cas') RETURNING id`).Scan(&wsID))
	must(pool.QueryRow(ctx, `INSERT INTO accounts (workspace_id, created_by_user_id, name, currency) VALUES ($1, $2, 'Kas', 'IDR') RETURNING id`, wsID, userID).Scan(&accID))
	s := NewPostgresLinkStore(pool)
	exp := time.Now().Add(time.Hour).UTC()
	l, err := s.Create(ctx, Link{PhoneE164: "+6281200000001", UserID: userID, WorkspaceID: wsID, DefaultAccountID: accID, Status: StatusPending, VerifyCodeHash: "old", VerifyExpiresAt: &exp})
	must(err)

	// Resend invalidates the old hash: activating with it must fail.
	must(s.ReplaceCode(ctx, l.ID, "new", exp))
	if err := s.Activate(ctx, l.ID, "old"); !errors.Is(err, ErrLinkStateChanged) {
		t.Fatalf("stale activate: %v", err)
	}
	must(s.Activate(ctx, l.ID, "new"))
	got, err := s.Get(ctx, l.ID)
	if err != nil || got.Status != StatusActive || got.VerifyCodeHash != "" {
		t.Fatalf("after activate: %+v %v", got, err)
	}
	// Resend after activation must not turn the link back to pending.
	if err := s.ReplaceCode(ctx, l.ID, "again", exp); !errors.Is(err, ErrLinkStateChanged) {
		t.Fatalf("resend on active: %v", err)
	}
	if got, _ = s.Get(ctx, l.ID); got.Status != StatusActive || got.VerifyCodeHash != "" {
		t.Fatalf("link changed: %+v", got)
	}
	must(s.Deactivate(ctx, l.ID))
	if err := s.Deactivate(ctx, l.ID); !errors.Is(err, ErrLinkStateChanged) {
		t.Fatalf("second deactivate: %v", err)
	}
	if err := s.Activate(ctx, l.ID, "new"); !errors.Is(err, ErrLinkStateChanged) {
		t.Fatalf("activate deactivated: %v", err)
	}
}
