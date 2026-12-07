// Package passwordreset sets a new password for someone who forgot theirs,
// proving the phone number over WhatsApp the same way signup does: the app
// starts a reset with the number and the new password and gets a 6-digit
// code, the user sends "RESET <code>" from that number to our WhatsApp
// number, the WhatsApp worker marks the reset verified, and the app's next
// poll stores the new password, ends every session and signs in.
//
// Starting a reset answers the same way whether or not the number has an
// account, so the endpoint cannot be used to find registered numbers.
package passwordreset

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/url"
	"regexp"
	"strings"
	"time"

	"catetin-backend/internal/auth"
	"catetin-backend/internal/phoneproof"
	"catetin-backend/internal/users"
)

const (
	// codeTTL is how long the user has to send the code.
	codeTTL = 10 * time.Minute
	// completeTTL is how long a verified reset waits for the app's poll.
	completeTTL = 30 * time.Minute
	// maxAttempts wrong codes from the right number expire the reset.
	maxAttempts = 5
	// maxStartsPerHour per phone number, on top of the per-IP HTTP limit.
	maxStartsPerHour = 3
)

var (
	ErrTooManyAttempts = errors.New("too many password reset attempts for this number, try again later")
	ErrNotFound        = errors.New("password reset not found")
	ErrExpired         = errors.New("password reset expired, start again")
	ErrUnavailable     = errors.New("password reset is not available: the WhatsApp number is not configured")
)

type Status string

const (
	StatusPending   Status = "pending"
	StatusVerified  Status = "verified"
	StatusCompleted Status = "completed"
	StatusExpired   Status = "expired"
)

// Request is one reset in progress. Code and secret are stored only as
// sha256; the new password only as its bcrypt hash.
type Request struct {
	ID              string
	Phone           string
	NewPasswordHash string
	CodeHash        string
	SecretHash      string
	Attempts        int
	Status          Status
	ExpiresAt       time.Time
	VerifiedAt      *time.Time
	CreatedAt       time.Time
}

// Store persists resets. Every state change is a conditional update so a
// racing duplicate (two webhooks, two polls) cannot apply twice.
type Store interface {
	Create(ctx context.Context, r Request) (Request, error)
	CountSince(ctx context.Context, phone string, since time.Time) (int, error)
	// LatestPending returns the newest unexpired pending reset for phone.
	LatestPending(ctx context.Context, phone string, now time.Time) (Request, error)
	// MarkVerified moves a pending, unexpired reset to verified and sets its
	// new expiry; false if it was no longer pending.
	MarkVerified(ctx context.Context, id string, now, expires time.Time) (bool, error)
	// AddAttempt counts a wrong code and expires the reset at max.
	AddAttempt(ctx context.Context, id string, max int) error
	Get(ctx context.Context, id string) (Request, error)
	// Claim moves a verified, unexpired reset to completed exactly once.
	Claim(ctx context.Context, id string, now time.Time) (Request, error)
}

// PhoneLookup is internal/users.Store.
type PhoneLookup interface {
	GetByPhone(ctx context.Context, phone string) (users.User, error)
}

// PasswordResetter is internal/auth.Service: it stores the hash, ends every
// session and starts a new one.
type PasswordResetter interface {
	ResetPassword(ctx context.Context, userID, passwordHash string) (auth.AuthResult, error)
}

type Service struct {
	store     Store
	users     PhoneLookup
	passwords PasswordResetter
	// waNumber is our WhatsApp number in E.164; "" disables resets.
	waNumber string
	now      func() time.Time
}

