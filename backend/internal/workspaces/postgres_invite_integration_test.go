package workspaces

import (
	"context"
	"errors"
	"os"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

// Runs only when WORKSPACES_PG_DSN points at a migrated SCRATCH database. It
// creates its own users (it-ws-invite-*@example.com) and workspace
// (it-ws-invite) and deletes them afterwards.
func TestPostgresInviteStore_Accept_Integration(t *testing.T) {
	dsn := os.Getenv("WORKSPACES_PG_DSN")
	if dsn == "" {
		t.Skip("WORKSPACES_PG_DSN not set")
	}
	ctx := context.Background()
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	cleanup := func() {
		pool.Exec(ctx, `DELETE FROM workspaces WHERE name = 'it-ws-invite'`)              //nolint:errcheck
		pool.Exec(ctx, `DELETE FROM users WHERE email LIKE 'it-ws-invite-%@example.com'`) //nolint:errcheck
	}
	cleanup()
	t.Cleanup(cleanup)

	newUser := func(email string) string {
		t.Helper()
		var id string
		if err := pool.QueryRow(ctx, `INSERT INTO users (email, password_hash, display_name) VALUES ($1, 'x', 'Budi Santoso') RETURNING id`, email).Scan(&id); err != nil {
			t.Fatal(err)
		}
		return id
	}
	ownerID := newUser("it-ws-invite-owner@example.com")
	inviteeID := newUser("it-ws-invite-budi@example.com")
	otherID := newUser("it-ws-invite-other@example.com")

	var wsID string
	if err := pool.QueryRow(ctx, `INSERT INTO workspaces (name) VALUES ('it-ws-invite') RETURNING id`).Scan(&wsID); err != nil {
		t.Fatal(err)
	}
	store := NewPostgresInviteStore(pool)
	newInvite := func(hash string, expires time.Time) Invite {
		t.Helper()
		inv, err := store.Create(ctx, Invite{WorkspaceID: wsID, Email: "it-ws-invite-budi@example.com", TokenHash: hash, InvitedBy: ownerID, ExpiresAt: expires})
		if err != nil {
			t.Fatal(err)
		}
		return inv
	}
	isMember := func(userID string) bool {
		var n int
		if err := pool.QueryRow(ctx, `SELECT count(*) FROM workspace_members WHERE workspace_id = $1 AND user_id = $2`, wsID, userID).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n == 1
	}

	t.Run("another account cannot accept", func(t *testing.T) {
		inv := newInvite("it-ws-invite-wrong", time.Now().Add(time.Hour))
		if err := store.Accept(ctx, inv.ID, otherID); !errors.Is(err, ErrInviteInvalid) {
			t.Fatalf("Accept by other account = %v, want ErrInviteInvalid", err)
		}
		if isMember(otherID) {
			t.Fatal("other account became a member")
		}
	})

	t.Run("expired invite cannot be accepted", func(t *testing.T) {
		inv := newInvite("it-ws-invite-expired", time.Now().Add(-time.Minute))
		if err := store.Accept(ctx, inv.ID, inviteeID); !errors.Is(err, ErrInviteInvalid) {
			t.Fatalf("Accept of expired invite = %v, want ErrInviteInvalid", err)
		}
	})

	t.Run("concurrent accepts: exactly one wins", func(t *testing.T) {
		inv := newInvite("it-ws-invite-race", time.Now().Add(time.Hour))
		const racers = 8
		var wg sync.WaitGroup
		results := make([]error, racers)
		for i := 0; i < racers; i++ {
			wg.Add(1)
			go func(i int) {
				defer wg.Done()
				results[i] = store.Accept(ctx, inv.ID, inviteeID)
			}(i)
		}
		wg.Wait()
		wins := 0
		for _, err := range results {
			switch {
			case err == nil:
				wins++
			case !errors.Is(err, ErrInviteInvalid) && !errors.Is(err, ErrAlreadyAMember):
				t.Fatalf("Accept error = %v", err)
			}
		}
		if wins != 1 || !isMember(inviteeID) {
			t.Fatalf("wins = %d, member = %v; want 1 win and membership", wins, isMember(inviteeID))
		}
	})

	t.Run("already a member via a second invite", func(t *testing.T) {
		inv := newInvite("it-ws-invite-second", time.Now().Add(time.Hour))
		if err := store.Accept(ctx, inv.ID, inviteeID); !errors.Is(err, ErrAlreadyAMember) {
			t.Fatalf("Accept when already a member = %v, want ErrAlreadyAMember", err)
		}
		got, err := store.GetByTokenHash(ctx, "it-ws-invite-second")
		if err != nil {
			t.Fatal(err)
		}
		if got.AcceptedAt != nil {
			t.Fatal("invite marked accepted although the member insert was rolled back")
		}
	})
}
