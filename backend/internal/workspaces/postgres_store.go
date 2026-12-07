package workspaces

import (
	"context"
	"errors"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

type rowScanner interface {
	Scan(dest ...any) error
}

// ----- workspaces -----

type PostgresWorkspaceStore struct {
	pool *pgxpool.Pool
}

func NewPostgresWorkspaceStore(pool *pgxpool.Pool) *PostgresWorkspaceStore {
	return &PostgresWorkspaceStore{pool: pool}
}

func (s *PostgresWorkspaceStore) Create(ctx context.Context, w Workspace) (Workspace, error) {
	const q = `INSERT INTO workspaces (name) VALUES ($1) RETURNING id, name, created_at`
	return scanWorkspace(s.pool.QueryRow(ctx, q, w.Name))
}

func (s *PostgresWorkspaceStore) GetByID(ctx context.Context, id string) (Workspace, error) {
	const q = `SELECT id, name, created_at FROM workspaces WHERE id = $1`
	w, err := scanWorkspace(s.pool.QueryRow(ctx, q, id))
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return Workspace{}, ErrNotFound
		}
		return Workspace{}, err
	}
	return w, nil
}

func (s *PostgresWorkspaceStore) UpdateName(ctx context.Context, id, name string) (Workspace, error) {
	const q = `UPDATE workspaces SET name = $2 WHERE id = $1 RETURNING id, name, created_at`
	w, err := scanWorkspace(s.pool.QueryRow(ctx, q, id, name))
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return Workspace{}, ErrNotFound
		}
		return Workspace{}, err
	}
	return w, nil
}

func (s *PostgresWorkspaceStore) Delete(ctx context.Context, id string) error {
	_, err := s.pool.Exec(ctx, `DELETE FROM workspaces WHERE id = $1`, id)
	return err
}

func scanWorkspace(row rowScanner) (Workspace, error) {
	var w Workspace
	err := row.Scan(&w.ID, &w.Name, &w.CreatedAt)
	return w, err
}

// ----- members -----

type PostgresMemberStore struct {
	pool *pgxpool.Pool
}

func NewPostgresMemberStore(pool *pgxpool.Pool) *PostgresMemberStore {
	return &PostgresMemberStore{pool: pool}
}

func (s *PostgresMemberStore) Add(ctx context.Context, m Member) error {
	const q = `INSERT INTO workspace_members (workspace_id, user_id, role) VALUES ($1, $2, $3)`
	_, err := s.pool.Exec(ctx, q, m.WorkspaceID, m.UserID, string(m.Role))
	return err
}

func (s *PostgresMemberStore) Remove(ctx context.Context, workspaceID, userID string) error {
	const q = `DELETE FROM workspace_members WHERE workspace_id = $1 AND user_id = $2`
	tag, err := s.pool.Exec(ctx, q, workspaceID, userID)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

func (s *PostgresMemberStore) Get(ctx context.Context, workspaceID, userID string) (Member, error) {
	const q = `SELECT workspace_id, user_id, role, created_at FROM workspace_members WHERE workspace_id = $1 AND user_id = $2`
	m, err := scanMember(s.pool.QueryRow(ctx, q, workspaceID, userID))
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return Member{}, ErrNotFound
		}
		return Member{}, err
	}
	return m, nil
}

