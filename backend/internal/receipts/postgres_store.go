package receipts

import (
	"context"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// PostgresScanStore is the pgx-backed ScanStore.
type PostgresScanStore struct {
	pool *pgxpool.Pool
}

func NewPostgresScanStore(pool *pgxpool.Pool) *PostgresScanStore {
	return &PostgresScanStore{pool: pool}
}

func (s *PostgresScanStore) CountSince(ctx context.Context, userID string, since time.Time) (int, error) {
	const q = `SELECT COUNT(*) FROM receipt_scans WHERE user_id = $1 AND created_at >= $2`
	var count int
	err := s.pool.QueryRow(ctx, q, userID, since).Scan(&count)
	return count, err
}

// Record writes the receipt_scans row (the daily limit) and the matching
// ai_usage row (channel 'app', kind 'photo'; the admin dashboard's AI page)
// in one transaction, so the two never disagree.
func (s *PostgresScanStore) Record(ctx context.Context, r ScanRecord) error {
	provider := r.Provider
	if provider == "" {
		provider = providerNone
	}
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx,
			`INSERT INTO receipt_scans (user_id, status, error_code) VALUES ($1, $2, NULLIF($3, ''))`,
			r.UserID, string(r.Status), r.ErrorCode); err != nil {
			return err
		}
		_, err := tx.Exec(ctx,
			`INSERT INTO ai_usage (user_id, channel, kind, provider, status) VALUES ($1, 'app', 'photo', $2, $3)`,
			r.UserID, provider, string(r.Status))
		return err
	})
}
