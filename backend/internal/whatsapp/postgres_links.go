package whatsapp

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

// PostgresLinkStore is the pgx-backed LinkStore.
type PostgresLinkStore struct{ pool *pgxpool.Pool }

func NewPostgresLinkStore(pool *pgxpool.Pool) *PostgresLinkStore {
	return &PostgresLinkStore{pool: pool}
}

const linkCols = `id, phone_e164, user_id, workspace_id, default_account_id, status,
	COALESCE(verify_code_hash, ''), verify_expires_at, verify_attempts, created_at`

func scanLink(row pgx.Row) (Link, error) {
	var l Link
	var status string
	err := row.Scan(&l.ID, &l.PhoneE164, &l.UserID, &l.WorkspaceID, &l.DefaultAccountID, &status,
		&l.VerifyCodeHash, &l.VerifyExpiresAt, &l.VerifyAttempts, &l.CreatedAt)
	l.Status = LinkStatus(status)
	if errors.Is(err, pgx.ErrNoRows) {
		return Link{}, ErrNotFound
	}
	return l, err
}

func (s *PostgresLinkStore) Create(ctx context.Context, l Link) (Link, error) {
	created, err := scanLink(s.pool.QueryRow(ctx, `
		INSERT INTO whatsapp_links (phone_e164, user_id, workspace_id, default_account_id, status, verify_code_hash, verify_expires_at, verify_attempts)
		VALUES ($1, $2, $3, $4, $5, NULLIF($6, ''), $7, $8)
		RETURNING `+linkCols,
		l.PhoneE164, l.UserID, l.WorkspaceID, l.DefaultAccountID, string(l.Status), l.VerifyCodeHash, l.VerifyExpiresAt, l.VerifyAttempts))
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && pgErr.Code == "23505" {
		return Link{}, ErrPhoneTaken
	}
	return created, err
}

func (s *PostgresLinkStore) FindOpenByPhone(ctx context.Context, phone string) (Link, error) {
	return scanLink(s.pool.QueryRow(ctx,
		`SELECT `+linkCols+` FROM whatsapp_links WHERE phone_e164 = $1 AND status IN ('pending', 'active')`, phone))
}

func (s *PostgresLinkStore) Get(ctx context.Context, id string) (Link, error) {
	return scanLink(s.pool.QueryRow(ctx, `SELECT `+linkCols+` FROM whatsapp_links WHERE id = $1`, id))
}

func (s *PostgresLinkStore) List(ctx context.Context) ([]Link, error) {
	rows, err := s.pool.Query(ctx, `SELECT `+linkCols+` FROM whatsapp_links ORDER BY created_at DESC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Link
	for rows.Next() {
		l, err := scanLink(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, l)
	}
	return out, rows.Err()
}

func (s *PostgresLinkStore) Activate(ctx context.Context, id, expectedHash string) error {
	return casResult(s.pool.Exec(ctx, `
		UPDATE whatsapp_links SET status = 'active', verify_code_hash = NULL, verify_expires_at = NULL, activated_at = now()
		WHERE id = $1 AND status = 'pending' AND verify_code_hash = $2`, id, expectedHash))
}

func (s *PostgresLinkStore) ReplaceCode(ctx context.Context, id, hash string, expires time.Time) error {
	return casResult(s.pool.Exec(ctx, `
		UPDATE whatsapp_links SET verify_code_hash = $2, verify_expires_at = $3, verify_attempts = 0
		WHERE id = $1 AND status = 'pending'`, id, hash, expires))
}

func (s *PostgresLinkStore) Deactivate(ctx context.Context, id string) error {
	return casResult(s.pool.Exec(ctx, `
		UPDATE whatsapp_links SET status = 'deactivated', verify_code_hash = NULL, verify_expires_at = NULL, deactivated_at = now()
		WHERE id = $1 AND status IN ('pending', 'active')`, id))
}

func casResult(tag pgconn.CommandTag, err error) error {
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrLinkStateChanged
	}
	return nil
}

func (s *PostgresLinkStore) RecordAttempt(ctx context.Context, id string) (Link, error) {
	return scanLink(s.pool.QueryRow(ctx, `
		UPDATE whatsapp_links SET verify_attempts = verify_attempts + 1
		WHERE id = $1 AND status = 'pending'
		RETURNING `+linkCols, id))
}

var _ LinkStore = (*PostgresLinkStore)(nil)
