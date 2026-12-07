package signup

import (
	"context"
	"errors"
	"os"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

// Runs only when SIGNUP_PG_DSN points at a migrated SCRATCH database. It uses
// phones +62812999300xx and deletes their signup rows afterwards.
func TestPostgresStore_Integration(t *testing.T) {
	dsn := os.Getenv("SIGNUP_PG_DSN")
	if dsn == "" {
		t.Skip("SIGNUP_PG_DSN not set")
	}
	ctx := context.Background()
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	cleanup := func() {
		pool.Exec(ctx, `DELETE FROM signup_requests WHERE phone_e164 LIKE '+62812999300%'`) //nolint:errcheck
	}
	cleanup()
	t.Cleanup(cleanup)

	store := NewPostgresStore(pool)
	now := time.Now()
	create := func(phone string, expires time.Time) Request {
		t.Helper()
		r, err := store.Create(ctx, Request{
			Phone: phone, DisplayName: "Budi Santoso", PasswordHash: "x",
			CodeHash: "code-" + phone, SecretHash: "secret-" + phone, Status: StatusPending, ExpiresAt: expires,
		})
		if err != nil {
			t.Fatal(err)
		}
		return r
	}

	t.Run("create, count and find the newest pending", func(t *testing.T) {
		const phone = "+6281299930001"
		older := create(phone, now.Add(10*time.Minute))
		newer := create(phone, now.Add(10*time.Minute))
		if older.Email != "" || older.Status != StatusPending {
			t.Fatalf("created = %+v", older)
		}
		if n, err := store.CountSince(ctx, phone, now.Add(-time.Hour)); err != nil || n != 2 {
			t.Fatalf("CountSince = %d, %v; want 2", n, err)
		}
		got, err := store.LatestPending(ctx, phone, now)
		if err != nil || got.ID != newer.ID {
			t.Fatalf("LatestPending = %s, %v; want %s", got.ID, err, newer.ID)
		}
		if _, err := store.LatestPending(ctx, phone, now.Add(time.Hour)); !errors.Is(err, ErrNotFound) {
			t.Fatalf("LatestPending after expiry = %v, want ErrNotFound", err)
		}
	})

	t.Run("wrong codes lock the request at max", func(t *testing.T) {
		r := create("+6281299930002", now.Add(10*time.Minute))
		for i := 0; i < 3; i++ {
			if err := store.AddAttempt(ctx, r.ID, 3); err != nil {
				t.Fatal(err)
			}
		}
		got, err := store.Get(ctx, r.ID)
		if err != nil || got.Status != StatusExpired || got.Attempts != 3 {
			t.Fatalf("after 3 wrong codes = %+v, %v; want expired with 3 attempts", got, err)
		}
		if ok, err := store.MarkVerified(ctx, r.ID, now, now.Add(30*time.Minute)); err != nil || ok {
			t.Fatalf("MarkVerified on a locked request = %v, %v; want false", ok, err)
		}
	})

	t.Run("verify once, claim once under concurrency", func(t *testing.T) {
		r := create("+6281299930003", now.Add(10*time.Minute))
		if ok, err := store.MarkVerified(ctx, r.ID, now, now.Add(30*time.Minute)); err != nil || !ok {
			t.Fatalf("MarkVerified = %v, %v", ok, err)
		}
		if ok, _ := store.MarkVerified(ctx, r.ID, now, now.Add(30*time.Minute)); ok {
			t.Fatal("second MarkVerified succeeded")
		}
		const racers = 8
		var wg sync.WaitGroup
		wins := make(chan string, racers)
		for i := 0; i < racers; i++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				got, err := store.Claim(ctx, r.ID, now)
				switch {
				case err == nil:
					wins <- got.Phone
				case !errors.Is(err, ErrNotFound):
					t.Errorf("Claim error = %v", err)
				}
			}()
		}
		wg.Wait()
		close(wins)
		if len(wins) != 1 {
			t.Fatalf("claims won = %d, want exactly 1", len(wins))
		}
	})

	t.Run("a verified request past its window cannot be claimed", func(t *testing.T) {
		r := create("+6281299930004", now.Add(10*time.Minute))
		if ok, err := store.MarkVerified(ctx, r.ID, now, now.Add(time.Minute)); err != nil || !ok {
			t.Fatalf("MarkVerified = %v, %v", ok, err)
		}
		if _, err := store.Claim(ctx, r.ID, now.Add(2*time.Minute)); !errors.Is(err, ErrNotFound) {
			t.Fatalf("late Claim = %v, want ErrNotFound", err)
		}
	})

	t.Run("a malformed id is just not found", func(t *testing.T) {
		if _, err := store.Get(ctx, "not-a-uuid"); !errors.Is(err, ErrNotFound) {
			t.Fatalf("Get(not-a-uuid) = %v, want ErrNotFound", err)
		}
	})
}
