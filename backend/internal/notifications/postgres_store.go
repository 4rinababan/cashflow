package notifications

import (
	"context"
	"errors"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"catetin-backend/internal/webpush"
)

// PostgresStore is the pgx-backed Store.
type PostgresStore struct {
	pool *pgxpool.Pool
}

func NewPostgresStore(pool *pgxpool.Pool) *PostgresStore { return &PostgresStore{pool: pool} }

// visibleTo is the one rule for which broadcasts a user ($1) sees: sent, not
// expired, and either addressed to them or sent to everyone after they
// joined (a new user is not greeted by old campaigns).
const visibleTo = `
	b.status = 'sent'
	AND (b.expires_at IS NULL OR b.expires_at > now())
	AND (
		(b.audience = 'all' AND b.sent_at >= (SELECT created_at FROM users WHERE id = $1))
		OR EXISTS (SELECT 1 FROM broadcast_recipients r WHERE r.broadcast_id = b.id AND r.user_id = $1)
	)`

const notificationColumns = `
	b.id, b.title, b.body, b.image IS NOT NULL, COALESCE(b.cta_label, ''), COALESCE(b.cta_url, ''), b.sent_at,
	EXISTS (SELECT 1 FROM broadcast_reads x WHERE x.broadcast_id = b.id AND x.user_id = $1)`

func scanNotification(row pgx.Row) (Notification, error) {
	var n Notification
	err := row.Scan(&n.ID, &n.Title, &n.Body, &n.HasImage, &n.CTALabel, &n.CTAURL, &n.SentAt, &n.Read)
	return n, err
}

func (s *PostgresStore) List(ctx context.Context, userID string, limit int) ([]Notification, int, error) {
	rows, err := s.pool.Query(ctx, `SELECT `+notificationColumns+` FROM broadcasts b
		WHERE `+visibleTo+` ORDER BY b.sent_at DESC, b.id LIMIT $2`, userID, limit)
	if err != nil {
		return nil, 0, err
	}
	var list []Notification
	for rows.Next() {
		n, err := scanNotification(rows)
		if err != nil {
			rows.Close()
			return nil, 0, err
		}
		list = append(list, n)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, 0, err
	}
	var unread int
	err = s.pool.QueryRow(ctx, `SELECT count(*) FROM broadcasts b WHERE `+visibleTo+`
		AND NOT EXISTS (SELECT 1 FROM broadcast_reads x WHERE x.broadcast_id = b.id AND x.user_id = $1)`, userID).Scan(&unread)
	return list, unread, err
}

func (s *PostgresStore) Popup(ctx context.Context, userID string) (Notification, error) {
	n, err := scanNotification(s.pool.QueryRow(ctx, `SELECT `+notificationColumns+` FROM broadcasts b
		WHERE `+visibleTo+`
		  AND NOT EXISTS (SELECT 1 FROM broadcast_reads x WHERE x.broadcast_id = b.id AND x.user_id = $1)
		ORDER BY b.sent_at DESC, b.id LIMIT 1`, userID))
	if errors.Is(err, pgx.ErrNoRows) {
		return n, ErrNotFound
	}
	return n, err
}

func (s *PostgresStore) MarkRead(ctx context.Context, userID, id string) error {
	tag, err := s.pool.Exec(ctx, `INSERT INTO broadcast_reads (broadcast_id, user_id)
		SELECT b.id, $1 FROM broadcasts b WHERE b.id = $2 AND `+visibleTo+`
		ON CONFLICT DO NOTHING`, userID, id)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		// Either already read (fine) or not visible (404): tell them apart.
		var ok bool
		if err := s.pool.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM broadcasts b WHERE b.id = $2 AND `+visibleTo+`)`, userID, id).Scan(&ok); err != nil {
			return err
		}
		if !ok {
			return ErrNotFound
		}
	}
	return nil
}

func (s *PostgresStore) MarkAllRead(ctx context.Context, userID string) error {
	_, err := s.pool.Exec(ctx, `INSERT INTO broadcast_reads (broadcast_id, user_id)
		SELECT b.id, $1 FROM broadcasts b WHERE `+visibleTo+`
		ON CONFLICT DO NOTHING`, userID)
	return err
}

func (s *PostgresStore) Image(ctx context.Context, id string) ([]byte, string, error) {
	var data []byte
	var ctype string
	err := s.pool.QueryRow(ctx, `SELECT image, image_type FROM broadcasts
		WHERE id = $1 AND status = 'sent' AND image IS NOT NULL`, id).Scan(&data, &ctype)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, "", ErrNotFound
	}
	return data, ctype, err
}

// SaveSubscription upserts by endpoint: a browser re-subscribing (or a
// different account signing in on the same browser) takes the row over.
func (s *PostgresStore) SaveSubscription(ctx context.Context, userID string, sub webpush.Subscription) error {
	_, err := s.pool.Exec(ctx, `INSERT INTO web_push_subscriptions (user_id, endpoint, p256dh, auth)
		VALUES ($1, $2, $3, $4)
		ON CONFLICT (endpoint) DO UPDATE SET user_id = EXCLUDED.user_id, p256dh = EXCLUDED.p256dh, auth = EXCLUDED.auth`,
		userID, sub.Endpoint, sub.P256dh, sub.Auth)
	return err
}

func (s *PostgresStore) DeleteSubscription(ctx context.Context, userID, endpoint string) error {
	_, err := s.pool.Exec(ctx, `DELETE FROM web_push_subscriptions WHERE user_id = $1 AND endpoint = $2`, userID, endpoint)
	return err
}

func (s *PostgresStore) Subscriptions(ctx context.Context, broadcastID string) ([]webpush.Subscription, error) {
	rows, err := s.pool.Query(ctx, `SELECT w.endpoint, w.p256dh, w.auth
		FROM web_push_subscriptions w
		JOIN broadcasts b ON b.id = $1 AND b.status = 'sent'
		JOIN users u ON u.id = w.user_id
		WHERE (b.audience = 'all' AND b.sent_at >= u.created_at)
		   OR EXISTS (SELECT 1 FROM broadcast_recipients r WHERE r.broadcast_id = b.id AND r.user_id = w.user_id)`, broadcastID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var subs []webpush.Subscription
	for rows.Next() {
		var sub webpush.Subscription
		if err := rows.Scan(&sub.Endpoint, &sub.P256dh, &sub.Auth); err != nil {
			return nil, err
		}
		subs = append(subs, sub)
	}
	return subs, rows.Err()
}

func (s *PostgresStore) DeleteEndpoint(ctx context.Context, endpoint string) error {
	_, err := s.pool.Exec(ctx, `DELETE FROM web_push_subscriptions WHERE endpoint = $1`, endpoint)
	return err
}

func (s *PostgresStore) PushContent(ctx context.Context, broadcastID string) (string, string, bool, error) {
	var title, body string
	var hasImage bool
	err := s.pool.QueryRow(ctx, `SELECT title, body, image IS NOT NULL FROM broadcasts
		WHERE id = $1 AND status = 'sent'`, broadcastID).Scan(&title, &body, &hasImage)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", "", false, ErrNotFound
	}
	return title, body, hasImage, err
}
