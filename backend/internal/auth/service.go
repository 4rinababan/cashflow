// Package auth handles registration, login, token issuance/verification, and
// session (refresh token) lifecycle. It depends on users.Store but owns
// everything password- and token-shaped; users knows nothing about this package.
package auth

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"catetin-backend/internal/users"
)

// AuthResult is returned by every operation that starts or continues a
// session: a fresh access token, its expiry, a fresh (rotated) refresh token,
// and the user it belongs to.
type AuthResult struct {
	User            users.User
	AccessToken     string
	AccessExpiresAt time.Time
	RefreshToken    string
}

// Service orchestrates users.Store + password hashing + token issuance. It
// is the only thing HTTP handlers talk to.
type Service struct {
	users               users.Store
	refresh             RefreshTokenStore
	tokens              *TokenIssuer
	afterRegister       func(ctx context.Context, u users.User)
	beforeDeleteAccount func(ctx context.Context, userID string) error
}

func NewService(userStore users.Store, refreshStore RefreshTokenStore, tokens *TokenIssuer) *Service {
	return &Service{users: userStore, refresh: refreshStore, tokens: tokens}
}

// SetAfterRegister installs a hook run once a new account exists, before its
// first session is issued (main.go: personal workspace, default categories
// and account, and the verified WhatsApp number). Auth deliberately does not
// import the workspaces/ledger/whatsapp packages itself. A hook error is not
// fatal to registration; the hook itself decides how to handle/log it.
func (s *Service) SetAfterRegister(fn func(ctx context.Context, u users.User)) {
	s.afterRegister = fn
}

// NewAccount is a verified signup ready to become a user: the phone has been
// proven (internal/signup), and the password was checked and hashed with
// HashNewPassword when the signup started.
type NewAccount struct {
	Phone        string
	Email        string // optional
	PasswordHash string
	DisplayName  string
}

// HashNewPassword enforces the password rules and returns the hash to store.
// Signup calls it before the phone is verified, so the plain password is
// never kept anywhere.
func HashNewPassword(password string) (string, error) {
	if err := ValidatePassword(password); err != nil {
		return "", err
	}
	return HashPassword(password)
}

// CreateAccount creates the user and signs them in. It is the only way an
// account comes into existence; there is no unverified self-registration.
func (s *Service) CreateAccount(ctx context.Context, a NewAccount) (AuthResult, error) {
	phone, err := users.NormalizePhone(a.Phone)
	if err != nil {
		return AuthResult{}, err
	}
	email := ""
	if strings.TrimSpace(a.Email) != "" {
		if email, err = users.NormalizeEmail(a.Email); err != nil {
			return AuthResult{}, err
		}
	}
	name := strings.TrimSpace(a.DisplayName)
	if name == "" {
		return AuthResult{}, ErrDisplayNameRequired
	}
	if a.PasswordHash == "" {
		return AuthResult{}, fmt.Errorf("create account: missing password hash")
	}

	created, err := s.users.Create(ctx, users.User{
		Phone:        phone,
		Email:        email,
		PasswordHash: a.PasswordHash,
		DisplayName:  name,
	})
	if err != nil {
		return AuthResult{}, err // may be users.ErrPhoneTaken / ErrEmailTaken
	}

	if s.afterRegister != nil {
		s.afterRegister(ctx, created)
	}

	return s.issueSession(ctx, created)
}

// Login verifies credentials and starts a new session. identifier is the
// phone number or, if the account has one, the email. On any failure it
// returns ErrInvalidCredentials — never "no such user" vs "wrong password",
// so a login attempt can't be used to enumerate registered accounts.
func (s *Service) Login(ctx context.Context, identifier, password string) (AuthResult, error) {
	u, err := s.lookupLogin(ctx, identifier)
	if err != nil {
		// Same cost as a real check, so timing does not reveal a miss.
		VerifyPassword(dummyPasswordHash, password)
		return AuthResult{}, ErrInvalidCredentials
	}

	if !VerifyPassword(u.PasswordHash, password) {
		return AuthResult{}, ErrInvalidCredentials
	}

	return s.issueSession(ctx, u)
}

