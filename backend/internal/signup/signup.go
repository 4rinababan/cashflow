// Package signup creates accounts whose phone number is proven over
// WhatsApp: the app starts a signup and gets a 6-digit code, the user sends
// "DAFTAR <code>" from that number to our WhatsApp number (no outbound
// template message needed), the WhatsApp worker marks the signup verified,
// and the app's next poll turns it into an account and a session.
//
// The sender of a signed KirimDev webhook is the proof of the number; the code
// only ties that message to this particular signup.
package signup

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"math/big"
	"net/url"
	"regexp"
	"strings"
	"time"

	"catetin-backend/internal/auth"
	"catetin-backend/internal/users"
)

const (
	// codeTTL is how long the user has to send the code.
	codeTTL = 10 * time.Minute
	// completeTTL is how long a verified signup waits for the app's poll.
	completeTTL = 30 * time.Minute
	// maxAttempts wrong codes from the right number expire the signup.
	maxAttempts = 5
	// maxStartsPerHour per phone number, on top of the per-IP HTTP limit.
	maxStartsPerHour = 3
	maxNameLength    = 100
)

var (
	ErrNameRequired    = errors.New("display name is required")
	ErrNameTooLong     = errors.New("display name is too long")
	ErrTooManyAttempts = errors.New("too many signup attempts for this number, try again later")
	ErrNotFound        = errors.New("signup not found")
	ErrExpired         = errors.New("signup expired, start again")
	ErrUnavailable     = errors.New("signup is not available: the WhatsApp number is not configured")
)

type Status string

const (
	StatusPending   Status = "pending"
	StatusVerified  Status = "verified"
	StatusCompleted Status = "completed"
	StatusExpired   Status = "expired"
)

// Request is one signup in progress. Code and secret are stored only as
// sha256; the password only as its bcrypt hash.
type Request struct {
	ID           string
	Phone        string
	DisplayName  string
	Email        string
	PasswordHash string
	CodeHash     string
	SecretHash   string
	Attempts     int
	Status       Status
	ExpiresAt    time.Time
	VerifiedAt   *time.Time
	CreatedAt    time.Time
}

// Store persists signup requests. Every state change is a conditional update
// so a racing duplicate (two webhooks, two polls) cannot apply twice.
type Store interface {
	Create(ctx context.Context, r Request) (Request, error)
	CountSince(ctx context.Context, phone string, since time.Time) (int, error)
	// LatestPending returns the newest unexpired pending request for phone.
	LatestPending(ctx context.Context, phone string, now time.Time) (Request, error)
	// MarkVerified moves a pending, unexpired request to verified and sets
	// its new expiry; false if it was no longer pending.
	MarkVerified(ctx context.Context, id string, now, expires time.Time) (bool, error)
	// AddAttempt counts a wrong code and expires the request at max.
	AddAttempt(ctx context.Context, id string, max int) error
	Get(ctx context.Context, id string) (Request, error)
	// Claim moves a verified, unexpired request to completed exactly once.
	Claim(ctx context.Context, id string, now time.Time) (Request, error)
}

// AccountCreator is internal/auth.Service.
type AccountCreator interface {
	CreateAccount(ctx context.Context, a auth.NewAccount) (auth.AuthResult, error)
}

// PhoneLookup is internal/users.Store.
type PhoneLookup interface {
	GetByPhone(ctx context.Context, phone string) (users.User, error)
}

type Service struct {
	store    Store
	accounts AccountCreator
	users    PhoneLookup
	// waNumber is our WhatsApp number in E.164; "" disables signup.
	waNumber string
	now      func() time.Time
}

func NewService(store Store, accounts AccountCreator, userLookup PhoneLookup, waNumber string, now func() time.Time) *Service {
	if now == nil {
		now = time.Now
	}
	return &Service{store: store, accounts: accounts, users: userLookup, waNumber: waNumber, now: now}
}

// StartInput is what the user typed in the app.
type StartInput struct {
	Phone       string
	DisplayName string
	Email       string
	Password    string
}

// Started is returned to the app once: the code to send, the wa.me link that
// pre-fills it, and the secret the app polls with.
type Started struct {
	ID        string
	Secret    string
	Code      string
	WALink    string
	ExpiresAt time.Time
}

