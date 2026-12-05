package whatsapp

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// PostgresUsageStore is the pgx-backed UsageStore (ai_usage,
// whatsapp_unregistered_replies).
type PostgresUsageStore struct{ pool *pgxpool.Pool }

func NewPostgresUsageStore(pool *pgxpool.Pool) *PostgresUsageStore {
	return &PostgresUsageStore{pool: pool}
}

func (s *PostgresUsageStore) Count(ctx context.Context, userID, channel, kind string, since time.Time) (int, error) {
	var n int
	err := s.pool.QueryRow(ctx, `
		SELECT count(*) FROM ai_usage
		WHERE user_id = $1 AND channel = $2 AND kind = $3 AND status = 'ok' AND created_at >= $4`,
		userID, channel, kind, since).Scan(&n)
	return n, err
}

func (s *PostgresUsageStore) Record(ctx context.Context, userID, channel, kind, provider, status string) error {
	_, err := s.pool.Exec(ctx, `
		INSERT INTO ai_usage (user_id, channel, kind, provider, status)
		VALUES ($1, $2, $3, $4, $5)`,
		userID, channel, kind, provider, status)
	return err
}

// ShouldReplyUnregistered is one atomic upsert: a new phone or one last
// answered more than 24 h before now takes the slot (a row is returned);
// otherwise the conflict update matches nothing and no row comes back.
func (s *PostgresUsageStore) ShouldReplyUnregistered(ctx context.Context, phone string, now time.Time) (bool, error) {
	var got string
	err := s.pool.QueryRow(ctx, `
		INSERT INTO whatsapp_unregistered_replies (phone_e164, last_replied_at)
		VALUES ($1, $2::timestamptz)
		ON CONFLICT (phone_e164) DO UPDATE SET last_replied_at = $2::timestamptz
		WHERE whatsapp_unregistered_replies.last_replied_at < $2::timestamptz - interval '24 hours'
		RETURNING phone_e164`, phone, now).Scan(&got)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return true, nil
}
