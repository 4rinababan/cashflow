package auth

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// RefreshToken is one issued refresh token, stored hashed. Revoked/expired
// rows are kept (not deleted) so a reused, already-revoked token can still be
// detected and rejected rather than silently vanishing.
type RefreshToken struct {
	ID         string
	UserID     string
	TokenHash  string
	ExpiresAt  time.Time
	RevokedAt  *time.Time
	ReplacedBy *string
	CreatedAt  time.Time
}

func (rt RefreshToken) isUsable(now time.Time) bool {
	return rt.RevokedAt == nil && now.Before(rt.ExpiresAt)
}

// RefreshTokenStore persists refresh tokens. The Postgres implementation is
// below; auth's tests use an in-memory fake.
type RefreshTokenStore interface {
	Create(ctx context.Context, rt RefreshToken) (RefreshToken, error)
	GetByHash(ctx context.Context, hash string) (RefreshToken, error)
	Revoke(ctx context.Context, id string, replacedBy *string) error
	// Rotate atomically stores next and revokes oldID pointing at it, but only
	// while oldID is still unrevoked and unexpired; otherwise nothing is
	// stored and it returns ErrInvalidToken. Two concurrent refreshes of the
	// same token therefore cannot both succeed.
	Rotate(ctx context.Context, oldID string, next RefreshToken) (RefreshToken, error)
	// RevokeChain revokes every token issued from id by rotation (following
	// replaced_by), used when an already-rotated token is presented again.
	RevokeChain(ctx context.Context, id string) error
}

type PostgresRefreshTokenStore struct {
	pool *pgxpool.Pool
}

func NewPostgresRefreshTokenStore(pool *pgxpool.Pool) *PostgresRefreshTokenStore {
	return &PostgresRefreshTokenStore{pool: pool}
}

func (s *PostgresRefreshTokenStore) Create(ctx context.Context, rt RefreshToken) (RefreshToken, error) {
	const q = `
		INSERT INTO refresh_tokens (user_id, token_hash, expires_at)
		VALUES ($1, $2, $3)
		RETURNING id, user_id, token_hash, expires_at, revoked_at, replaced_by, created_at
	`
	return scanRefreshToken(s.pool.QueryRow(ctx, q, rt.UserID, rt.TokenHash, rt.ExpiresAt))
}

func (s *PostgresRefreshTokenStore) GetByHash(ctx context.Context, hash string) (RefreshToken, error) {
	const q = `
		SELECT id, user_id, token_hash, expires_at, revoked_at, replaced_by, created_at
		FROM refresh_tokens WHERE token_hash = $1
	`
	rt, err := scanRefreshToken(s.pool.QueryRow(ctx, q, hash))
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return RefreshToken{}, ErrInvalidToken
		}
		return RefreshToken{}, err
	}
	return rt, nil
}

func (s *PostgresRefreshTokenStore) Revoke(ctx context.Context, id string, replacedBy *string) error {
	const q = `UPDATE refresh_tokens SET revoked_at = now(), replaced_by = $2 WHERE id = $1`
	_, err := s.pool.Exec(ctx, q, id, replacedBy)
	return err
}

func (s *PostgresRefreshTokenStore) Rotate(ctx context.Context, oldID string, next RefreshToken) (RefreshToken, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return RefreshToken{}, err
	}
	defer tx.Rollback(ctx) //nolint:errcheck // no-op after Commit

	const insertQ = `
		INSERT INTO refresh_tokens (user_id, token_hash, expires_at)
		VALUES ($1, $2, $3)
		RETURNING id, user_id, token_hash, expires_at, revoked_at, replaced_by, created_at
	`
	created, err := scanRefreshToken(tx.QueryRow(ctx, insertQ, next.UserID, next.TokenHash, next.ExpiresAt))
	if err != nil {
		return RefreshToken{}, err
	}

	const revokeQ = `
		UPDATE refresh_tokens SET revoked_at = now(), replaced_by = $2
		WHERE id = $1 AND revoked_at IS NULL AND expires_at > now()
	`
	tag, err := tx.Exec(ctx, revokeQ, oldID, created.ID)
	if err != nil {
		return RefreshToken{}, err
	}
	if tag.RowsAffected() != 1 {
		return RefreshToken{}, ErrInvalidToken
	}
	if err := tx.Commit(ctx); err != nil {
		return RefreshToken{}, err
	}
	return created, nil
}

func (s *PostgresRefreshTokenStore) RevokeChain(ctx context.Context, id string) error {
	const q = `
		WITH RECURSIVE chain(id) AS (
			SELECT replaced_by FROM refresh_tokens WHERE id = $1 AND replaced_by IS NOT NULL
			UNION
			SELECT r.replaced_by FROM refresh_tokens r JOIN chain c ON r.id = c.id
			WHERE r.replaced_by IS NOT NULL
		)
		UPDATE refresh_tokens SET revoked_at = now()
		WHERE id IN (SELECT id FROM chain) AND revoked_at IS NULL
	`
	_, err := s.pool.Exec(ctx, q, id)
	return err
}

type refreshRowScanner interface {
	Scan(dest ...any) error
}

func scanRefreshToken(row refreshRowScanner) (RefreshToken, error) {
	var rt RefreshToken
	err := row.Scan(&rt.ID, &rt.UserID, &rt.TokenHash, &rt.ExpiresAt, &rt.RevokedAt, &rt.ReplacedBy, &rt.CreatedAt)
	return rt, err
}
