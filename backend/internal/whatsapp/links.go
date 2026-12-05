package whatsapp

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"errors"
	"fmt"
	"html"
	"log/slog"
	"math/big"
	"time"

	"cashflow-backend/internal/ledger"
	"cashflow-backend/internal/mail"
	"cashflow-backend/internal/users"
	"cashflow-backend/internal/workspaces"
)

type LinkStatus string

const (
	StatusPending     LinkStatus = "pending"
	StatusActive      LinkStatus = "active"
	StatusDeactivated LinkStatus = "deactivated"
)

const (
	codeTTL         = 24 * time.Hour
	maxCodeAttempts = 5
)

var (
	ErrNotFound           = errors.New("whatsapp link not found")
	ErrPhoneTaken         = errors.New("phone number already linked")
	ErrCodeInvalid        = errors.New("verification code invalid")
	ErrCodeExpired        = errors.New("verification code expired")
	ErrCodeLocked         = errors.New("verification locked after too many attempts")
	ErrUserNotFound       = errors.New("user not found")
	ErrNotWorkspaceMember = errors.New("user is not a member of the workspace")
	ErrInvalidAccount     = errors.New("account not usable in this workspace")
	ErrLinkNotPending     = errors.New("link is not pending")
	ErrLinkStateChanged   = errors.New("link state changed concurrently")
	ErrMailNotConfigured  = errors.New("mail is not configured")
)

// Link ties one WhatsApp number to a user, workspace and default account.
// VerifyCodeHash is stored for pending links only and never leaves the
// service: every Link the service returns has it cleared.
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
	// ReplaceCode sets a new hash/expiry and resets attempts, only while the
	// link is pending (else ErrLinkStateChanged).
	ReplaceCode(ctx context.Context, id, hash string, expires time.Time) error
	// Deactivate moves a pending or active link to deactivated (else
	// ErrLinkStateChanged).
	Deactivate(ctx context.Context, id string) error
	// RecordAttempt atomically increments verify_attempts of a pending link and
	// returns the row as it is after the increment (ErrNotFound otherwise).
	RecordAttempt(ctx context.Context, id string) (Link, error)
}

type UserLookup interface {
	GetByEmail(ctx context.Context, email string) (users.User, error)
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
	mailer   mail.Mailer
	now      func() time.Time
}

// NewLinkService takes a nil mailer when SMTP is not configured: Register and
// ResendCode then fail with ErrMailNotConfigured before touching any link
// (never a logging mailer: it would leak codes).
func NewLinkService(links LinkStore, users UserLookup, members MembershipChecker, accounts AccountLookup, mailer mail.Mailer, now func() time.Time) *LinkService {
	return &LinkService{links: links, users: users, members: members, accounts: accounts, mailer: mailer, now: now}
}

// Register creates a pending link and emails the code to the user's account
// address. Order: validate, create the row, send the email. If the send
// fails the row is deactivated again so no pending link waits on a code
// nobody received, the phone is free to register again, and the send error
// is returned. (If even that deactivation fails the link stays pending and
// the admin can use ResendCode.) The plaintext code exists only in the email.
func (s *LinkService) Register(ctx context.Context, rawPhone, userEmail, workspaceID, defaultAccountID string) (Link, error) {
	if s.mailer == nil {
		return Link{}, ErrMailNotConfigured
	}
	phone, err := NormalizePhone(rawPhone)
	if err != nil {
		return Link{}, err
	}
	email, err := users.NormalizeEmail(userEmail)
	if err != nil {
		return Link{}, ErrUserNotFound
	}
	u, err := s.users.GetByEmail(ctx, email)
	if errors.Is(err, users.ErrNotFound) {
		return Link{}, ErrUserNotFound
	}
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

	code, hash, expires, err := s.newCode()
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
	if err := s.sendCode(ctx, u, phone, code); err != nil {
		if uerr := s.links.Deactivate(ctx, created.ID); uerr != nil {
			slog.Error("whatsapp: roll back link after email failure failed", "link_id", created.ID, "error", uerr)
		}
		return Link{}, fmt.Errorf("send verification email: %w", err)
	}
	return redact(created), nil
}

