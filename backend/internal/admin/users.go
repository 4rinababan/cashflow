package admin

import (
	"context"
	"errors"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
)

// ErrBadQuery is an invalid search term or page number on /admin/users.
var ErrBadQuery = errors.New("invalid query")

// ErrUserNotFound is an unknown or malformed user id on /admin/users/{id}.
var ErrUserNotFound = errors.New("user not found")

const (
	maxSearchRunes = 64
	maxPage        = 1000
	usersPerPage   = 50
)

// UserQuery is a validated /admin/users request.
type UserQuery struct {
	Term string
	Page int
}

// ParseUserQuery validates the raw q and page query parameters: q is trimmed
// and at most maxSearchRunes characters, page is empty (1) or 1..maxPage.
func ParseUserQuery(rawTerm, rawPage string) (UserQuery, error) {
	q := UserQuery{Term: strings.TrimSpace(rawTerm), Page: 1}
	if !utf8.ValidString(q.Term) || utf8.RuneCountInString(q.Term) > maxSearchRunes {
		return UserQuery{}, ErrBadQuery
	}
	if rawPage != "" {
		n, err := strconv.Atoi(rawPage)
		if err != nil || n < 1 || n > maxPage {
			return UserQuery{}, ErrBadQuery
		}
		q.Page = n
	}
	return q, nil
}

