package ledger

import (
	"context"
	"errors"
	"os"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

// Runs only when LEDGER_PG_DSN points at a fully migrated SCRATCH database
// (never a shared or production one). All seeded rows hang off throwaway
// workspaces/users and are removed at the end; only this test's tombstone key
// is touched.
func TestPostgresTransactionStore_SourceReceiptAndDelete_Integration(t *testing.T) {
	dsn := os.Getenv("LEDGER_PG_DSN")
	if dsn == "" {
		t.Skip("LEDGER_PG_DSN not set")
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

	const objectKey = "receipts/ledger-it/one"
	var userID, ws1, ws2, acc, cat, photoID string
	must(pool.QueryRow(ctx, `INSERT INTO users (phone_e164, email, password_hash, display_name) VALUES ('+62819'||lpad(floor(random()*100000000)::bigint::text, 8, '0'), 'lg-it-'||gen_random_uuid()||'@example.test','x','lg') RETURNING id`).Scan(&userID))
	must(pool.QueryRow(ctx, `INSERT INTO workspaces (name) VALUES ('lg-it-1') RETURNING id`).Scan(&ws1))
	must(pool.QueryRow(ctx, `INSERT INTO workspaces (name) VALUES ('lg-it-2') RETURNING id`).Scan(&ws2))
	t.Cleanup(func() {
		c := context.Background()
		pool.Exec(c, `DELETE FROM workspaces WHERE id = ANY($1)`, []string{ws1, ws2})
		pool.Exec(c, `DELETE FROM users WHERE id = $1`, userID)
		pool.Exec(c, `DELETE FROM receipt_object_tombstones WHERE object_key = $1`, objectKey)
	})
	must(pool.QueryRow(ctx, `INSERT INTO accounts (name, currency, workspace_id, created_by_user_id) VALUES ('a','IDR',$1,$2) RETURNING id`, ws1, userID).Scan(&acc))
	must(pool.QueryRow(ctx, `INSERT INTO categories (name, kind, workspace_id, created_by_user_id) VALUES ('c','expense',$1,$2) RETURNING id`, ws1, userID).Scan(&cat))

	store := NewPostgresTransactionStore(pool)
	tx, err := store.Create(ctx, Transaction{
		WorkspaceID: ws1, CreatedByUserID: userID, AccountID: acc, CategoryID: cat,
		Direction: DirectionExpense, AmountMinor: 1000, Currency: "IDR",
		OccurredAt: time.Now(), Source: SourceWhatsApp, IdempotencyKey: "lg-it-key-0001",
	})
	must(err)
	if tx.Source != SourceWhatsApp || tx.HasReceipt {
		t.Fatalf("created = source %q hasReceipt %v, want whatsapp/false", tx.Source, tx.HasReceipt)
	}
	byKey, err := store.GetByIdempotencyKey(ctx, ws1, "lg-it-key-0001")
	must(err)
	if byKey.ID != tx.ID {
		t.Fatalf("GetByIdempotencyKey = %s, want %s", byKey.ID, tx.ID)
	}
	if _, err := store.GetByIdempotencyKey(ctx, ws2, "lg-it-key-0001"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("GetByIdempotencyKey other ws: %v", err)
	}

	must(pool.QueryRow(ctx, `INSERT INTO receipt_photos (workspace_id, object_key, content_type, size_bytes, source, created_by_user_id, transaction_id) VALUES ($1,$2,'image/jpeg',10,'whatsapp',$3,$4) RETURNING id`, ws1, objectKey, userID, tx.ID).Scan(&photoID))

	got, err := store.GetByID(ctx, ws1, tx.ID)
	must(err)
	if !got.HasReceipt {
		t.Fatal("GetByID HasReceipt = false, want true")
	}
	list, _, err := store.ListByWorkspace(ctx, ws1, TransactionFilter{Limit: 10})
	must(err)
	if len(list) != 1 || !list[0].HasReceipt || list[0].Source != SourceWhatsApp {
		t.Fatalf("list = %+v, want one whatsapp tx with receipt", list)
	}
	for _, tc := range []struct {
		direction Direction
		want      int
	}{{DirectionExpense, 1}, {DirectionIncome, 0}} {
		rows, total, err := store.ListByWorkspace(ctx, ws1, TransactionFilter{Direction: tc.direction, Limit: 10})
		must(err)
		if len(rows) != tc.want || total != tc.want {
			t.Fatalf("direction %s: %d rows, total %d, want %d", tc.direction, len(rows), total, tc.want)
		}
	}

	// Soft delete from the wrong workspace must neither delete nor un-attach.
	if err := store.SoftDelete(ctx, ws2, tx.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("SoftDelete other ws: %v", err)
	}
	var n int
	must(pool.QueryRow(ctx, `SELECT count(*) FROM receipt_photos WHERE id = $1`, photoID).Scan(&n))
	if n != 1 {
		t.Fatalf("photo rows after foreign delete = %d, want 1", n)
	}

	must(store.SoftDelete(ctx, ws1, tx.ID))
	must(pool.QueryRow(ctx, `SELECT count(*) FROM receipt_photos WHERE id = $1`, photoID).Scan(&n))
	if n != 0 {
		t.Fatalf("photo rows after delete = %d, want 0", n)
	}
	must(pool.QueryRow(ctx, `SELECT count(*) FROM receipt_object_tombstones WHERE object_key = $1`, objectKey).Scan(&n))
	if n != 1 {
		t.Fatalf("tombstones = %d, want 1", n)
	}
	if err := store.SoftDelete(ctx, ws1, tx.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("second SoftDelete: %v", err)
	}
}
