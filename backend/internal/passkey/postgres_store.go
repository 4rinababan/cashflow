package passkey

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/go-webauthn/webauthn/webauthn"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

type PostgresStore struct {
	pool *pgxpool.Pool
}

func NewPostgresStore(pool *pgxpool.Pool) *PostgresStore { return &PostgresStore{pool: pool} }

const credentialCols = `id, user_id, credential_id, data, name, created_at, last_used_at`

func scanCredential(row pgx.Row) (Credential, error) {
	var c Credential
	var data []byte
	err := row.Scan(&c.ID, &c.UserID, &c.CredentialID, &data, &c.Name, &c.CreatedAt, &c.LastUsedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return Credential{}, ErrNotFound
	}
	if err != nil {
		return Credential{}, err
	}
	if err := json.Unmarshal(data, &c.Data); err != nil {
		return Credential{}, err
	}
	return c, nil
}

// isBadUUID reports a malformed id (SQLSTATE 22P02): an unknown row, not a
// server error.
func isBadUUID(err error) bool {
	var pgErr *pgconn.PgError
	return errors.As(err, &pgErr) && pgErr.Code == "22P02"
}

func (s *PostgresStore) ListByUser(ctx context.Context, userID string) ([]Credential, error) {
	rows, err := s.pool.Query(ctx, `SELECT `+credentialCols+` FROM passkey_credentials WHERE user_id = $1 ORDER BY created_at`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Credential
	for rows.Next() {
		c, err := scanCredential(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

func (s *PostgresStore) GetByCredentialID(ctx context.Context, credentialID []byte) (Credential, error) {
	return scanCredential(s.pool.QueryRow(ctx, `SELECT `+credentialCols+` FROM passkey_credentials WHERE credential_id = $1`, credentialID))
}

func (s *PostgresStore) Create(ctx context.Context, c Credential) (Credential, error) {
	data, err := json.Marshal(c.Data)
	if err != nil {
		return Credential{}, err
	}
	out, err := scanCredential(s.pool.QueryRow(ctx, `
		INSERT INTO passkey_credentials (user_id, credential_id, data, name)
		VALUES ($1, $2, $3, $4)
		RETURNING `+credentialCols, c.UserID, c.CredentialID, data, c.Name))
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && pgErr.Code == "23505" {
		return Credential{}, ErrDuplicate
	}
	return out, err
}

func (s *PostgresStore) UpdateAfterLogin(ctx context.Context, id string, data webauthn.Credential, usedAt time.Time) error {
	raw, err := json.Marshal(data)
	if err != nil {
		return err
	}
	tag, err := s.pool.Exec(ctx, `UPDATE passkey_credentials SET data = $2, last_used_at = $3 WHERE id = $1`, id, raw, usedAt)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

func (s *PostgresStore) Delete(ctx context.Context, userID, id string) error {
	tag, err := s.pool.Exec(ctx, `DELETE FROM passkey_credentials WHERE id = $1 AND user_id = $2`, id, userID)
	if isBadUUID(err) {
		return ErrNotFound
	}
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

func (s *PostgresStore) CreateCeremony(ctx context.Context, c Ceremony) (Ceremony, error) {
	data, err := json.Marshal(c.Session)
	if err != nil {
		return Ceremony{}, err
	}
	// Expired ceremonies are swept here rather than by a job: begins are
	// rate limited, so this stays cheap.
	if _, err := s.pool.Exec(ctx, `DELETE FROM passkey_ceremonies WHERE expires_at < now() - interval '1 hour'`); err != nil {
		return Ceremony{}, err
	}
	err = s.pool.QueryRow(ctx, `
		INSERT INTO passkey_ceremonies (user_id, kind, data, expires_at)
		VALUES (NULLIF($1, '')::uuid, $2, $3, $4)
		RETURNING id`, c.UserID, c.Kind, data, c.ExpiresAt).Scan(&c.ID)
	return c, err
}

func (s *PostgresStore) TakeCeremony(ctx context.Context, id, kind string, now time.Time) (Ceremony, error) {
	var (
		c      Ceremony
		userID *string
		data   []byte
	)
	err := s.pool.QueryRow(ctx, `
		DELETE FROM passkey_ceremonies
		WHERE id = $1 AND kind = $2 AND expires_at > $3
		RETURNING id, user_id, kind, data, expires_at`, id, kind, now).Scan(&c.ID, &userID, &c.Kind, &data, &c.ExpiresAt)
	if errors.Is(err, pgx.ErrNoRows) || isBadUUID(err) {
		return Ceremony{}, ErrCeremony
	}
	if err != nil {
		return Ceremony{}, err
	}
	if userID != nil {
		c.UserID = *userID
	}
	if err := json.Unmarshal(data, &c.Session); err != nil {
		return Ceremony{}, err
	}
	return c, nil
}