// likePattern turns a search term into an ILIKE "contains" pattern with the
// wildcard characters escaped, so a term is always matched literally.
func likePattern(term string) string {
	r := strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`)
	return "%" + r.Replace(term) + "%"
}

// phonePattern also lets an operator type a local number ("0812 ...") and
// still match the stored E.164 form ("+62812...").
func phonePattern(term string) string {
	digits := strings.NewReplacer(" ", "", "-", "", ".", "").Replace(term)
	if strings.HasPrefix(digits, "0") {
		digits = "+62" + digits[1:]
	}
	return likePattern(digits)
}

// maskPhone hides the middle of a phone number for list views:
// "+6281200000000" becomes "+62812****0000".
func maskPhone(p string) string {
	if len(p) <= 10 {
		if len(p) <= 3 {
			return "****"
		}
		return p[:3] + "****"
	}
	return p[:6] + "****" + p[len(p)-4:]
}

var uuidPattern = regexp.MustCompile(`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`)

// UserRow is one line of /admin/users.
type UserRow struct {
	ID           string
	Name         string
	Phone        string
	Email        string
	CreatedAt    time.Time
	LastActive   *time.Time
	Transactions int
	Workspaces   int
	AICalls30d   int
	WhatsApp     bool
	Passkeys     int
}

// MaskedPhone is the phone as the list shows it.
func (u UserRow) MaskedPhone() string { return maskPhone(u.Phone) }

// UserPage is one page of the user list.
type UserPage struct {
	Query   UserQuery
	Users   []UserRow
	HasNext bool
}

// userColumns is the per-user summary shared by the list and the detail page.
// "Last active" is the latest of a transaction, an AI call and a sign-in or
// token refresh (every refresh writes a new refresh_tokens row).
const userColumns = `
	u.id, u.display_name, u.phone_e164, COALESCE(u.email, ''), u.created_at,
	GREATEST(
		(SELECT max(t.created_at) FROM transactions t WHERE t.created_by_user_id = u.id),
		(SELECT max(a.created_at) FROM ai_usage a WHERE a.user_id = u.id),
		(SELECT max(r.created_at) FROM refresh_tokens r WHERE r.user_id = u.id)),
	(SELECT count(*) FROM transactions t WHERE t.created_by_user_id = u.id),
	(SELECT count(*) FROM workspace_members m WHERE m.user_id = u.id),
	(SELECT count(*) FROM ai_usage a WHERE a.user_id = u.id AND a.created_at >= now() - interval '30 days'),
	EXISTS (SELECT 1 FROM whatsapp_links l WHERE l.user_id = u.id AND l.status = 'active'),
	(SELECT count(*) FROM passkey_credentials p WHERE p.user_id = u.id)`

func scanUserRow(row pgx.Row) (UserRow, error) {
	var u UserRow
	err := row.Scan(&u.ID, &u.Name, &u.Phone, &u.Email, &u.CreatedAt, &u.LastActive,
		&u.Transactions, &u.Workspaces, &u.AICalls30d, &u.WhatsApp, &u.Passkeys)
	return u, err
}

// ListUsers returns one page of users, newest first, optionally filtered by
// a name, phone or email substring. The term is only ever a bound parameter.
func (s *Service) ListUsers(ctx context.Context, q UserQuery) (UserPage, error) {
	page := UserPage{Query: q}
	rows, err := s.catetin.Query(ctx, `SELECT `+userColumns+`
		FROM users u
		WHERE $1 = ''
		   OR u.display_name ILIKE $2 ESCAPE '\'
		   OR u.email ILIKE $2 ESCAPE '\'
		   OR u.phone_e164 ILIKE $3 ESCAPE '\'
		ORDER BY u.created_at DESC, u.id
		LIMIT $4 OFFSET $5`,
		q.Term, likePattern(q.Term), phonePattern(q.Term), usersPerPage+1, (q.Page-1)*usersPerPage)
	if err != nil {
		return page, err
	}
	defer rows.Close()
	for rows.Next() {
		u, err := scanUserRow(rows)
		if err != nil {
			return page, err
		}
		page.Users = append(page.Users, u)
	}
	if err := rows.Err(); err != nil {
		return page, err
	}
	if len(page.Users) > usersPerPage {
		page.Users, page.HasNext = page.Users[:usersPerPage], true
	}
	return page, nil
}

// UserWorkspace is one workspace the user belongs to.
type UserWorkspace struct {
	ID           string
	Name         string
	Role         string
	Members      int
	Transactions int
}

// UserPasskey is one registered passkey (never its key material).
type UserPasskey struct {
	Name       string
	CreatedAt  time.Time
	LastUsedAt *time.Time
}

// UserWhatsAppLink is one WhatsApp number link, any status.
type UserWhatsAppLink struct {
	Phone     string
	Status    string
	CreatedAt time.Time
}

// UserDetail is /admin/users/{id}.
type UserDetail struct {
	UserRow
	ActiveSessions int
	AIApp30d       int
	AIWhatsApp30d  int
	AIFailed30d    int
	WorkspaceList  []UserWorkspace
	PasskeyList    []UserPasskey
	WhatsAppLinks  []UserWhatsAppLink
}

// GetUser returns one user's detail. A malformed or unknown id is
// ErrUserNotFound; the id never reaches SQL unless it is a well-formed UUID.
func (s *Service) GetUser(ctx context.Context, id string) (UserDetail, error) {
	if !uuidPattern.MatchString(id) {
		return UserDetail{}, ErrUserNotFound
	}
	var d UserDetail
	row, err := scanUserRow(s.catetin.QueryRow(ctx, `SELECT `+userColumns+` FROM users u WHERE u.id = $1`, id))
	if errors.Is(err, pgx.ErrNoRows) {
		return d, ErrUserNotFound
	}
	if err != nil {
		return d, err
	}
	d.UserRow = row

	if err := s.catetin.QueryRow(ctx, `
		SELECT
			(SELECT count(*) FROM refresh_tokens WHERE user_id = $1 AND revoked_at IS NULL AND expires_at > now()),
			(SELECT count(*) FROM ai_usage WHERE user_id = $1 AND channel = 'app' AND created_at >= now() - interval '30 days'),
			(SELECT count(*) FROM ai_usage WHERE user_id = $1 AND channel = 'whatsapp' AND created_at >= now() - interval '30 days'),
			(SELECT count(*) FROM ai_usage WHERE user_id = $1 AND status = 'failed' AND created_at >= now() - interval '30 days')`,
		id).Scan(&d.ActiveSessions, &d.AIApp30d, &d.AIWhatsApp30d, &d.AIFailed30d); err != nil {
		return d, err
	}

	rows, err := s.catetin.Query(ctx, `
		SELECT w.id, w.name, m.role,
		       (SELECT count(*) FROM workspace_members m2 WHERE m2.workspace_id = w.id),
		       (SELECT count(*) FROM transactions t WHERE t.workspace_id = w.id)
		FROM workspace_members m
		JOIN workspaces w ON w.id = m.workspace_id
		WHERE m.user_id = $1
		ORDER BY w.created_at, w.id`, id)
	if err != nil {
		return d, err
	}
	for rows.Next() {
		var w UserWorkspace
		if err := rows.Scan(&w.ID, &w.Name, &w.Role, &w.Members, &w.Transactions); err != nil {
			rows.Close()
			return d, err
		}
		d.WorkspaceList = append(d.WorkspaceList, w)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return d, err
	}

	rows, err = s.catetin.Query(ctx, `
		SELECT name, created_at, last_used_at FROM passkey_credentials
		WHERE user_id = $1 ORDER BY created_at`, id)
	if err != nil {
		return d, err
	}
	for rows.Next() {
		var p UserPasskey
		if err := rows.Scan(&p.Name, &p.CreatedAt, &p.LastUsedAt); err != nil {
			rows.Close()
			return d, err
		}
		d.PasskeyList = append(d.PasskeyList, p)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return d, err
	}

	rows, err = s.catetin.Query(ctx, `
		SELECT phone_e164, status, created_at FROM whatsapp_links
		WHERE user_id = $1 ORDER BY created_at DESC`, id)
	if err != nil {
		return d, err
	}
	defer rows.Close()
	for rows.Next() {
		var l UserWhatsAppLink
		if err := rows.Scan(&l.Phone, &l.Status, &l.CreatedAt); err != nil {
			return d, err
		}
		d.WhatsAppLinks = append(d.WhatsAppLinks, l)
	}
	return d, rows.Err()
}
