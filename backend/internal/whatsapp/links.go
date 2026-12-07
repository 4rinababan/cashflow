package whatsapp

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"strings"
	"time"

	"catetin-backend/internal/ledger"
	"catetin-backend/internal/users"
	"catetin-backend/internal/workspaces"
)

type LinkStatus string

const (
	StatusPending     LinkStatus = "pending"
	StatusActive      LinkStatus = "active"
	StatusDeactivated LinkStatus = "deactivated"
)

// pendingTTL is how long a registered number may wait for its DAFTAR.
const pendingTTL = 24 * time.Hour

var (
	ErrNotFound           = errors.New("whatsapp link not found")
	ErrPhoneTaken         = errors.New("phone number already linked")
	ErrPendingExpired     = errors.New("pending registration expired")
	ErrUserNotFound       = errors.New("user not found")
	ErrNotWorkspaceMember = errors.New("user is not a member of the workspace")
	ErrInvalidAccount     = errors.New("account not usable in this workspace")
	ErrLinkNotPending     = errors.New("link is not pending")
	ErrLinkStateChanged   = errors.New("link state changed concurrently")
)

// Link ties one WhatsApp number to a user, workspace and default account.
// A pending link becomes active when its own number sends DAFTAR before
// VerifyExpiresAt. VerifyCodeHash holds a random per-registration token hash
// that no one ever receives: it is only the compare-and-set guard for
// Activate/ReplaceCode, so a renew or deactivate racing a DAFTAR wins
// cleanly. It never leaves the service (every returned Link has it cleared).
type Link struct {
	ID, PhoneE164, UserID, WorkspaceID, DefaultAccountID string
	Status                                               LinkStatus
	VerifyCodeHash                                       string
	VerifyExpiresAt                                      *time.Time
	VerifyAttempts                                       int
	CreatedAt                                            time.Time
}

type LinkStore interface {
	// Create inserts l; a second live (pending or active) link for the same
	// phone returns ErrPhoneTaken.
	Create(ctx context.Context, l Link) (Link, error)
	// FindOpenByPhone returns the pending or active link, else ErrNotFound.
	FindOpenByPhone(ctx context.Context, phone string) (Link, error)
	Get(ctx context.Context, id string) (Link, error)
	List(ctx context.Context) ([]Link, error)
	// Activate is a compare-and-set: pending + stored hash == expectedHash becomes
	// active with hash and expiry cleared. No match returns ErrLinkStateChanged.
	Activate(ctx context.Context, id, expectedHash string) error
	// ReplaceCode sets a new token hash/expiry, only while the link is
	// pending (else ErrLinkStateChanged).
	ReplaceCode(ctx context.Context, id, hash string, expires time.Time) error
	// Deactivate moves a pending or active link to deactivated (else
	// ErrLinkStateChanged).
	Deactivate(ctx context.Context, id string) error
}

type UserLookup interface {
	GetByEmail(ctx context.Context, email string) (users.User, error)
	GetByPhone(ctx context.Context, phone string) (users.User, error)
	GetByID(ctx context.Context, id string) (users.User, error)
}

type MembershipChecker interface {
	RequireMembership(ctx context.Context, workspaceID, userID string) (workspaces.Member, error)
}

type AccountLookup interface {
	GetAccount(ctx context.Context, workspaceID, id string) (ledger.AccountBalance, error)
}

type LinkService struct {
	links    LinkStore
	users    UserLookup
	members  MembershipChecker
	accounts AccountLookup
	now      func() time.Time
}

func NewLinkService(links LinkStore, users UserLookup, members MembershipChecker, accounts AccountLookup, now func() time.Time) *LinkService {
	return &LinkService{links: links, users: users, members: members, accounts: accounts, now: now}
}

// FindUser resolves an admin-typed identifier: text containing "@" is looked
// up as an email, anything else as a phone number. A malformed or unknown
// identifier is ErrUserNotFound.
func FindUser(ctx context.Context, lookup UserLookup, ident string) (users.User, error) {
	var (
		u   users.User
		err error
	)
	if strings.Contains(ident, "@") {
		email, nerr := users.NormalizeEmail(ident)
		if nerr != nil {
			return users.User{}, ErrUserNotFound
		}
		u, err = lookup.GetByEmail(ctx, email)
	} else {
		phone, nerr := NormalizePhone(ident)
		if nerr != nil {
			return users.User{}, ErrUserNotFound
		}
		u, err = lookup.GetByPhone(ctx, phone)
	}
	if errors.Is(err, users.ErrNotFound) {
		return users.User{}, ErrUserNotFound
	}
	return u, err
}

