package whatsapp

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// maxAttempts is how many times a message is tried before it fails for good.
const maxAttempts = 3

// PostgresInboundStore is the pgx-backed InboundStore.
type PostgresInboundStore struct{ pool *pgxpool.Pool }

func NewPostgresInboundStore(pool *pgxpool.Pool) *PostgresInboundStore {
	return &PostgresInboundStore{pool: pool}
}

func (s *PostgresInboundStore) Enqueue(ctx context.Context, m InboundMessage) (bool, error) {
	const q = `
		INSERT INTO whatsapp_inbound (wamid, from_phone, kind, body, media_ref, media_url, caption, received_at)
		VALUES ($1, $2, $3, NULLIF($4,''), NULLIF($5,''), NULLIF($6,''), NULLIF($7,''), $8)
		ON CONFLICT (wamid) DO NOTHING`
	tag, err := s.pool.Exec(ctx, q, m.WAMID, m.FromPhone, string(m.Kind), m.Body, m.MediaRef, m.MediaURL, m.Caption, m.ReceivedAt)
	if err != nil {
		return false, err
	}
	return tag.RowsAffected() == 1, nil
}

func (s *PostgresInboundStore) ClaimNext(ctx context.Context) (InboundMessage, bool, error) {
	const q = `
		UPDATE whatsapp_inbound SET status='processing', attempts=attempts+1, processed_at=now()
		WHERE id = (
			SELECT i.id FROM whatsapp_inbound i
			WHERE i.status='pending'
			  AND NOT EXISTS (SELECT 1 FROM whatsapp_inbound p WHERE p.from_phone=i.from_phone AND p.status='processing')
			ORDER BY i.received_at FOR UPDATE SKIP LOCKED LIMIT 1)
		RETURNING id, wamid, from_phone, kind, COALESCE(body,''), COALESCE(media_ref,''), COALESCE(media_url,''), COALESCE(caption,''), received_at`
	var m InboundMessage
	var kind string
	err := s.pool.QueryRow(ctx, q).Scan(&m.ID, &m.WAMID, &m.FromPhone, &kind, &m.Body, &m.MediaRef, &m.MediaURL, &m.Caption, &m.ReceivedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return InboundMessage{}, false, nil
	}
	if err != nil {
		return InboundMessage{}, false, err
	}
	m.Kind = Kind(kind)
	return m, true, nil
}

func (s *PostgresInboundStore) MarkDone(ctx context.Context, id string) error {
	const q = `
		UPDATE whatsapp_inbound
		SET status='done', processed_at=now(), body=NULL, media_ref=NULL, media_url=NULL, caption=NULL
		WHERE id = $1`
	_, err := s.pool.Exec(ctx, q, id)
	return err
}

func (s *PostgresInboundStore) MarkFailed(ctx context.Context, id, reason string, retry bool) error {
	const q = `
		UPDATE whatsapp_inbound SET
			last_error = $2,
			processed_at = now(),
			status = CASE WHEN $3 AND attempts < $4 THEN 'pending' ELSE 'failed' END,
			body       = CASE WHEN $3 AND attempts < $4 THEN body       ELSE NULL END,
			media_ref  = CASE WHEN $3 AND attempts < $4 THEN media_ref  ELSE NULL END,
			media_url  = CASE WHEN $3 AND attempts < $4 THEN media_url  ELSE NULL END,
			caption    = CASE WHEN $3 AND attempts < $4 THEN caption    ELSE NULL END
		WHERE id = $1`
	_, err := s.pool.Exec(ctx, q, id, reason, retry, maxAttempts)
	return err
}

func (s *PostgresInboundStore) RequeueStale(ctx context.Context, olderThan time.Time) (int, error) {
	// A row that already used every attempt (it keeps crashing the worker) is
	// failed instead of looping forever.
	const fail = `
		UPDATE whatsapp_inbound
		SET status='failed', last_error='stale after max attempts', body=NULL, media_ref=NULL, media_url=NULL, caption=NULL
		WHERE status='processing' AND processed_at < $1 AND attempts >= $2`
	if _, err := s.pool.Exec(ctx, fail, olderThan, maxAttempts); err != nil {
		return 0, err
	}
	const q = `UPDATE whatsapp_inbound SET status='pending' WHERE status='processing' AND processed_at < $1`
	tag, err := s.pool.Exec(ctx, q, olderThan)
	return int(tag.RowsAffected()), err
}

func (s *PostgresInboundStore) PurgeBefore(ctx context.Context, before time.Time) (int, error) {
	const q = `DELETE FROM whatsapp_inbound WHERE status IN ('done','failed') AND received_at < $1`
	tag, err := s.pool.Exec(ctx, q, before)
	return int(tag.RowsAffected()), err
}
