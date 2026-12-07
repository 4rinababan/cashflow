package receiptstore

import (
	"context"
	"errors"
	"os"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

// Runs only when RECEIPTSTORE_PG_DSN points at a fully migrated SCRATCH database
// (never a shared or production one). The sweep step uses a cutoff in the year
// 2000 so it can only catch the test row seeded with that created_at.
// All seeded rows hang off throwaway workspaces and are removed at the end.
func TestPostgresStore_Integration(t *testing.T) {
	dsn := os.Getenv("RECEIPTSTORE_PG_DSN")
	if dsn == "" {
		t.Skip("RECEIPTSTORE_PG_DSN not set")
	}
	ctx := context.Background()
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	s := NewPostgresStore(pool)
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}

	var userID, ws1, ws2, acc, cat, tx1, tx2 string
	must(pool.QueryRow(ctx, `INSERT INTO users (phone_e164, email, password_hash, display_name) VALUES ('+62818'||lpad(floor(random()*100000000)::bigint::text, 8, '0'), 'rs-it-'||gen_random_uuid()||'@example.test','x','rs') RETURNING id`).Scan(&userID))
	must(pool.QueryRow(ctx, `INSERT INTO workspaces (name) VALUES ('rs-it-1') RETURNING id`).Scan(&ws1))
	must(pool.QueryRow(ctx, `INSERT INTO workspaces (name) VALUES ('rs-it-2') RETURNING id`).Scan(&ws2))
	t.Cleanup(func() {
		c := context.Background()
		pool.Exec(c, `DELETE FROM workspaces WHERE id = ANY($1)`, []string{ws1, ws2})
		pool.Exec(c, `DELETE FROM users WHERE id = $1`, userID)
		pool.Exec(c, `DELETE FROM receipt_object_tombstones WHERE object_key = ANY($1)`, []string{"receipts/rs-it/one", "receipts/rs-it/two", "receipts/rs-it/three"})
	})
	must(pool.QueryRow(ctx, `INSERT INTO accounts (name, currency, workspace_id, created_by_user_id) VALUES ('a','IDR',$1,$2) RETURNING id`, ws1, userID).Scan(&acc))
	must(pool.QueryRow(ctx, `INSERT INTO categories (name, kind, workspace_id, created_by_user_id) VALUES ('c','expense',$1,$2) RETURNING id`, ws1, userID).Scan(&cat))
	for _, id := range []*string{&tx1, &tx2} {
		must(pool.QueryRow(ctx, `INSERT INTO transactions (workspace_id, created_by_user_id, account_id, category_id, direction, amount_minor, currency, occurred_at) VALUES ($1,$2,$3,$4,'expense',1000,'IDR',current_date) RETURNING id`, ws1, userID, acc, cat).Scan(id))
	}

	mk := func(key string) Photo {
		p, err := s.Create(ctx, Photo{WorkspaceID: ws1, ObjectKey: "receipts/rs-it/" + key, ContentType: "image/jpeg", SizeBytes: 123, Source: "app", CreatedByUserID: userID})
		must(err)
		if p.ID == "" || p.TransactionID != nil || p.SizeBytes != 123 || p.CreatedAt.IsZero() {
			t.Fatalf("bad created photo %+v", p)
		}
		return p
	}
	p1, p2 := mk("one"), mk("two")
	_, err = pool.Exec(ctx, `UPDATE receipt_photos SET created_at = $2 WHERE id = $1`, p2.ID, time.Date(2000, 1, 1, 0, 0, 0, 0, time.UTC))
	must(err)

	// workspace isolation
	if _, err := s.Get(ctx, ws2, p1.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("Get other ws: %v", err)
	}
	if err := s.Attach(ctx, ws2, p1.ID, tx1); !errors.Is(err, ErrNotFound) {
		t.Fatalf("Attach other ws: %v", err)
	}
	if err := s.Attach(ctx, ws1, p1.ID, "00000000-0000-0000-0000-000000000000"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("Attach unknown tx: %v", err)
	}
	must(s.Attach(ctx, ws1, p1.ID, tx1))
	if err := s.Attach(ctx, ws1, p1.ID, tx2); !errors.Is(err, ErrAlreadyAttached) {
		t.Fatalf("re-attach: %v", err)
	}
	if err := s.Attach(ctx, ws1, p2.ID, tx1); !errors.Is(err, ErrAlreadyAttached) {
		t.Fatalf("tx already has photo: %v", err)
	}
	// a soft-deleted transaction cannot take a photo
	var txDeleted string
	must(pool.QueryRow(ctx, `INSERT INTO transactions (workspace_id, created_by_user_id, account_id, category_id, direction, amount_minor, currency, occurred_at, deleted_at) VALUES ($1,$2,$3,$4,'expense',1000,'IDR',current_date,now()) RETURNING id`, ws1, userID, acc, cat).Scan(&txDeleted))
	p3 := mk("three")
	if err := s.Attach(ctx, ws1, p3.ID, txDeleted); !errors.Is(err, ErrNotFound) {
		t.Fatalf("Attach soft-deleted tx: %v", err)
	}
	if got, err := s.Get(ctx, ws1, p3.ID); err != nil || got.TransactionID != nil {
		t.Fatalf("photo after refused attach = %+v, %v", got, err)
	}

	got, err := s.GetByTransaction(ctx, ws1, tx1)
	must(err)
	if got.ID != p1.ID || got.TransactionID == nil || *got.TransactionID != tx1 {
		t.Fatalf("GetByTransaction %+v", got)
	}
	if _, err := s.GetByTransaction(ctx, ws2, tx1); !errors.Is(err, ErrNotFound) {
		t.Fatalf("GetByTransaction other ws: %v", err)
	}

	// sweep path: unattached p2 deleted, attached p1 kept, tombstone created by trigger
	n, err := s.DeleteUnattachedBefore(ctx, time.Date(2000, 1, 2, 0, 0, 0, 0, time.UTC))
	must(err)
	if n != 1 {
		t.Fatalf("deleted %d", n)
	}
	if _, err := s.Get(ctx, ws1, p1.ID); err != nil {
		t.Fatalf("attached photo removed: %v", err)
	}
	if _, err := s.Get(ctx, ws1, p2.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("unattached photo kept: %v", err)
	}
	keys, err := s.TakeTombstones(ctx, 1000)
	must(err)
	found := false
	for _, k := range keys {
		found = found || k == p2.ObjectKey
	}
	if !found {
		t.Fatalf("tombstone missing: %v", keys)
	}
	must(s.DeleteTombstone(ctx, p2.ObjectKey))

	// deleting the transaction cascades the photo and leaves a tombstone
	_, err = pool.Exec(ctx, `DELETE FROM transactions WHERE id = $1`, tx1)
	must(err)
	keys, err = s.TakeTombstones(ctx, 1000)
	must(err)
	found = false
	for _, k := range keys {
		found = found || k == p1.ObjectKey
	}
	if !found {
		t.Fatalf("cascade tombstone missing: %v", keys)
	}
	must(s.DeleteTombstone(ctx, p1.ObjectKey))
}
