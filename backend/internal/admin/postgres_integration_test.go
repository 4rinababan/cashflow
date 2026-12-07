package admin

import (
	"context"
	"errors"
	"os"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"
)

// Runs only when ADMIN_PG_DSN points at a migrated SCRATCH database. It
// creates one user (it-admin@example.com) with a workspace, a passkey and
// ai_usage rows, and removes them again (the rows cascade on delete).
func TestAdminQueries_Integration(t *testing.T) {
	dsn := os.Getenv("ADMIN_PG_DSN")
	if dsn == "" {
		t.Skip("ADMIN_PG_DSN not set")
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
	const phone = "+6281200000097"
	var wsID string
	cleanup := func() {
		pool.Exec(ctx, `DELETE FROM users WHERE email = 'it-admin@example.com'`)
		if wsID != "" {
			pool.Exec(ctx, `DELETE FROM workspaces WHERE id = $1`, wsID)
		}
	}
	cleanup()
	t.Cleanup(cleanup)

	var userID string
	must(pool.QueryRow(ctx, `INSERT INTO users (email, password_hash, display_name, phone_e164)
		VALUES ('it-admin@example.com', 'x', 'Budi Santoso 50%', $1) RETURNING id`, phone).Scan(&userID))
	must(pool.QueryRow(ctx, `INSERT INTO workspaces (name) VALUES ('IT Admin WS') RETURNING id`).Scan(&wsID))
	_, err = pool.Exec(ctx, `INSERT INTO workspace_members (workspace_id, user_id, role) VALUES ($1, $2, 'owner')`, wsID, userID)
	must(err)
	_, err = pool.Exec(ctx, `INSERT INTO passkey_credentials (user_id, credential_id, data, name) VALUES ($1, '\x0102', '{}', 'Pixel')`, userID)
	must(err)
	_, err = pool.Exec(ctx, `INSERT INTO ai_usage (user_id, channel, kind, provider, status) VALUES
		($1, 'app', 'photo', 'it-provider', 'ok'),
		($1, 'app', 'photo', 'none', 'failed'),
		($1, 'whatsapp', 'text', 'it-provider', 'ok')`, userID)
	must(err)

	svc := NewService(pool, nil, "")

	// Local phone form, and a term with a LIKE wildcard matched literally.
	for _, term := range []string{"0812 0000 0097", "santoso 50%"} {
		page, err := svc.ListUsers(ctx, UserQuery{Term: term, Page: 1})
		must(err)
		if len(page.Users) != 1 || page.Users[0].ID != userID {
			t.Fatalf("ListUsers(%q) = %+v, want just the test user", term, page.Users)
		}
		u := page.Users[0]
		if u.Workspaces != 1 || u.AICalls30d != 3 || u.Passkeys != 1 || u.WhatsApp || u.LastActive == nil {
			t.Errorf("row = %+v", u)
		}
	}
	page, err := svc.ListUsers(ctx, UserQuery{Term: "santoso 5_%", Page: 1})
	must(err)
	if len(page.Users) != 0 {
		t.Errorf("'_' must be matched literally, got %d users", len(page.Users))
	}

	d, err := svc.GetUser(ctx, userID)
	must(err)
	if d.Phone != phone || d.AIApp30d != 2 || d.AIWhatsApp30d != 1 || d.AIFailed30d != 1 ||
		len(d.WorkspaceList) != 1 || d.WorkspaceList[0].Role != "owner" || len(d.PasskeyList) != 1 {
		t.Errorf("detail = %+v", d)
	}
	if _, err := svc.GetUser(ctx, "00000000-0000-0000-0000-000000000000"); err != ErrUserNotFound {
		t.Errorf("unknown id err = %v, want ErrUserNotFound", err)
	}

	o, err := svc.AIOverview(ctx)
	must(err)
	if len(o.Days) != aiWindowDays {
		t.Errorf("days = %d, want %d", len(o.Days), aiWindowDays)
	}
	if today := o.Today(); today.App < 2 || today.WhatsApp < 1 || today.Failed < 1 {
		t.Errorf("today = %+v", today)
	}
	found := false
	for _, p := range o.Providers {
		if p.Provider == "it-provider" && p.Calls >= 2 {
			found = true
		}
	}
	if !found {
		t.Errorf("providers = %+v, want it-provider", o.Providers)
	}
	found = false
	for _, u := range o.TopUsers {
		if u.UserID == userID && u.Calls == 3 && u.Failed == 1 {
			found = true
		}
	}
	if !found {
		t.Errorf("top users = %+v, want the test user with 3 calls", o.TopUsers)
	}
}

// Runs only when ADMIN_PG_DSN is set. Creates, sends and deletes broadcasts.
func TestBroadcasts_Integration(t *testing.T) {
	dsn := os.Getenv("ADMIN_PG_DSN")
	if dsn == "" {
		t.Skip("ADMIN_PG_DSN not set")
	}
	ctx := context.Background()
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	cleanup := func() {
		pool.Exec(ctx, `DELETE FROM broadcasts WHERE title LIKE 'IT bc %'`)
		pool.Exec(ctx, `DELETE FROM users WHERE email = 'it-bc@example.com'`)
	}
	cleanup()
	t.Cleanup(cleanup)
	if _, err := pool.Exec(ctx, `INSERT INTO users (email, password_hash, display_name, phone_e164)
		VALUES ('it-bc@example.com', 'x', 'IT', '+6281200000095')`); err != nil {
		t.Fatal(err)
	}
	svc := NewService(pool, nil, "")

	_, err = svc.CreateBroadcast(ctx, BroadcastInput{Title: "IT bc missing", Body: "b", Audience: "selected", Phones: []string{"+6281200000095", "+6281299999999"}})
	var missing *MissingPhonesError
	if !errors.As(err, &missing) || len(missing.Phones) != 1 || missing.Phones[0] != "+6281299999999" {
		t.Fatalf("unknown phone err = %v", err)
	}
	var n int
	_ = pool.QueryRow(ctx, `SELECT count(*) FROM broadcasts WHERE title = 'IT bc missing'`).Scan(&n)
	if n != 0 {
		t.Error("a failed create must store nothing")
	}

	id, err := svc.CreateBroadcast(ctx, BroadcastInput{Title: "IT bc ok", Body: "b", Audience: "selected",
		Phones: []string{"+6281200000095"}, CTALabel: "Lihat", CTAURL: "/app", Image: []byte{1, 2}, ImageType: "image/png"})
	if err != nil {
		t.Fatal(err)
	}
	v, err := svc.GetBroadcast(ctx, id)
	if err != nil || v.Status != "draft" || v.Recipients != 1 || !v.HasImage || len(v.Phones) != 1 || v.CTAURL != "/app" {
		t.Fatalf("view = %+v, %v", v, err)
	}
	if err := svc.SendBroadcast(ctx, id); err != nil {
		t.Fatal(err)
	}
	if err := svc.SendBroadcast(ctx, id); !errors.Is(err, ErrAlreadySent) {
		t.Errorf("second send = %v, want ErrAlreadySent", err)
	}
	if err := svc.SendBroadcast(ctx, "00000000-0000-0000-0000-000000000000"); !errors.Is(err, ErrBroadcastNotFound) {
		t.Errorf("unknown send = %v", err)
	}
	list, err := svc.ListBroadcasts(ctx)
	if err != nil || len(list) == 0 {
		t.Fatalf("list = %v, %v", list, err)
	}
	if err := svc.DeleteBroadcast(ctx, id); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.GetBroadcast(ctx, id); !errors.Is(err, ErrBroadcastNotFound) {
		t.Errorf("after delete = %v", err)
	}
}
