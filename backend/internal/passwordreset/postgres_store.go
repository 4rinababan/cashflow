package passwordreset

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

type PostgresStore struct {
	pool *pgxpool.Pool
}

func NewPostgresStore(pool *pgxpool.Pool) *PostgresStore { return &PostgresStore{pool: pool} }

const requestCols = `id, phone_e164, new_password_hash, code_hash, secret_hash,
	attempts, status, expires_at, verified_at, created_at`

func scanRequest(row pgx.Row) (Request, error) {
	var r Request
	var status string
	err := row.Scan(&r.ID, &r.Phone, &r.NewPasswordHash, &r.CodeHash, &r.SecretHash,
		&r.Attempts, &status, &r.ExpiresAt, &r.VerifiedAt, &r.CreatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return Request{}, ErrNotFound
	}
	r.Status = Status(status)
	return r, err
}

func (s *PostgresStore) Create(ctx context.Context, r Request) (Request, error) {
	return scanRequest(s.pool.QueryRow(ctx, `
		INSERT INTO password_resets (phone_e164, new_password_hash, code_hash, secret_hash, status, expires_at)
		VALUES ($1, $2, $3, $4, $5, $6)
		RETURNING `+requestCols,
		r.Phone, r.NewPasswordHash, r.CodeHash, r.SecretHash, string(r.Status), r.ExpiresAt))
}

func (s *PostgresStore) CountSince(ctx context.Context, phone string, since time.Time) (int, error) {
	var n int
	err := s.pool.QueryRow(ctx,
		`SELECT count(*) FROM password_resets WHERE phone_e164 = $1 AND created_at >= $2`, phone, since).Scan(&n)
	return n, err
}

func (s *PostgresStore) LatestPending(ctx context.Context, phone string, now time.Time) (Request, error) {
	return scanRequest(s.pool.QueryRow(ctx, `
		SELECT `+requestCols+` FROM password_resets
		WHERE phone_e164 = $1 AND status = 'pending' AND expires_at > $2
		ORDER BY created_at DESC LIMIT 1`, phone, now))
}

func (s *PostgresStore) MarkVerified(ctx context.Context, id string, now, expires time.Time) (bool, error) {
	tag, err := s.pool.Exec(ctx, `
		UPDATE password_resets SET status = 'verified', verified_at = $2, expires_at = $3
		WHERE id = $1 AND status = 'pending' AND expires_at > $2`, id, now, expires)
	return tag.RowsAffected() == 1, err
}

func (s *PostgresStore) AddAttempt(ctx context.Context, id string, max int) error {
	_, err := s.pool.Exec(ctx, `
		UPDATE password_resets
		SET attempts = attempts + 1,
		    status = CASE WHEN attempts + 1 >= $2 THEN 'expired' ELSE status END
		WHERE id = $1 AND status = 'pending'`, id, max)
	return err
}

func (s *PostgresStore) Get(ctx context.Context, id string) (Request, error) {
	r, err := scanRequest(s.pool.QueryRow(ctx, `SELECT `+requestCols+` FROM password_resets WHERE id = $1`, id))
	if err != nil && !errors.Is(err, ErrNotFound) {
		// A malformed UUID is an unknown reset, not a server error.
		var invalid interface{ SQLState() string }
		if errors.As(err, &invalid) && invalid.SQLState() == "22P02" {
			return Request{}, ErrNotFound
		}
	}
	return r, err
}

func (s *PostgresStore) Claim(ctx context.Context, id string, now time.Time) (Request, error) {
	return scanRequest(s.pool.QueryRow(ctx, `
		UPDATE password_resets SET status = 'completed'
		WHERE id = $1 AND status = 'verified' AND expires_at > $2
		RETURNING `+requestCols, id, now))
}
