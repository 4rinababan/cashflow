package ledger

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// txColumns is the shared column list for every query returning a Transaction.
// has_receipt is derived (never stored) and filtered by workspace, so it can
// not leak a photo from another workspace.
const txColumns = `id, workspace_id, created_by_user_id, account_id, category_id, direction, amount_minor, currency, occurred_at, note, source,
		EXISTS (SELECT 1 FROM receipt_photos rp WHERE rp.transaction_id = transactions.id AND rp.workspace_id = transactions.workspace_id) AS has_receipt,
		deleted_at, created_at, updated_at`

// PostgresTransactionStore is the pgx-backed TransactionStore.
type PostgresTransactionStore struct {
	pool *pgxpool.Pool
}

func NewPostgresTransactionStore(pool *pgxpool.Pool) *PostgresTransactionStore {
	return &PostgresTransactionStore{pool: pool}
}

func (s *PostgresTransactionStore) Create(ctx context.Context, t Transaction) (Transaction, error) {
	if t.IdempotencyKey == "" {
		const q = `
			INSERT INTO transactions (workspace_id, created_by_user_id, account_id, category_id, direction, amount_minor, currency, occurred_at, note, source)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10)
			RETURNING ` + txColumns + `
		`
		return scanTransaction(s.pool.QueryRow(ctx, q,
			t.WorkspaceID, t.CreatedByUserID, t.AccountID, t.CategoryID, string(t.Direction), t.AmountMinor, t.Currency, t.OccurredAt, t.Note, string(t.Source)))
	}

	// ON CONFLICT DO NOTHING + fallback SELECT, rather than read-then-insert,
	// so two concurrent replays of the same key can't both insert.
	const insertQ = `
		INSERT INTO transactions (workspace_id, created_by_user_id, account_id, category_id, direction, amount_minor, currency, occurred_at, note, idempotency_key, source)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11)
		ON CONFLICT (workspace_id, idempotency_key) WHERE idempotency_key IS NOT NULL DO NOTHING
		RETURNING ` + txColumns + `
	`
	created, err := scanTransaction(s.pool.QueryRow(ctx, insertQ,
		t.WorkspaceID, t.CreatedByUserID, t.AccountID, t.CategoryID, string(t.Direction), t.AmountMinor, t.Currency, t.OccurredAt, t.Note, t.IdempotencyKey, string(t.Source)))
	if !errors.Is(err, pgx.ErrNoRows) {
		return created, err
	}

	const existingQ = `
		SELECT ` + txColumns + `
		FROM transactions WHERE workspace_id = $1 AND idempotency_key = $2
	`
	return scanTransaction(s.pool.QueryRow(ctx, existingQ, t.WorkspaceID, t.IdempotencyKey))
}

func (s *PostgresTransactionStore) GetByIdempotencyKey(ctx context.Context, workspaceID, key string) (Transaction, error) {
	const q = `
		SELECT ` + txColumns + `
		FROM transactions WHERE workspace_id = $1 AND idempotency_key = $2
	`
	t, err := scanTransaction(s.pool.QueryRow(ctx, q, workspaceID, key))
	if errors.Is(err, pgx.ErrNoRows) {
		return Transaction{}, ErrNotFound
	}
	return t, err
}

func (s *PostgresTransactionStore) GetByID(ctx context.Context, workspaceID, id string) (Transaction, error) {
	const q = `
		SELECT ` + txColumns + `
		FROM transactions WHERE id = $1 AND workspace_id = $2 AND deleted_at IS NULL
	`
	t, err := scanTransaction(s.pool.QueryRow(ctx, q, id, workspaceID))
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return Transaction{}, ErrNotFound
		}
		return Transaction{}, err
	}
	return t, nil
}