// ResendCode issues a fresh code for a pending link: the old code stops
// working and the attempt counter resets. The new hash is stored before the
// email goes out; if the send fails the error is returned and the admin can
// simply resend again.
func (s *LinkService) ResendCode(ctx context.Context, linkID string) error {
	if s.mailer == nil {
		return ErrMailNotConfigured
	}
	l, err := s.links.Get(ctx, linkID)
	if err != nil {
		return err
	}
	if l.Status != StatusPending {
		return ErrLinkNotPending
	}
	u, err := s.users.GetByID(ctx, l.UserID)
	if err != nil {
		return err
	}
	code, hash, expires, err := s.newCode()
	if err != nil {
		return err
	}
	if err := s.links.ReplaceCode(ctx, l.ID, hash, expires); errors.Is(err, ErrLinkStateChanged) {
		return ErrLinkNotPending
	} else if err != nil {
		return err
	}
	return s.sendCode(ctx, u, l.PhoneE164, code)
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

// Verify checks a "DAFTAR <code>" attempt from phone. Only a pending link
// verifies (anything else is ErrNotFound). The attempt is counted atomically
// before the code is compared, so concurrent guesses cannot exceed the limit
// of 5: the fifth wrong code and every later try (even the right code)
// return ErrCodeLocked until ResendCode.
func (s *LinkService) Verify(ctx context.Context, phone, code string) (Link, error) {
	p, err := NormalizePhone(phone)
	if err != nil {
		return Link{}, ErrNotFound
	}
	open, err := s.links.FindOpenByPhone(ctx, p)
	if err != nil {
		return Link{}, err
	}
	if open.Status != StatusPending {
		return Link{}, ErrNotFound
	}
	l, err := s.links.RecordAttempt(ctx, open.ID)
	if err != nil {
		return Link{}, err
	}
	if l.VerifyAttempts > maxCodeAttempts {
		return Link{}, ErrCodeLocked
	}
	if l.VerifyExpiresAt == nil || !s.now().Before(*l.VerifyExpiresAt) {
		return Link{}, ErrCodeExpired
	}
	if subtle.ConstantTimeCompare([]byte(hashCode(code)), []byte(l.VerifyCodeHash)) != 1 {
		if l.VerifyAttempts >= maxCodeAttempts {
			return Link{}, ErrCodeLocked
		}
		return Link{}, ErrCodeInvalid
	}
	if err := s.links.Activate(ctx, l.ID, l.VerifyCodeHash); errors.Is(err, ErrLinkStateChanged) {
		// A resend or deactivation won the race: this code is no longer valid.
		return Link{}, ErrCodeInvalid
	} else if err != nil {
		return Link{}, err
	}
	l.Status = StatusActive
	return redact(l), nil
}

func (s *LinkService) newCode() (code, hash string, expires time.Time, err error) {
	code, err = generateCode()
	if err != nil {
		return "", "", time.Time{}, err
	}
	return code, hashCode(code), s.now().Add(codeTTL), nil
}

func (s *LinkService) sendCode(ctx context.Context, u users.User, phone, code string) error {
	text := fmt.Sprintf("Halo %s, nomor %s akan dihubungkan ke akun Cashflow Anda. Kirim pesan berikut dari WhatsApp nomor tersebut ke nomor Cashflow: DAFTAR %s. Kode berlaku 24 jam. Abaikan email ini jika Anda tidak memintanya.", u.DisplayName, phone, code)
	return s.mailer.Send(ctx, mail.Message{
		To:       u.Email,
		Subject:  "Kode verifikasi WhatsApp Cashflow",
		TextBody: text,
		HTMLBody: "<p>" + html.EscapeString(text) + "</p>",
	})
}

func redact(l Link) Link {
	l.VerifyCodeHash, l.VerifyExpiresAt = "", nil
	return l
}

// generateCode returns a uniform 6-digit code (000000-999999).
func generateCode() (string, error) {
	n, err := rand.Int(rand.Reader, big.NewInt(1_000_000))
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("%06d", n.Int64()), nil
}

func hashCode(code string) string {
	sum := sha256.Sum256([]byte(code))
	return hex.EncodeToString(sum[:])
}
