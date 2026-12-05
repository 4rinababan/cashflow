package receiptstore

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

// PostgresStore is the pgx-backed Store.
type PostgresStore struct {
	pool *pgxpool.Pool
}

func NewPostgresStore(pool *pgxpool.Pool) *PostgresStore { return &PostgresStore{pool: pool} }

const photoColumns = `id, workspace_id, transaction_id, object_key, content_type, size_bytes, source, created_by_user_id, created_at`

func scanPhoto(row pgx.Row) (Photo, error) {
	var p Photo
	var size int64
	err := row.Scan(&p.ID, &p.WorkspaceID, &p.TransactionID, &p.ObjectKey, &p.ContentType, &size, &p.Source, &p.CreatedByUserID, &p.CreatedAt)
	p.SizeBytes = int(size)
	return p, err
}

func mapErr(err error) error {
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrNotFound
	}
	return err
}

func (s *PostgresStore) Create(ctx context.Context, p Photo) (Photo, error) {
	const q = `
		INSERT INTO receipt_photos (workspace_id, object_key, content_type, size_bytes, source, created_by_user_id)
		VALUES ($1, $2, $3, $4, $5, $6)
		RETURNING ` + photoColumns
	return scanPhoto(s.pool.QueryRow(ctx, q, p.WorkspaceID, p.ObjectKey, p.ContentType, int64(p.SizeBytes), p.Source, p.CreatedByUserID))
}

func (s *PostgresStore) Get(ctx context.Context, workspaceID, id string) (Photo, error) {
	const q = `SELECT ` + photoColumns + ` FROM receipt_photos WHERE id = $1 AND workspace_id = $2`
	p, err := scanPhoto(s.pool.QueryRow(ctx, q, id, workspaceID))
	if err != nil {
		return Photo{}, mapErr(err)
	}
	return p, nil
}

func (s *PostgresStore) GetByTransaction(ctx context.Context, workspaceID, txID string) (Photo, error) {
	const q = `SELECT ` + photoColumns + ` FROM receipt_photos WHERE transaction_id = $1 AND workspace_id = $2`
	p, err := scanPhoto(s.pool.QueryRow(ctx, q, txID, workspaceID))
	if err != nil {
		return Photo{}, mapErr(err)
	}
	return p, nil
}

// Attach links an unattached photo to a live (not soft-deleted) transaction
// of the same workspace.
func (s *PostgresStore) Attach(ctx context.Context, workspaceID, photoID, txID string) error {
	const q = `
		UPDATE receipt_photos SET transaction_id = $3
		WHERE id = $2 AND workspace_id = $1 AND transaction_id IS NULL
		  AND EXISTS (SELECT 1 FROM transactions WHERE id = $3 AND workspace_id = $1 AND deleted_at IS NULL)`
	tag, err := s.pool.Exec(ctx, q, workspaceID, photoID, txID)
	if err != nil {
		var pgErr *pgconn.PgError
		if errors.As(err, &pgErr) && pgErr.Code == "23505" { // transaction already has a photo
			return ErrAlreadyAttached
		}
		return err
	}
	if tag.RowsAffected() == 1 {
		return nil
	}
	// Zero rows: distinguish "already attached" from "not found" (also covers
	// another workspace's photo or transaction).
	const probe = `SELECT transaction_id IS NOT NULL FROM receipt_photos WHERE id = $1 AND workspace_id = $2`
	var attached bool
	if err := s.pool.QueryRow(ctx, probe, photoID, workspaceID).Scan(&attached); err != nil {
		return mapErr(err)
	}
	if attached {
		return ErrAlreadyAttached
	}
	return ErrNotFound
}

// DeleteUnattachedBefore deletes the rows; the AFTER DELETE trigger records
// their object keys as tombstones.
func (s *PostgresStore) DeleteUnattachedBefore(ctx context.Context, before time.Time) (int, error) {
	tag, err := s.pool.Exec(ctx, `DELETE FROM receipt_photos WHERE transaction_id IS NULL AND created_at < $1`, before)
	if err != nil {
		return 0, err
	}
	return int(tag.RowsAffected()), nil
}

func (s *PostgresStore) TakeTombstones(ctx context.Context, limit int) ([]string, error) {
	rows, err := s.pool.Query(ctx, `SELECT object_key FROM receipt_object_tombstones ORDER BY created_at LIMIT $1`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var keys []string
	for rows.Next() {
		var k string
		if err := rows.Scan(&k); err != nil {
			return nil, err
		}
		keys = append(keys, k)
	}
	return keys, rows.Err()
}

func (s *PostgresStore) DeleteTombstone(ctx context.Context, key string) error {
	_, err := s.pool.Exec(ctx, `DELETE FROM receipt_object_tombstones WHERE object_key = $1`, key)
	return err
}
