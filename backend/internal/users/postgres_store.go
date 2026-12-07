package users

import (
	"context"
	"errors"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

const uniqueViolationCode = "23505"

// PostgresStore is the pgx-backed users.Store.
type PostgresStore struct {
	pool *pgxpool.Pool
}

func NewPostgresStore(pool *pgxpool.Pool) *PostgresStore {
	return &PostgresStore{pool: pool}
}

const userCols = `id, phone_e164, COALESCE(email, ''), password_hash, display_name, created_at, updated_at`

func (s *PostgresStore) Create(ctx context.Context, u User) (User, error) {
	q := `
		INSERT INTO users (phone_e164, email, password_hash, display_name)
		VALUES ($1, NULLIF($2, ''), $3, $4)
		RETURNING ` + userCols
	created, err := scanUser(s.pool.QueryRow(ctx, q, u.Phone, u.Email, u.PasswordHash, u.DisplayName))
	if err != nil {
		var pgErr *pgconn.PgError
		if errors.As(err, &pgErr) && pgErr.Code == uniqueViolationCode {
			if pgErr.ConstraintName == "users_phone_e164_key" {
				return User{}, ErrPhoneTaken
			}
			return User{}, ErrEmailTaken
		}
		return User{}, err
	}
	return created, nil
}

func (s *PostgresStore) GetByEmail(ctx context.Context, email string) (User, error) {
	return s.lookup(ctx, `SELECT `+userCols+` FROM users WHERE email = $1`, email)
}

func (s *PostgresStore) GetByPhone(ctx context.Context, phone string) (User, error) {
	return s.lookup(ctx, `SELECT `+userCols+` FROM users WHERE phone_e164 = $1`, phone)
}

func (s *PostgresStore) GetByID(ctx context.Context, id string) (User, error) {
	return s.lookup(ctx, `SELECT `+userCols+` FROM users WHERE id = $1`, id)
}

func (s *PostgresStore) Delete(ctx context.Context, id string) error {
	tag, err := s.pool.Exec(ctx, `DELETE FROM users WHERE id = $1`, id)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

func (s *PostgresStore) SetPassword(ctx context.Context, id, passwordHash string) error {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx) //nolint:errcheck // no-op after Commit

	tag, err := tx.Exec(ctx, `UPDATE users SET password_hash = $2, updated_at = now() WHERE id = $1`, id, passwordHash)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	if _, err := tx.Exec(ctx,
		`UPDATE refresh_tokens SET revoked_at = now() WHERE user_id = $1 AND revoked_at IS NULL`, id); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

func (s *PostgresStore) lookup(ctx context.Context, query string, arg any) (User, error) {
	u, err := scanUser(s.pool.QueryRow(ctx, query, arg))
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return User{}, ErrNotFound
		}
		return User{}, err
	}
	return u, nil
}

type rowScanner interface {
	Scan(dest ...any) error
}

func scanUser(row rowScanner) (User, error) {
	var u User
	err := row.Scan(&u.ID, &u.Phone, &u.Email, &u.PasswordHash, &u.DisplayName, &u.CreatedAt, &u.UpdatedAt)
	return u, err
}
