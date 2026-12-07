package auth

import (
	"context"
	"errors"
	"os"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

// Runs only when AUTH_PG_DSN points at a migrated SCRATCH database. It
// creates its own user (it-auth-refresh@example.com) and deletes it
// afterwards; the user delete cascades to the refresh tokens.
func TestPostgresRefreshTokenStore_RotateAndRevokeChain_Integration(t *testing.T) {
	dsn := os.Getenv("AUTH_PG_DSN")
	if dsn == "" {
		t.Skip("AUTH_PG_DSN not set")
	}
	ctx := context.Background()
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	cleanup := func() {
		pool.Exec(ctx, `DELETE FROM users WHERE email = 'it-auth-refresh@example.com'`) //nolint:errcheck
	}
	cleanup()
	t.Cleanup(cleanup)

	var userID string
	if err := pool.QueryRow(ctx, `INSERT INTO users (phone_e164, email, password_hash, display_name) VALUES ('+6281299910001', 'it-auth-refresh@example.com', 'x', 'Budi Santoso') RETURNING id`).Scan(&userID); err != nil {
		t.Fatal(err)
	}
	store := NewPostgresRefreshTokenStore(pool)
	token := func(hash string) RefreshToken {
		return RefreshToken{UserID: userID, TokenHash: hash, ExpiresAt: time.Now().Add(time.Hour)}
	}

	root, err := store.Create(ctx, token("it-root"))
	if err != nil {
		t.Fatal(err)
	}

	// Concurrent rotations of one token: exactly one may win, and the loser
	// must leave no orphan token behind.
	const racers = 8
	var wg sync.WaitGroup
	results := make([]error, racers)
	for i := 0; i < racers; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			_, results[i] = store.Rotate(ctx, root.ID, token("it-race-"+string(rune('a'+i))))
		}(i)
	}
	wg.Wait()
	wins := 0
	for _, err := range results {
		switch {
		case err == nil:
			wins++
		case !errors.Is(err, ErrInvalidToken):
			t.Fatalf("Rotate error = %v, want nil or ErrInvalidToken", err)
		}
	}
	if wins != 1 {
		t.Fatalf("successful concurrent rotations = %d, want exactly 1", wins)
	}
	var tokens int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM refresh_tokens WHERE user_id = $1`, userID).Scan(&tokens); err != nil {
		t.Fatal(err)
	}
	if tokens != 2 {
		t.Fatalf("refresh tokens after the race = %d, want 2 (root + winner)", tokens)
	}

	rootAfter, err := store.GetByHash(ctx, "it-root")
	if err != nil {
		t.Fatal(err)
	}
	child, err := store.Rotate(ctx, *rootAfter.ReplacedBy, token("it-grandchild"))
	if err != nil {
		t.Fatalf("rotate the winner: %v", err)
	}

	// Reuse of the root revokes every descendant, including the live one.
	if err := store.RevokeChain(ctx, root.ID); err != nil {
		t.Fatal(err)
	}
	got, err := store.GetByHash(ctx, child.TokenHash)
	if err != nil {
		t.Fatal(err)
	}
	if got.RevokedAt == nil {
		t.Fatal("the newest token in the chain is still live after RevokeChain")
	}
}
