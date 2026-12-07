// Package passkey lets a signed-in user add WebAuthn passkeys to their
// account and sign in with one later, without typing a phone or password
// (a discoverable credential names the account itself). It owns the
// ceremonies and the stored credentials; issuing the session after a
// verified login is internal/auth's job.
package passkey

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/go-webauthn/webauthn/protocol"
	"github.com/go-webauthn/webauthn/webauthn"

	"catetin-backend/internal/auth"
	"catetin-backend/internal/users"
)

const (
	// ceremonyTTL bounds how long a begun registration or login can be
	// finished; the authenticator prompt itself times out sooner.
	ceremonyTTL = 5 * time.Minute
	// maxPerUser caps stored passkeys so one account cannot grow unbounded.
	maxPerUser = 10
	maxNameLen = 60

	kindRegister = "register"
	kindLogin    = "login"
)

var (
	ErrNotFound        = errors.New("passkey not found")
	ErrCeremony        = errors.New("passkey request expired or unknown, start again")
	ErrInvalidResponse = errors.New("passkey response could not be verified")
	ErrTooMany         = errors.New("too many passkeys on this account, remove one first")
	ErrNameTooLong     = errors.New("passkey name is too long")
	ErrDuplicate       = errors.New("this passkey is already registered")
)

// Credential is one stored passkey. Data is the library's record (public
// key, sign count, flags); CredentialID is its raw id, used to find it at
// login.
type Credential struct {
	ID           string
	UserID       string
	CredentialID []byte
	Data         webauthn.Credential
	Name         string
	CreatedAt    time.Time
	LastUsedAt   *time.Time
}

// Ceremony is the server half of one begun registration or login: the
// challenge and options the response must match. Single use.
type Ceremony struct {
	ID        string
	UserID    string // "" for login: the passkey names the user
	Kind      string
	Session   webauthn.SessionData
	ExpiresAt time.Time
}

// Store persists credentials and ceremonies.
type Store interface {
	ListByUser(ctx context.Context, userID string) ([]Credential, error)
	// GetByCredentialID returns ErrNotFound when no passkey has that raw id.
	GetByCredentialID(ctx context.Context, credentialID []byte) (Credential, error)
	// Create returns ErrDuplicate when the raw id is already stored.
	Create(ctx context.Context, c Credential) (Credential, error)
	// UpdateAfterLogin stores the new sign count/flags and the use time.
	UpdateAfterLogin(ctx context.Context, id string, data webauthn.Credential, usedAt time.Time) error
	// Delete removes userID's passkey id; ErrNotFound when it is not theirs.
	Delete(ctx context.Context, userID, id string) error
	CreateCeremony(ctx context.Context, c Ceremony) (Ceremony, error)
	// TakeCeremony deletes and returns an unexpired ceremony of kind, so it
	// can be used once; otherwise ErrCeremony (also for a malformed id).
	TakeCeremony(ctx context.Context, id, kind string, now time.Time) (Ceremony, error)
}

// UserLookup is internal/users.Store.
type UserLookup interface {
	GetByID(ctx context.Context, id string) (users.User, error)
}

// SessionIssuer is internal/auth.Service.
type SessionIssuer interface {
	IssueSessionFor(ctx context.Context, userID string) (auth.AuthResult, error)
}

// Config is the relying party: RPID is the domain passkeys are bound to
// (catetin.online); Origins are the web origins and Android app origins
// ("android:apk-key-hash:...") allowed to use it.
type Config struct {
	RPID    string
	Origins []string
}

type Service struct {
	wa       *webauthn.WebAuthn
	store    Store
	users    UserLookup
	sessions SessionIssuer
	now      func() time.Time
}

func NewService(cfg Config, store Store, userLookup UserLookup, sessions SessionIssuer, now func() time.Time) (*Service, error) {
	if now == nil {
		now = time.Now
	}
	wa, err := webauthn.New(&webauthn.Config{
		RPID:          cfg.RPID,
		RPDisplayName: "Catetin",
		RPOrigins:     cfg.Origins,
		AuthenticatorSelection: protocol.AuthenticatorSelection{
			ResidentKey:      protocol.ResidentKeyRequirementRequired,
			UserVerification: protocol.VerificationRequired,
		},
		Timeouts: webauthn.TimeoutsConfig{
			Login:        webauthn.TimeoutConfig{Enforce: true, Timeout: ceremonyTTL},
			Registration: webauthn.TimeoutConfig{Enforce: true, Timeout: ceremonyTTL},
		},
	})
	if err != nil {
		return nil, fmt.Errorf("webauthn config: %w", err)
	}
	return &Service{wa: wa, store: store, users: userLookup, sessions: sessions, now: now}, nil
}

// webUser adapts a user and their passkeys to the library. The user handle
// is the account id, so a login maps back to exactly one account.
type webUser struct {
	u     users.User
	creds []webauthn.Credential
}

func (w webUser) WebAuthnID() []byte                         { return []byte(w.u.ID) }
func (w webUser) WebAuthnName() string                       { return w.u.Phone }
func (w webUser) WebAuthnDisplayName() string                { return w.u.DisplayName }
func (w webUser) WebAuthnCredentials() []webauthn.Credential { return w.creds }

func (s *Service) loadUser(ctx context.Context, userID string) (webUser, []Credential, error) {
	u, err := s.users.GetByID(ctx, userID)
	if err != nil {
		return webUser{}, nil, err
	}
	stored, err := s.store.ListByUser(ctx, userID)
	if err != nil {
		return webUser{}, nil, err
	}
	wu := webUser{u: u}
	for _, c := range stored {
		wu.creds = append(wu.creds, c.Data)
	}
	return wu, stored, nil
}