func (s *Service) lookupLogin(ctx context.Context, identifier string) (users.User, error) {
	if phone, err := users.NormalizePhone(identifier); err == nil {
		return s.users.GetByPhone(ctx, phone)
	}
	email, err := users.NormalizeEmail(identifier)
	if err != nil {
		return users.User{}, err
	}
	return s.users.GetByEmail(ctx, email)
}

// IssueSessionFor starts a session for an already-authenticated user (a
// passkey login verified by internal/passkey).
func (s *Service) IssueSessionFor(ctx context.Context, userID string) (AuthResult, error) {
	u, err := s.users.GetByID(ctx, userID)
	if err != nil {
		return AuthResult{}, ErrInvalidCredentials
	}
	return s.issueSession(ctx, u)
}

// Refresh rotates a refresh token: the presented one is revoked (pointing at
// its replacement) and a new access + refresh pair is issued. A reused,
// expired, or unknown token is rejected — this also means a stolen-and-later
// refreshed token invalidates itself for the legitimate holder, which is a
// visible signal something is wrong, not a silent security hole.
//
// Presenting a token that was already rotated (or losing a concurrent
// rotation of it) means two parties hold it, so every token issued from it is
// revoked too: the thief's chain dies with the legitimate one.
func (s *Service) Refresh(ctx context.Context, rawRefreshToken string) (AuthResult, error) {
	existing, err := s.refresh.GetByHash(ctx, HashToken(rawRefreshToken))
	if err != nil {
		return AuthResult{}, ErrInvalidToken
	}
	if existing.RevokedAt != nil && existing.ReplacedBy != nil {
		return AuthResult{}, s.revokeReusedChain(ctx, existing.ID)
	}
	if !existing.isUsable(time.Now()) {
		return AuthResult{}, ErrInvalidToken
	}

	u, err := s.users.GetByID(ctx, existing.UserID)
	if err != nil {
		return AuthResult{}, ErrInvalidToken
	}

	access, expiresAt, err := s.tokens.IssueAccessToken(u.ID)
	if err != nil {
		return AuthResult{}, err
	}
	rawRefresh, hash, err := NewRefreshToken()
	if err != nil {
		return AuthResult{}, err
	}
	_, err = s.refresh.Rotate(ctx, existing.ID, RefreshToken{
		UserID:    u.ID,
		TokenHash: hash,
		ExpiresAt: time.Now().Add(RefreshTokenTTL),
	})
	if errors.Is(err, ErrInvalidToken) {
		return AuthResult{}, s.revokeReusedChain(ctx, existing.ID)
	}
	if err != nil {
		return AuthResult{}, err
	}

	return AuthResult{User: u, AccessToken: access, AccessExpiresAt: expiresAt, RefreshToken: rawRefresh}, nil
}

// revokeReusedChain revokes the tokens issued from id and returns the error
// Refresh reports: ErrInvalidToken, or the store error if revoking failed
// (fail closed: a 500 rather than a silent "invalid" with the chain alive).
func (s *Service) revokeReusedChain(ctx context.Context, id string) error {
	if err := s.refresh.RevokeChain(ctx, id); err != nil {
		return fmt.Errorf("revoke reused refresh token chain: %w", err)
	}
	slog.Warn("refresh token reuse detected; descendant tokens revoked", "refresh_token_id", id)
	return ErrInvalidToken
}

// Logout revokes the presented refresh token. Idempotent: an unknown or
// already-revoked token is not an error — logging out twice must not fail.
func (s *Service) Logout(ctx context.Context, rawRefreshToken string) error {
	existing, err := s.refresh.GetByHash(ctx, HashToken(rawRefreshToken))
	if err != nil {
		return nil
	}
	if existing.RevokedAt != nil {
		return nil
	}
	return s.refresh.Revoke(ctx, existing.ID, nil)
}

// ChangePassword replaces the signed-in user's password after checking the
// current one. Every session of the user ends (users.Store.SetPassword) and
// the caller gets a fresh one, so the device that changed it stays signed in.
// A wrong current password is ErrInvalidCredentials.
func (s *Service) ChangePassword(ctx context.Context, userID, currentPassword, newPassword string) (AuthResult, error) {
	u, err := s.users.GetByID(ctx, userID)
	if err != nil {
		return AuthResult{}, err
	}
	if !VerifyPassword(u.PasswordHash, currentPassword) {
		return AuthResult{}, ErrInvalidCredentials
	}
	hash, err := HashNewPassword(newPassword)
	if err != nil {
		return AuthResult{}, err
	}
	return s.ResetPassword(ctx, u.ID, hash)
}