func (s *PostgresMemberStore) ListForWorkspace(ctx context.Context, workspaceID string) ([]MemberWithUser, error) {
	const q = `
		SELECT wm.workspace_id, wm.user_id, wm.role, wm.created_at, u.phone_e164, COALESCE(u.email, ''), u.display_name
		FROM workspace_members wm
		JOIN users u ON u.id = wm.user_id
		WHERE wm.workspace_id = $1
		ORDER BY wm.created_at
	`
	rows, err := s.pool.Query(ctx, q, workspaceID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var result []MemberWithUser
	for rows.Next() {
		var mu MemberWithUser
		var role string
		if err := rows.Scan(&mu.WorkspaceID, &mu.UserID, &role, &mu.CreatedAt, &mu.Phone, &mu.Email, &mu.DisplayName); err != nil {
			return nil, err
		}
		mu.Role = Role(role)
		result = append(result, mu)
	}
	return result, rows.Err()
}

func (s *PostgresMemberStore) ListForUser(ctx context.Context, userID string) ([]WorkspaceWithRole, error) {
	const q = `
		SELECT w.id, w.name, w.created_at, wm.role
		FROM workspace_members wm
		JOIN workspaces w ON w.id = wm.workspace_id
		WHERE wm.user_id = $1
		ORDER BY w.created_at
	`
	rows, err := s.pool.Query(ctx, q, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var result []WorkspaceWithRole
	for rows.Next() {
		var wr WorkspaceWithRole
		var role string
		if err := rows.Scan(&wr.ID, &wr.Name, &wr.CreatedAt, &role); err != nil {
			return nil, err
		}
		wr.Role = Role(role)
		result = append(result, wr)
	}
	return result, rows.Err()
}

func scanMember(row rowScanner) (Member, error) {
	var m Member
	var role string
	err := row.Scan(&m.WorkspaceID, &m.UserID, &role, &m.CreatedAt)
	m.Role = Role(role)
	return m, err
}

// ----- invites -----

type PostgresInviteStore struct {
	pool *pgxpool.Pool
}

func NewPostgresInviteStore(pool *pgxpool.Pool) *PostgresInviteStore {
	return &PostgresInviteStore{pool: pool}
}

const inviteCols = `i.id, i.workspace_id, i.phone_e164, i.invited_by, i.expires_at, i.accepted_at, i.created_at`

func (s *PostgresInviteStore) Create(ctx context.Context, i Invite) (Invite, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return Invite{}, err
	}
	defer tx.Rollback(ctx) //nolint:errcheck // no-op after Commit

	// Lock the workspace row so two concurrent invites to one number
	// serialise and the second extends the first instead of duplicating it.
	if _, err := tx.Exec(ctx, `SELECT 1 FROM workspaces WHERE id = $1 FOR UPDATE`, i.WorkspaceID); err != nil {
		return Invite{}, err
	}
	out, err := scanInvite(tx.QueryRow(ctx, `
		UPDATE workspace_invites i SET expires_at = $3
		WHERE i.workspace_id = $1 AND i.phone_e164 = $2 AND i.accepted_at IS NULL AND i.expires_at > now()
		RETURNING `+inviteCols, i.WorkspaceID, i.Phone, i.ExpiresAt))
	if errors.Is(err, pgx.ErrNoRows) {
		out, err = scanInvite(tx.QueryRow(ctx, `
			INSERT INTO workspace_invites AS i (workspace_id, phone_e164, invited_by, expires_at)
			VALUES ($1, $2, $3, $4)
			RETURNING `+inviteCols, i.WorkspaceID, i.Phone, i.InvitedBy, i.ExpiresAt))
	}
	if err != nil {
		return Invite{}, err
	}
	return out, tx.Commit(ctx)
}

func (s *PostgresInviteStore) ListPendingForUser(ctx context.Context, userID string) ([]Invite, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT `+inviteCols+`, w.name
		FROM workspace_invites i
		JOIN users u ON u.phone_e164 = i.phone_e164
		JOIN workspaces w ON w.id = i.workspace_id
		WHERE u.id = $1 AND i.accepted_at IS NULL AND i.expires_at > now()
		ORDER BY i.created_at DESC`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Invite
	for rows.Next() {
		var i Invite
		if err := rows.Scan(&i.ID, &i.WorkspaceID, &i.Phone, &i.InvitedBy, &i.ExpiresAt, &i.AcceptedAt, &i.CreatedAt, &i.WorkspaceName); err != nil {
			return nil, err
		}
		out = append(out, i)
	}
	return out, rows.Err()
}

func (s *PostgresInviteStore) Accept(ctx context.Context, inviteID, userID string) (string, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return "", err
	}
	defer tx.Rollback(ctx) //nolint:errcheck // no-op after Commit

	// The row lock this UPDATE takes serialises concurrent accepts: the loser
	// re-checks accepted_at after the winner commits and matches nothing.
	const claimQ = `
		UPDATE workspace_invites i SET accepted_at = now()
		FROM users u
		WHERE i.id = $1 AND u.id = $2 AND u.phone_e164 = i.phone_e164
		  AND i.accepted_at IS NULL AND i.expires_at > now()
		RETURNING i.workspace_id
	`
	var workspaceID string
	if err := tx.QueryRow(ctx, claimQ, inviteID, userID).Scan(&workspaceID); err != nil {
		var pgErr *pgconn.PgError
		if errors.Is(err, pgx.ErrNoRows) || (errors.As(err, &pgErr) && pgErr.Code == "22P02") {
			return "", ErrInviteInvalid
		}
		return "", err
	}

	const memberQ = `INSERT INTO workspace_members (workspace_id, user_id, role) VALUES ($1, $2, $3)`
	if _, err := tx.Exec(ctx, memberQ, workspaceID, userID, string(RoleMember)); err != nil {
		var pgErr *pgconn.PgError
		if errors.As(err, &pgErr) && pgErr.Code == "23505" {
			return "", ErrAlreadyAMember
		}
		return "", err
	}
	return workspaceID, tx.Commit(ctx)
}

func scanInvite(row rowScanner) (Invite, error) {
	var i Invite
	err := row.Scan(&i.ID, &i.WorkspaceID, &i.Phone, &i.InvitedBy, &i.ExpiresAt, &i.AcceptedAt, &i.CreatedAt)
	return i, err
}