// BeginRegistration starts adding a passkey to userID's account. The
// options go to the platform authenticator as-is.
func (s *Service) BeginRegistration(ctx context.Context, userID string) (string, protocol.PublicKeyCredentialCreationOptions, error) {
	var none protocol.PublicKeyCredentialCreationOptions
	wu, stored, err := s.loadUser(ctx, userID)
	if err != nil {
		return "", none, err
	}
	if len(stored) >= maxPerUser {
		return "", none, ErrTooMany
	}
	creation, session, err := s.wa.BeginRegistration(wu,
		webauthn.WithExclusions(webauthn.Credentials(wu.creds).CredentialDescriptors()),
		webauthn.WithResidentKeyRequirement(protocol.ResidentKeyRequirementRequired),
	)
	if err != nil {
		return "", none, fmt.Errorf("begin registration: %w", err)
	}
	c, err := s.store.CreateCeremony(ctx, Ceremony{UserID: userID, Kind: kindRegister, Session: *session, ExpiresAt: s.now().Add(ceremonyTTL)})
	if err != nil {
		return "", none, err
	}
	return c.ID, creation.Response, nil
}

// FinishRegistration verifies the authenticator's response to the
// ceremony userID began and stores the new passkey under name.
func (s *Service) FinishRegistration(ctx context.Context, userID, ceremonyID, name string, response []byte) (Credential, error) {
	name = strings.TrimSpace(name)
	if utf8.RuneCountInString(name) > maxNameLen {
		return Credential{}, ErrNameTooLong
	}
	cer, err := s.store.TakeCeremony(ctx, ceremonyID, kindRegister, s.now())
	if err != nil {
		return Credential{}, err
	}
	if cer.UserID != userID {
		return Credential{}, ErrCeremony
	}
	wu, stored, err := s.loadUser(ctx, userID)
	if err != nil {
		return Credential{}, err
	}
	if len(stored) >= maxPerUser {
		return Credential{}, ErrTooMany
	}
	parsed, err := protocol.ParseCredentialCreationResponseBytes(response)
	if err != nil {
		return Credential{}, ErrInvalidResponse
	}
	cred, err := s.wa.CreateCredential(wu, cer.Session, parsed)
	if err != nil {
		slog.Info("passkey registration rejected", "user_id", userID, "reason", err.Error())
		return Credential{}, ErrInvalidResponse
	}
	if name == "" {
		name = "Passkey"
	}
	return s.store.Create(ctx, Credential{UserID: userID, CredentialID: cred.ID, Data: *cred, Name: name})
}

// BeginLogin starts a passkey sign-in; no account is named yet.
func (s *Service) BeginLogin(ctx context.Context) (string, protocol.PublicKeyCredentialRequestOptions, error) {
	var none protocol.PublicKeyCredentialRequestOptions
	assertion, session, err := s.wa.BeginDiscoverableLogin(webauthn.WithUserVerification(protocol.VerificationRequired))
	if err != nil {
		return "", none, fmt.Errorf("begin login: %w", err)
	}
	c, err := s.store.CreateCeremony(ctx, Ceremony{Kind: kindLogin, Session: *session, ExpiresAt: s.now().Add(ceremonyTTL)})
	if err != nil {
		return "", none, err
	}
	return c.ID, assertion.Response, nil
}

// FinishLogin verifies the assertion and, when it holds, starts a session
// for the account the passkey belongs to. Every verification failure is
// the same ErrInvalidResponse.
func (s *Service) FinishLogin(ctx context.Context, ceremonyID string, response []byte) (auth.AuthResult, error) {
	cer, err := s.store.TakeCeremony(ctx, ceremonyID, kindLogin, s.now())
	if err != nil {
		return auth.AuthResult{}, err
	}
	parsed, err := protocol.ParseCredentialRequestResponseBytes(response)
	if err != nil {
		return auth.AuthResult{}, ErrInvalidResponse
	}

	var used Credential
	handler := func(rawID, userHandle []byte) (webauthn.User, error) {
		c, err := s.store.GetByCredentialID(ctx, rawID)
		if err != nil {
			return nil, err
		}
		// The user handle the authenticator returns must be the account
		// the credential was registered to. The library checks this too;
		// failing here first keeps it true if that ever changes.
		if c.UserID != string(userHandle) {
			return nil, ErrInvalidResponse
		}
		wu, _, err := s.loadUser(ctx, c.UserID)
		if err != nil {
			return nil, err
		}
		used = c
		return wu, nil
	}
	_, cred, err := s.wa.ValidatePasskeyLogin(handler, cer.Session, parsed)
	if err != nil {
		slog.Info("passkey login rejected", "reason", err.Error())
		return auth.AuthResult{}, ErrInvalidResponse
	}
	if cred.Authenticator.CloneWarning {
		slog.Warn("passkey login rejected: sign counter went backwards (possible cloned authenticator)", "passkey_id", used.ID, "user_id", used.UserID)
		return auth.AuthResult{}, ErrInvalidResponse
	}
	if err := s.store.UpdateAfterLogin(ctx, used.ID, *cred, s.now()); err != nil {
		return auth.AuthResult{}, err
	}
	return s.sessions.IssueSessionFor(ctx, used.UserID)
}

// List returns userID's passkeys.
func (s *Service) List(ctx context.Context, userID string) ([]Credential, error) {
	return s.store.ListByUser(ctx, userID)
}

// Delete removes one of userID's passkeys.
func (s *Service) Delete(ctx context.Context, userID, id string) error {
	return s.store.Delete(ctx, userID, id)
}
