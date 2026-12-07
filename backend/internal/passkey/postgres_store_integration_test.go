package passkey

import (
	"context"
	"errors"
	"os"
	"testing"
	"time"

	"github.com/go-webauthn/webauthn/webauthn"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Runs only when PASSKEY_PG_DSN points at a migrated SCRATCH database. It
// creates users with phones +62812999500xx and deletes them afterwards; their
// passkeys and ceremonies cascade.
func TestPostgresStore_Integration(t *testing.T) {
	dsn := os.Getenv("PASSKEY_PG_DSN")
	if dsn == "" {
		t.Skip("PASSKEY_PG_DSN not set")
	}
	ctx := context.Background()
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	cleanup := func() {
		pool.Exec(ctx, `DELETE FROM users WHERE phone_e164 LIKE '+62812999500%'`)                                    //nolint:errcheck
		pool.Exec(ctx, `DELETE FROM passkey_ceremonies WHERE user_id IS NULL AND data->>'challenge' LIKE 'it-pk-%'`) //nolint:errcheck
	}
	cleanup()
	t.Cleanup(cleanup)
	newUser := func(phone string) string {
		t.Helper()
		var id string
		if err := pool.QueryRow(ctx, `INSERT INTO users (phone_e164, password_hash, display_name) VALUES ($1, 'x', 'Budi Santoso') RETURNING id`, phone).Scan(&id); err != nil {
			t.Fatal(err)
		}
		return id
	}
	budi, siti := newUser("+6281299950001"), newUser("+6281299950002")
	s := NewPostgresStore(pool)

	t.Run("credentials", func(t *testing.T) {
		c, err := s.Create(ctx, Credential{UserID: budi, CredentialID: []byte{1, 2, 3}, Data: webauthn.Credential{ID: []byte{1, 2, 3}, PublicKey: []byte{9}}, Name: "HP Budi"})
		if err != nil || c.ID == "" || c.Name != "HP Budi" {
			t.Fatalf("Create = %+v, %v", c, err)
		}
		if _, err := s.Create(ctx, Credential{UserID: siti, CredentialID: []byte{1, 2, 3}, Data: webauthn.Credential{ID: []byte{1, 2, 3}}}); !errors.Is(err, ErrDuplicate) {
			t.Fatalf("duplicate credential id = %v, want ErrDuplicate", err)
		}
		got, err := s.GetByCredentialID(ctx, []byte{1, 2, 3})
		if err != nil || got.ID != c.ID || got.UserID != budi || string(got.Data.PublicKey) != string([]byte{9}) {
			t.Fatalf("GetByCredentialID = %+v, %v", got, err)
		}
		if _, err := s.GetByCredentialID(ctx, []byte{7}); !errors.Is(err, ErrNotFound) {
			t.Fatalf("unknown credential = %v", err)
		}
		updated := got.Data
		updated.Authenticator.SignCount = 5
		if err := s.UpdateAfterLogin(ctx, c.ID, updated, time.Now()); err != nil {
			t.Fatal(err)
		}
		list, err := s.ListByUser(ctx, budi)
		if err != nil || len(list) != 1 || list[0].Data.Authenticator.SignCount != 5 || list[0].LastUsedAt == nil {
			t.Fatalf("ListByUser = %+v, %v", list, err)
		}
		if err := s.Delete(ctx, siti, c.ID); !errors.Is(err, ErrNotFound) {
			t.Fatalf("delete by another user = %v, want ErrNotFound", err)
		}
		if err := s.Delete(ctx, budi, "not-a-uuid"); !errors.Is(err, ErrNotFound) {
			t.Fatalf("delete malformed id = %v, want ErrNotFound", err)
		}
		if err := s.Delete(ctx, budi, c.ID); err != nil {
			t.Fatal(err)
		}
	})

	t.Run("ceremonies are single use and expire", func(t *testing.T) {
		now := time.Now()
		reg, err := s.CreateCeremony(ctx, Ceremony{UserID: budi, Kind: kindRegister, Session: webauthn.SessionData{Challenge: "it-pk-reg"}, ExpiresAt: now.Add(time.Minute)})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := s.TakeCeremony(ctx, reg.ID, kindLogin, now); !errors.Is(err, ErrCeremony) {
			t.Fatalf("take with the wrong kind = %v, want ErrCeremony", err)
		}
		got, err := s.TakeCeremony(ctx, reg.ID, kindRegister, now)
		if err != nil || got.UserID != budi || got.Session.Challenge != "it-pk-reg" {
			t.Fatalf("TakeCeremony = %+v, %v", got, err)
		}
		if _, err := s.TakeCeremony(ctx, reg.ID, kindRegister, now); !errors.Is(err, ErrCeremony) {
			t.Fatalf("second take = %v, want ErrCeremony", err)
		}

		login, err := s.CreateCeremony(ctx, Ceremony{Kind: kindLogin, Session: webauthn.SessionData{Challenge: "it-pk-login"}, ExpiresAt: now.Add(time.Minute)})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := s.TakeCeremony(ctx, login.ID, kindLogin, now.Add(2*time.Minute)); !errors.Is(err, ErrCeremony) {
			t.Fatalf("expired take = %v, want ErrCeremony", err)
		}
		if _, err := s.TakeCeremony(ctx, "not-a-uuid", kindLogin, now); !errors.Is(err, ErrCeremony) {
			t.Fatalf("malformed id = %v, want ErrCeremony", err)
		}
	})
}