func NewService(store Store, userLookup PhoneLookup, passwords PasswordResetter, waNumber string, now func() time.Time) *Service {
	if now == nil {
		now = time.Now
	}
	return &Service{store: store, users: userLookup, passwords: passwords, waNumber: waNumber, now: now}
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

// Start begins a reset for phone. It does not look the number up: an unknown
// number gets a reset that can never complete, answered exactly like a real
// one.
func (s *Service) Start(ctx context.Context, rawPhone, newPassword string) (Started, error) {
	if s.waNumber == "" {
		return Started{}, ErrUnavailable
	}
	phone, err := users.NormalizePhone(rawPhone)
	if err != nil {
		return Started{}, err
	}
	passwordHash, err := auth.HashNewPassword(newPassword)
	if err != nil {
		return Started{}, err
	}
	now := s.now()
	recent, err := s.store.CountSince(ctx, phone, now.Add(-time.Hour))
	if err != nil {
		return Started{}, fmt.Errorf("count recent password resets: %w", err)
	}
	if recent >= maxStartsPerHour {
		return Started{}, ErrTooManyAttempts
	}

	code, err := phoneproof.NewCode()
	if err != nil {
		return Started{}, err
	}
	secret, err := phoneproof.NewSecret()
	if err != nil {
		return Started{}, err
	}
	created, err := s.store.Create(ctx, Request{
		Phone: phone, NewPasswordHash: passwordHash,
		CodeHash: phoneproof.CodeHash(phone, code), SecretHash: phoneproof.HashHex(secret),
		Status: StatusPending, ExpiresAt: now.Add(codeTTL),
	})
	if err != nil {
		return Started{}, fmt.Errorf("store password reset: %w", err)
	}
	return Started{
		ID: created.ID, Secret: secret, Code: code, ExpiresAt: created.ExpiresAt,
		WALink: "https://wa.me/" + strings.TrimPrefix(s.waNumber, "+") + "?text=" + url.QueryEscape("RESET "+code),
	}, nil
}

// codeRe matches the reset message: RESET and the 6-digit code.
var codeRe = regexp.MustCompile(`^(?i)reset\s+(\d{6})$`)

const (
	replyVerified  = "Nomor terverifikasi ✅ Kembali ke aplikasi Catetin, kata sandi baru akan aktif otomatis."
	replyWrongCode = "Kode reset salah. Periksa kode di aplikasi Catetin lalu kirim lagi."
	replyNoReset   = "Tidak ada permintaan ganti kata sandi yang aktif untuk nomor ini, atau kodenya sudah kedaluwarsa. Mulai dari menu Lupa kata sandi di aplikasi Catetin."
)

// VerifyFromWhatsApp handles a text from any number, linked or not. handled
// is false when the text is not a reset code. fromPhone must be the sender of
// a signed webhook: that is what proves the number.
func (s *Service) VerifyFromWhatsApp(ctx context.Context, fromPhone, body string) (reply string, handled bool, err error) {
	m := codeRe.FindStringSubmatch(strings.TrimSpace(body))
	if m == nil {
		return "", false, nil
	}
	now := s.now()
	req, err := s.store.LatestPending(ctx, fromPhone, now)
	if errors.Is(err, ErrNotFound) {
		return replyNoReset, true, nil
	}
	if err != nil {
		return "", true, fmt.Errorf("find pending password reset: %w", err)
	}
	if !phoneproof.Equal(phoneproof.CodeHash(fromPhone, m[1]), req.CodeHash) {
		if err := s.store.AddAttempt(ctx, req.ID, maxAttempts); err != nil {
			return "", true, fmt.Errorf("count wrong password reset code: %w", err)
		}
		return replyWrongCode, true, nil
	}
	ok, err := s.store.MarkVerified(ctx, req.ID, now, now.Add(completeTTL))
	if err != nil {
		return "", true, fmt.Errorf("mark password reset verified: %w", err)
	}
	if !ok {
		return replyNoReset, true, nil
	}
	slog.Info("password reset phone verified", "reset_id", req.ID)
	return replyVerified, true, nil
}

// Complete is the app's poll. It returns StatusPending until the number is
// verified, then sets the new password once and returns a new session. An
// unknown id, a wrong secret and a number without an account are all
// ErrNotFound.
func (s *Service) Complete(ctx context.Context, id, secret string) (auth.AuthResult, Status, error) {
	req, err := s.store.Get(ctx, id)
	if err != nil {
		return auth.AuthResult{}, "", err
	}
	if !phoneproof.Equal(phoneproof.HashHex(secret), req.SecretHash) {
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
		return auth.AuthResult{}, "", fmt.Errorf("claim password reset: %w", err)
	}
	u, err := s.users.GetByPhone(ctx, claimed.Phone)
	if errors.Is(err, users.ErrNotFound) {
		// Only the number's owner can get here (they sent the code).
		return auth.AuthResult{}, "", ErrNotFound
	}
	if err != nil {
		return auth.AuthResult{}, "", fmt.Errorf("look up phone: %w", err)
	}
	result, err := s.passwords.ResetPassword(ctx, u.ID, claimed.NewPasswordHash)
	if err != nil {
		return auth.AuthResult{}, "", err
	}
	return result, StatusCompleted, nil
}
