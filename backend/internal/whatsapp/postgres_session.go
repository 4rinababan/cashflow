package whatsapp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// PostgresSessionStore is the pgx-backed SessionStore (whatsapp_sessions).
type PostgresSessionStore struct{ pool *pgxpool.Pool }

func NewPostgresSessionStore(pool *pgxpool.Pool) *PostgresSessionStore {
	return &PostgresSessionStore{pool: pool}
}

func (s *PostgresSessionStore) Load(ctx context.Context, linkID string) (Session, error) {
	var history, pending, lastIDs []byte
	sess := Session{LinkID: linkID}
	err := s.pool.QueryRow(ctx, `
		SELECT history, pending, last_tx_ids, last_tx_at, expires_at
		FROM whatsapp_sessions WHERE link_id = $1`, linkID).
		Scan(&history, &pending, &lastIDs, &sess.LastTxAt, &sess.ExpiresAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return Session{LinkID: linkID}, nil
	}
	if err != nil {
		return Session{}, err
	}
	if err := json.Unmarshal(history, &sess.History); err != nil {
		return Session{}, fmt.Errorf("decode session history: %w", err)
	}
	if err := json.Unmarshal(lastIDs, &sess.LastTxIDs); err != nil {
		return Session{}, fmt.Errorf("decode session last_tx_ids: %w", err)
	}
	if len(pending) > 0 && string(pending) != "null" {
		var p Pending
		if err := json.Unmarshal(pending, &p); err != nil {
			return Session{}, fmt.Errorf("decode session pending: %w", err)
		}
		sess.Pending = &p
	}
	return sess, nil
}

// Save upserts the whole row in one statement. The worker handles one
// message per phone at a time, so last-writer-wins is safe here.
func (s *PostgresSessionStore) Save(ctx context.Context, sess Session) error {
	history := sess.History
	if history == nil {
		history = []Turn{}
	}
	lastIDs := sess.LastTxIDs
	if lastIDs == nil {
		lastIDs = []string{}
	}
	hb, err := json.Marshal(history)
	if err != nil {
		return err
	}
	lb, err := json.Marshal(lastIDs)
	if err != nil {
		return err
	}
	var pb *string
	if sess.Pending != nil {
		b, err := json.Marshal(sess.Pending)
		if err != nil {
			return err
		}
		str := string(b)
		pb = &str
	}
	var lastAt *time.Time
	if sess.LastTxAt != nil {
		t := sess.LastTxAt.UTC()
		lastAt = &t
	}
	_, err = s.pool.Exec(ctx, `
		INSERT INTO whatsapp_sessions (link_id, history, pending, last_tx_ids, last_tx_at, updated_at, expires_at)
		VALUES ($1, $2::jsonb, $3::jsonb, $4::jsonb, $5, now(), $6)
		ON CONFLICT (link_id) DO UPDATE SET
			history = EXCLUDED.history,
			pending = EXCLUDED.pending,
			last_tx_ids = EXCLUDED.last_tx_ids,
			last_tx_at = EXCLUDED.last_tx_at,
			updated_at = now(),
			expires_at = EXCLUDED.expires_at`,
		sess.LinkID, string(hb), pb, string(lb), lastAt, sess.ExpiresAt.UTC())
	return err
}

// PurgeExpired deletes every session whose expiry has passed and returns how
// many rows went.
func (s *PostgresSessionStore) PurgeExpired(ctx context.Context) (int, error) {
	tag, err := s.pool.Exec(ctx, `DELETE FROM whatsapp_sessions WHERE expires_at < now()`)
	if err != nil {
		return 0, err
	}
	return int(tag.RowsAffected()), nil
}