// ResetPassword stores passwordHash (from HashNewPassword) for userID, ends
// every session of the user and starts a new one. internal/passwordreset
// calls it once the phone has been proven over WhatsApp.
func (s *Service) ResetPassword(ctx context.Context, userID, passwordHash string) (AuthResult, error) {
	if passwordHash == "" {
		return AuthResult{}, fmt.Errorf("reset password: missing password hash")
	}
	if err := s.users.SetPassword(ctx, userID, passwordHash); err != nil {
		return AuthResult{}, fmt.Errorf("set password: %w", err)
	}
	u, err := s.users.GetByID(ctx, userID)
	if err != nil {
		return AuthResult{}, err
	}
	slog.Info("password changed; all sessions revoked", "user_id", userID)
	return s.issueSession(ctx, u)
}

// CurrentUser looks up the user behind an already-verified access token's subject.
func (s *Service) CurrentUser(ctx context.Context, userID string) (users.User, error) {
	return s.users.GetByID(ctx, userID)
}

// SetBeforeDeleteAccount installs a hook run just before a user's row is
// permanently deleted (Phase 9: cleaning up any workspace they solely own —
// see internal/workspaces.Service.RemoveUserFromAllWorkspaces, wired from
// cmd/api/main.go). Unlike SetAfterRegister, a failing hook aborts the
// deletion — cleanup must succeed before the user row (and everything a
// solely-owned workspace's ON DELETE CASCADE hangs off it) is allowed to go.
func (s *Service) SetBeforeDeleteAccount(fn func(ctx context.Context, userID string) error) {
	s.beforeDeleteAccount = fn
}

// DeleteAccount permanently deletes userID's user row — and, via each
// table's ON DELETE CASCADE foreign key back to users(id), their refresh
// tokens and receipt-scan audit rows (Phase 8 self-service account
// deletion; see docs/privacy-policy.md §6). Their ledger data (accounts,
// categories, transactions) is handled by the beforeDeleteAccount hook, not
// a direct FK cascade from users: since Phase 9 that data belongs to a
// workspace, not the user directly, so a solely-owned workspace is deleted
// along with them, while a shared workspace survives for its other members.
// There is no undo and this package does not ask for confirmation — the
// caller (the HTTP handler, then the app's own confirmation UI) is
// responsible for making sure the user actually meant it before this is
// called.
//
// The user's already-issued access token(s) are not individually revoked —
// a JWT's signature still verifies fine after this runs, since RequireAuth
// never touches the database. What actually stops a stale token from being
// useful is that every row it could ever have pointed at is now gone: /auth/me
// 404s (the user row itself no longer exists) and every ledger/report/receipt
// call scoped to this user's ID returns empty or 404, exactly as if the user
// had simply never had any data. The token expires for good within 15
// minutes regardless (TokenIssuer.AccessTokenTTL).
func (s *Service) DeleteAccount(ctx context.Context, userID string) error {
	if s.beforeDeleteAccount != nil {
		if err := s.beforeDeleteAccount(ctx, userID); err != nil {
			return fmt.Errorf("clean up before account deletion: %w", err)
		}
	}
	return s.users.Delete(ctx, userID)
}

func (s *Service) issueSession(ctx context.Context, u users.User) (AuthResult, error) {
	result, _, err := s.issueSessionWithID(ctx, u)
	return result, err
}

func (s *Service) issueSessionWithID(ctx context.Context, u users.User) (AuthResult, string, error) {
	access, expiresAt, err := s.tokens.IssueAccessToken(u.ID)
	if err != nil {
		return AuthResult{}, "", err
	}

	rawRefresh, hash, err := NewRefreshToken()
	if err != nil {
		return AuthResult{}, "", err
	}

	stored, err := s.refresh.Create(ctx, RefreshToken{
		UserID:    u.ID,
		TokenHash: hash,
		ExpiresAt: time.Now().Add(RefreshTokenTTL),
	})
	if err != nil {
		return AuthResult{}, "", err
	}

	return AuthResult{
		User:            u,
		AccessToken:     access,
		AccessExpiresAt: expiresAt,
		RefreshToken:    rawRefresh,
	}, stored.ID, nil
}
