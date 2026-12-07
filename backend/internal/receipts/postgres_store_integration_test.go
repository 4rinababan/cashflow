package receipts

import (
	"context"
	"os"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

// Runs only when RECEIPTS_PG_DSN points at a migrated SCRATCH database. It
// creates one user (it-receipts@example.com) and deletes it again; the scan
// and ai_usage rows cascade.
func TestPostgresScanStore_RecordWritesScanAndAIUsage_Integration(t *testing.T) {
	dsn := os.Getenv("RECEIPTS_PG_DSN")
	if dsn == "" {
		t.Skip("RECEIPTS_PG_DSN not set")
	}
	ctx := context.Background()
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	cleanup := func() { pool.Exec(ctx, `DELETE FROM users WHERE email = 'it-receipts@example.com'`) }
	cleanup()
	t.Cleanup(cleanup)

	var userID string
	if err := pool.QueryRow(ctx, `INSERT INTO users (email, password_hash, display_name, phone_e164)
		VALUES ('it-receipts@example.com', 'x', 'IT', '+6281200000096') RETURNING id`).Scan(&userID); err != nil {
		t.Fatal(err)
	}
	store := NewPostgresScanStore(pool)
	if err := store.Record(ctx, ScanRecord{UserID: userID, Status: ScanStatusOK, Provider: "it-model"}); err != nil {
		t.Fatal(err)
	}
	if err := store.Record(ctx, ScanRecord{UserID: userID, Status: ScanStatusFailed, ErrorCode: "provider_error", Provider: providerNone}); err != nil {
		t.Fatal(err)
	}

	n, err := store.CountSince(ctx, userID, time.Now().Add(-time.Hour))
	if err != nil || n != 2 {
		t.Fatalf("CountSince = %d, %v; want 2", n, err)
	}
	rows, err := pool.Query(ctx, `SELECT channel, kind, provider, status FROM ai_usage WHERE user_id = $1 ORDER BY status DESC`, userID)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var got []string
	for rows.Next() {
		var ch, kind, prov, st string
		if err := rows.Scan(&ch, &kind, &prov, &st); err != nil {
			t.Fatal(err)
		}
		got = append(got, ch+"/"+kind+"/"+prov+"/"+st)
	}
	want := []string{"app/photo/it-model/ok", "app/photo/none/failed"}
	if len(got) != 2 || got[0] != want[0] || got[1] != want[1] {
		t.Errorf("ai_usage = %v, want %v", got, want)
	}
}
