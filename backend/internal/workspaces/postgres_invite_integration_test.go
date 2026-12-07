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
// creates its own users (phones +62812999000xx) and workspace (it-ws-invite)
// and deletes them afterwards.
func TestPostgresInviteStore_Integration(t *testing.T) {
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
		pool.Exec(ctx, `DELETE FROM workspaces WHERE name = 'it-ws-invite'`)                  //nolint:errcheck
		pool.Exec(ctx, `DELETE FROM users WHERE phone_e164 LIKE '+62812999000%'`)             //nolint:errcheck
		pool.Exec(ctx, `DELETE FROM workspace_invites WHERE phone_e164 LIKE '+62812999000%'`) //nolint:errcheck
	}
	cleanup()
	t.Cleanup(cleanup)

	const (
		ownerPhone   = "+6281299900001"
		inviteePhone = "+6281299900002"
		otherPhone   = "+6281299900003"
	)
	newUser := func(phone string) string {
		t.Helper()
		var id string
		if err := pool.QueryRow(ctx, `INSERT INTO users (phone_e164, password_hash, display_name) VALUES ($1, 'x', 'Budi Santoso') RETURNING id`, phone).Scan(&id); err != nil {
			t.Fatal(err)
		}
		return id
	}
	ownerID := newUser(ownerPhone)
	inviteeID := newUser(inviteePhone)
	otherID := newUser(otherPhone)

	var wsID string
	if err := pool.QueryRow(ctx, `INSERT INTO workspaces (name) VALUES ('it-ws-invite') RETURNING id`).Scan(&wsID); err != nil {
		t.Fatal(err)
	}
	store := NewPostgresInviteStore(pool)
	newInvite := func(expires time.Time) Invite {
		t.Helper()
		inv, err := store.Create(ctx, Invite{WorkspaceID: wsID, Phone: inviteePhone, InvitedBy: ownerID, ExpiresAt: expires})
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
	accepted := func(id string) bool {
		var at *time.Time
		if err := pool.QueryRow(ctx, `SELECT accepted_at FROM workspace_invites WHERE id = $1`, id).Scan(&at); err != nil {
			t.Fatal(err)
		}
		return at != nil
	}

	t.Run("re-invite extends the open invite and it is listed for the invitee only", func(t *testing.T) {
		first := newInvite(time.Now().Add(time.Hour))
		second := newInvite(time.Now().Add(2 * time.Hour))
		if second.ID != first.ID || !second.ExpiresAt.After(first.ExpiresAt) {
			t.Fatalf("re-invite = %s (expires %v), want %s extended", second.ID, second.ExpiresAt, first.ID)
		}
		mine, err := store.ListPendingForUser(ctx, inviteeID)
		if err != nil || len(mine) != 1 || mine[0].ID != first.ID || mine[0].WorkspaceName != "it-ws-invite" {
			t.Fatalf("ListPendingForUser(invitee) = %+v, %v", mine, err)
		}
		if other, err := store.ListPendingForUser(ctx, otherID); err != nil || len(other) != 0 {
			t.Fatalf("ListPendingForUser(other) = %+v, %v; want none", other, err)
		}
	})

	t.Run("another account cannot accept", func(t *testing.T) {
		inv := newInvite(time.Now().Add(time.Hour))
		if _, err := store.Accept(ctx, inv.ID, otherID); !errors.Is(err, ErrInviteInvalid) {
			t.Fatalf("Accept by other account = %v, want ErrInviteInvalid", err)
		}
		if isMember(otherID) {
			t.Fatal("other account became a member")
		}
	})

	t.Run("a malformed id is just invalid", func(t *testing.T) {
		if _, err := store.Accept(ctx, "not-a-uuid", inviteeID); !errors.Is(err, ErrInviteInvalid) {
			t.Fatalf("Accept(not-a-uuid) = %v, want ErrInviteInvalid", err)
		}
	})

	t.Run("expired invite cannot be accepted", func(t *testing.T) {
		inv := newInvite(time.Now().Add(-time.Minute))
		if _, err := store.Accept(ctx, inv.ID, inviteeID); !errors.Is(err, ErrInviteInvalid) {
			t.Fatalf("Accept of expired invite = %v, want ErrInviteInvalid", err)
		}
	})

	t.Run("concurrent accepts: exactly one wins", func(t *testing.T) {
		inv := newInvite(time.Now().Add(time.Hour))
		const racers = 8
		var wg sync.WaitGroup
		results := make([]error, racers)
		for i := 0; i < racers; i++ {
			wg.Add(1)
			go func(i int) {
				defer wg.Done()
				ws, err := store.Accept(ctx, inv.ID, inviteeID)
				if err == nil && ws != wsID {
					t.Errorf("Accept returned workspace %s, want %s", ws, wsID)
				}
				results[i] = err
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
		inv := newInvite(time.Now().Add(time.Hour))
		if _, err := store.Accept(ctx, inv.ID, inviteeID); !errors.Is(err, ErrAlreadyAMember) {
			t.Fatalf("Accept when already a member = %v, want ErrAlreadyAMember", err)
		}
		if accepted(inv.ID) {
			t.Fatal("invite marked accepted although the member insert was rolled back")
		}
	})
}