func (s *Service) Start(ctx context.Context, in StartInput) (Started, error) {
	if s.waNumber == "" {
		return Started{}, ErrUnavailable
	}
	phone, err := users.NormalizePhone(in.Phone)
	if err != nil {
		return Started{}, err
	}
	name := strings.TrimSpace(in.DisplayName)
	switch {
	case name == "":
		return Started{}, ErrNameRequired
	case len([]rune(name)) > maxNameLength:
		return Started{}, ErrNameTooLong
	}
	email := ""
	if strings.TrimSpace(in.Email) != "" {
		if email, err = users.NormalizeEmail(in.Email); err != nil {
			return Started{}, err
		}
	}
	passwordHash, err := auth.HashNewPassword(in.Password)
	if err != nil {
		return Started{}, err
	}

	if _, err := s.users.GetByPhone(ctx, phone); err == nil {
		return Started{}, users.ErrPhoneTaken
	} else if !errors.Is(err, users.ErrNotFound) {
		return Started{}, fmt.Errorf("look up phone: %w", err)
	}
	now := s.now()
	recent, err := s.store.CountSince(ctx, phone, now.Add(-time.Hour))
	if err != nil {
		return Started{}, fmt.Errorf("count recent signups: %w", err)
	}
	if recent >= maxStartsPerHour {
		return Started{}, ErrTooManyAttempts
	}

	code, err := newCode()
	if err != nil {
		return Started{}, err
	}
	secret, err := newSecret()
	if err != nil {
		return Started{}, err
	}
	created, err := s.store.Create(ctx, Request{
		Phone: phone, DisplayName: name, Email: email, PasswordHash: passwordHash,
		CodeHash: codeHash(phone, code), SecretHash: hashHex(secret),
		Status: StatusPending, ExpiresAt: now.Add(codeTTL),
	})
	if err != nil {
		return Started{}, fmt.Errorf("store signup: %w", err)
	}
	return Started{
		ID: created.ID, Secret: secret, Code: code, ExpiresAt: created.ExpiresAt,
		WALink: "https://wa.me/" + strings.TrimPrefix(s.waNumber, "+") + "?text=" + url.QueryEscape("DAFTAR "+code),
	}, nil
}

// codeRe matches the signup message: DAFTAR and the 6-digit code.
var codeRe = regexp.MustCompile(`^(?i)daftar\s+(\d{6})$`)

const (
	replyVerified  = "Nomor terverifikasi ✅ Kembali ke aplikasi Catetin, pendaftaran akan selesai otomatis."
	replyWrongCode = "Kode pendaftaran salah. Periksa kode di aplikasi Catetin lalu kirim lagi."
	replyNoSignup  = "Tidak ada pendaftaran aktif untuk nomor ini, atau kodenya sudah kedaluwarsa. Mulai daftar dari aplikasi Catetin."
)

// VerifyFromWhatsApp handles a text from a number that has no WhatsApp link
// yet. handled is false when the text is not a signup code, so the caller
// answers as for any unknown number. fromPhone must be the sender of a signed
// webhook: that is what proves the number.
func (s *Service) VerifyFromWhatsApp(ctx context.Context, fromPhone, body string) (reply string, handled bool, err error) {
	m := codeRe.FindStringSubmatch(strings.TrimSpace(body))
	if m == nil {
		return "", false, nil
	}
	now := s.now()
	req, err := s.store.LatestPending(ctx, fromPhone, now)
	if errors.Is(err, ErrNotFound) {
		return replyNoSignup, true, nil
	}
	if err != nil {
		return "", true, fmt.Errorf("find pending signup: %w", err)
	}
	if subtle.ConstantTimeCompare([]byte(codeHash(fromPhone, m[1])), []byte(req.CodeHash)) != 1 {
		if err := s.store.AddAttempt(ctx, req.ID, maxAttempts); err != nil {
			return "", true, fmt.Errorf("count wrong signup code: %w", err)
		}
		return replyWrongCode, true, nil
	}
	ok, err := s.store.MarkVerified(ctx, req.ID, now, now.Add(completeTTL))
	if err != nil {
		return "", true, fmt.Errorf("mark signup verified: %w", err)
	}
	if !ok {
		return replyNoSignup, true, nil
	}
	slog.Info("signup phone verified", "signup_id", req.ID)
	return replyVerified, true, nil
}

// Complete is the app's poll. It returns StatusPending until the number is
// verified, then creates the account once and returns its session. An
// unknown id and a wrong secret are the same ErrNotFound.
func (s *Service) Complete(ctx context.Context, id, secret string) (auth.AuthResult, Status, error) {
	req, err := s.store.Get(ctx, id)
	if err != nil {
		return auth.AuthResult{}, "", err
	}
	if subtle.ConstantTimeCompare([]byte(hashHex(secret)), []byte(req.SecretHash)) != 1 {
		return auth.AuthResult{}, "", ErrNotFound
	}
	now := s.now()
	switch {
	case req.Status == StatusCompleted:
		return auth.AuthResult{}, "", ErrNotFound
	case req.Status == StatusExpired || !now.Before(req.ExpiresAt):
		return auth.AuthResult{}, StatusExpired, ErrExpired
	case req.Status == StatusPending:
		return auth.AuthResult{}, StatusPending, nil
	}

	claimed, err := s.store.Claim(ctx, id, now)
	if errors.Is(err, ErrNotFound) {
		return auth.AuthResult{}, "", ErrNotFound // a concurrent poll won
	}
	if err != nil {
		return auth.AuthResult{}, "", fmt.Errorf("claim signup: %w", err)
	}
	result, err := s.accounts.CreateAccount(ctx, auth.NewAccount{
		Phone: claimed.Phone, Email: claimed.Email, PasswordHash: claimed.PasswordHash, DisplayName: claimed.DisplayName,
	})
	if err != nil {
		return auth.AuthResult{}, "", err
	}
	return result, StatusCompleted, nil
}

func newCode() (string, error) {
	n, err := rand.Int(rand.Reader, big.NewInt(1_000_000))
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("%06d", n.Int64()), nil
}

func newSecret() (string, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return hex.EncodeToString(b), nil
}

// codeHash binds the code to the number, so a code is only valid when sent
// from the number it was issued for.
func codeHash(phone, code string) string { return hashHex(phone + ":" + code) }

func hashHex(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])
}