// Register creates a pending link that the number itself activates by
// sending DAFTAR within pendingTTL. Proof of the number is the sender of a
// signed KirimDev webhook; the admin vouches that it belongs to the user,
// named by phone or email (see FindUser).
func (s *LinkService) Register(ctx context.Context, rawPhone, userIdent, workspaceID, defaultAccountID string) (Link, error) {
	phone, err := NormalizePhone(rawPhone)
	if err != nil {
		return Link{}, err
	}
	u, err := FindUser(ctx, s.users, userIdent)
	if err != nil {
		return Link{}, err
	}
	if _, err := s.members.RequireMembership(ctx, workspaceID, u.ID); errors.Is(err, workspaces.ErrNotFound) {
		return Link{}, ErrNotWorkspaceMember
	} else if err != nil {
		return Link{}, err
	}
	acc, err := s.accounts.GetAccount(ctx, workspaceID, defaultAccountID)
	if errors.Is(err, ledger.ErrNotFound) {
		return Link{}, ErrInvalidAccount
	}
	if err != nil {
		return Link{}, err
	}
	if acc.ArchivedAt != nil || acc.WorkspaceID != workspaceID {
		return Link{}, ErrInvalidAccount
	}

	hash, expires, err := s.newToken()
	if err != nil {
		return Link{}, err
	}
	created, err := s.links.Create(ctx, Link{
		PhoneE164: phone, UserID: u.ID, WorkspaceID: workspaceID, DefaultAccountID: defaultAccountID,
		Status: StatusPending, VerifyCodeHash: hash, VerifyExpiresAt: &expires,
	})
	if err != nil {
		return Link{}, err
	}
	return redact(created), nil
}

// CreateActive links phone to a brand-new account's own workspace and
// account, already active. Only for the signup flow, where the number was
// proven by a "DAFTAR <code>" from that same number moments before and the
// caller created the workspace and account itself.
func (s *LinkService) CreateActive(ctx context.Context, phone, userID, workspaceID, defaultAccountID string) (Link, error) {
	p, err := NormalizePhone(phone)
	if err != nil {
		return Link{}, err
	}
	created, err := s.links.Create(ctx, Link{
		PhoneE164: p, UserID: userID, WorkspaceID: workspaceID, DefaultAccountID: defaultAccountID,
		Status: StatusActive,
	})
	if err != nil {
		return Link{}, err
	}
	return redact(created), nil
}

// Renew gives a pending link a fresh pendingTTL window to send DAFTAR.
func (s *LinkService) Renew(ctx context.Context, linkID string) error {
	l, err := s.links.Get(ctx, linkID)
	if err != nil {
		return err
	}
	if l.Status != StatusPending {
		return ErrLinkNotPending
	}
	hash, expires, err := s.newToken()
	if err != nil {
		return err
	}
	if err := s.links.ReplaceCode(ctx, l.ID, hash, expires); errors.Is(err, ErrLinkStateChanged) {
		return ErrLinkNotPending
	} else if err != nil {
		return err
	}
	return nil
}

func (s *LinkService) Deactivate(ctx context.Context, linkID string) error {
	err := s.links.Deactivate(ctx, linkID)
	if !errors.Is(err, ErrLinkStateChanged) {
		return err
	}
	// No live row matched: already deactivated is success, missing is not found.
	l, gerr := s.links.Get(ctx, linkID)
	if gerr != nil {
		return gerr
	}
	if l.Status == StatusDeactivated {
		return nil
	}
	return err
}

// List returns every link with code material removed.
func (s *LinkService) List(ctx context.Context) ([]Link, error) {
	ls, err := s.links.List(ctx)
	for i := range ls {
		ls[i] = redact(ls[i])
	}
	return ls, err
}

// CheckMembership reports whether the link's user is still a member of the
// link's workspace: nil when so, ErrNotWorkspaceMember when not, any other
// error as returned by the membership check.
func (s *LinkService) CheckMembership(ctx context.Context, l Link) error {
	_, err := s.members.RequireMembership(ctx, l.WorkspaceID, l.UserID)
	if errors.Is(err, workspaces.ErrNotFound) {
		return ErrNotWorkspaceMember
	}
	return err
}

// FindOpenByPhone normalizes phone and returns its pending or active link.
func (s *LinkService) FindOpenByPhone(ctx context.Context, phone string) (Link, error) {
	p, err := NormalizePhone(phone)
	if err != nil {
		return Link{}, ErrNotFound
	}
	l, err := s.links.FindOpenByPhone(ctx, p)
	if err != nil {
		return Link{}, err
	}
	return redact(l), nil
}

// Activate handles DAFTAR from phone. Only a pending, unexpired link whose
// user is still a member of its workspace activates; otherwise ErrNotFound
// (no pending link), ErrPendingExpired, or ErrNotWorkspaceMember. A renew or
// deactivation racing this call wins (ErrLinkStateChanged).
func (s *LinkService) Activate(ctx context.Context, phone string) (Link, error) {
	p, err := NormalizePhone(phone)
	if err != nil {
		return Link{}, ErrNotFound
	}
	l, err := s.links.FindOpenByPhone(ctx, p)
	if err != nil {
		return Link{}, err
	}
	if l.Status != StatusPending {
		return Link{}, ErrNotFound
	}
	if l.VerifyExpiresAt == nil || !s.now().Before(*l.VerifyExpiresAt) {
		return Link{}, ErrPendingExpired
	}
	if err := s.CheckMembership(ctx, l); err != nil {
		return Link{}, err
	}
	if err := s.links.Activate(ctx, l.ID, l.VerifyCodeHash); err != nil {
		return Link{}, err
	}
	l.Status = StatusActive
	return redact(l), nil
}

// newToken returns the hash of a fresh random token and the pending expiry.
func (s *LinkService) newToken() (hash string, expires time.Time, err error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", time.Time{}, err
	}
	return hashCode(hex.EncodeToString(b)), s.now().Add(pendingTTL), nil
}

func redact(l Link) Link {
	l.VerifyCodeHash, l.VerifyExpiresAt = "", nil
	return l
}

func hashCode(code string) string {
	sum := sha256.Sum256([]byte(code))
	return hex.EncodeToString(sum[:])
}
