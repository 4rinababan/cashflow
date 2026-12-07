package users

import (
	"context"
	"errors"
	"os"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"
)

// Runs only when USERS_PG_DSN points at a migrated SCRATCH database. It uses
// phones +62812999400xx and deletes them afterwards.
func TestPostgresStore_PhoneIdentityIntegration(t *testing.T) {
	dsn := os.Getenv("USERS_PG_DSN")
	if dsn == "" {
		t.Skip("USERS_PG_DSN not set")
	}
	ctx := context.Background()
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	cleanup := func() {
		pool.Exec(ctx, `DELETE FROM users WHERE phone_e164 LIKE '+62812999400%'`) //nolint:errcheck
	}
	cleanup()
	t.Cleanup(cleanup)
	s := NewPostgresStore(pool)

	// Two users without email: NULL emails never collide.
	a, err := s.Create(ctx, User{Phone: "+6281299940001", PasswordHash: "x", DisplayName: "Budi Santoso"})
	if err != nil || a.Email != "" || a.Phone != "+6281299940001" {
		t.Fatalf("create without email = %+v, %v", a, err)
	}
	if _, err := s.Create(ctx, User{Phone: "+6281299940002", PasswordHash: "x", DisplayName: "Budi Santoso"}); err != nil {
		t.Fatalf("second user without email: %v", err)
	}

	if _, err := s.Create(ctx, User{Phone: "+6281299940001", PasswordHash: "x", DisplayName: "Budi Santoso"}); !errors.Is(err, ErrPhoneTaken) {
		t.Fatalf("duplicate phone = %v, want ErrPhoneTaken", err)
	}
	if _, err := s.Create(ctx, User{Phone: "+6281299940003", Email: "it-users-budi@example.com", PasswordHash: "x", DisplayName: "Budi Santoso"}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Create(ctx, User{Phone: "+6281299940004", Email: "it-users-budi@example.com", PasswordHash: "x", DisplayName: "Budi Santoso"}); !errors.Is(err, ErrEmailTaken) {
		t.Fatalf("duplicate email = %v, want ErrEmailTaken", err)
	}

	got, err := s.GetByPhone(ctx, "+6281299940001")
	if err != nil || got.ID != a.ID {
		t.Fatalf("GetByPhone = %+v, %v", got, err)
	}
	if _, err := s.GetByPhone(ctx, "+6281299940099"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("GetByPhone(unknown) = %v, want ErrNotFound", err)
	}
	if got, err := s.GetByID(ctx, a.ID); err != nil || got.Email != "" {
		t.Fatalf("GetByID of a user without email = %+v, %v", got, err)
	}
}