// ListByWorkspace builds its WHERE clause from whichever filter fields are
// set. Every value is still passed as a placeholder argument — only the
// placeholder numbers are string-built — so this stays injection-safe.
func (s *PostgresTransactionStore) ListByWorkspace(ctx context.Context, workspaceID string, filter TransactionFilter) ([]Transaction, int, error) {
	where := []string{"workspace_id = $1", "deleted_at IS NULL"}
	args := []any{workspaceID}
	addArg := func(v any) string {
		args = append(args, v)
		return fmt.Sprintf("$%d", len(args))
	}

	if filter.AccountID != "" {
		where = append(where, "account_id = "+addArg(filter.AccountID))
	}
	if filter.CategoryID != "" {
		where = append(where, "category_id = "+addArg(filter.CategoryID))
	}
	if filter.Direction != "" {
		where = append(where, "direction = "+addArg(string(filter.Direction)))
	}
	if filter.From != nil {
		where = append(where, "occurred_at >= "+addArg(*filter.From))
	}
	if filter.To != nil {
		where = append(where, "occurred_at <= "+addArg(*filter.To))
	}
	whereClause := strings.Join(where, " AND ")

	var total int
	if err := s.pool.QueryRow(ctx, "SELECT COUNT(*) FROM transactions WHERE "+whereClause, args...).Scan(&total); err != nil {
		return nil, 0, err
	}

	limitPlaceholder := addArg(filter.Limit)
	offsetPlaceholder := addArg(filter.Offset)
	listQuery := fmt.Sprintf(`
		SELECT `+txColumns+`
		FROM transactions WHERE %s
		ORDER BY occurred_at DESC, created_at DESC
		LIMIT %s OFFSET %s
	`, whereClause, limitPlaceholder, offsetPlaceholder)

	rows, err := s.pool.Query(ctx, listQuery, args...)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()

	var result []Transaction
	for rows.Next() {
		t, err := scanTransaction(rows)
		if err != nil {
			return nil, 0, err
		}
		result = append(result, t)
	}
	if err := rows.Err(); err != nil {
		return nil, 0, err
	}

	return result, total, nil
}

func (s *PostgresTransactionStore) Update(ctx context.Context, t Transaction) (Transaction, error) {
	const q = `
		UPDATE transactions
		SET account_id = $3, category_id = $4, direction = $5, amount_minor = $6, occurred_at = $7, note = $8, updated_at = now()
		WHERE id = $1 AND workspace_id = $2 AND deleted_at IS NULL
		RETURNING ` + txColumns + `
	`
	updated, err := scanTransaction(s.pool.QueryRow(ctx, q,
		t.ID, t.WorkspaceID, t.AccountID, t.CategoryID, string(t.Direction), t.AmountMinor, t.OccurredAt, t.Note))
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return Transaction{}, ErrNotFound
		}
		return Transaction{}, err
	}
	return updated, nil
}

func (s *PostgresTransactionStore) SoftDelete(ctx context.Context, workspaceID, id string) error {
	// One statement, so the soft delete and the photo row removal commit or fail
	// together. Deleting the photo row fires the AFTER DELETE trigger that
	// tombstones the R2 object for the sweep.
	const q = `
		WITH d AS (
			UPDATE transactions SET deleted_at = now()
			WHERE id = $1 AND workspace_id = $2 AND deleted_at IS NULL
			RETURNING id
		), p AS (
			DELETE FROM receipt_photos
			WHERE workspace_id = $2 AND transaction_id IN (SELECT id FROM d)
		)
		SELECT count(*) FROM d
	`
	var n int
	if err := s.pool.QueryRow(ctx, q, id, workspaceID).Scan(&n); err != nil {
		return err
	}
	if n == 0 {
		return ErrNotFound
	}
	return nil
}

func scanTransaction(row rowScanner) (Transaction, error) {
	var t Transaction
	var direction, source string
	err := row.Scan(&t.ID, &t.WorkspaceID, &t.CreatedByUserID, &t.AccountID, &t.CategoryID, &direction, &t.AmountMinor,
		&t.Currency, &t.OccurredAt, &t.Note, &source, &t.HasReceipt, &t.DeletedAt, &t.CreatedAt, &t.UpdatedAt)
	t.Direction = Direction(direction)
	t.Source = Source(source)
	return t, err
}
