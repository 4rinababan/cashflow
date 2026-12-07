package auth

import (
	"context"
	"errors"
	"fmt"
	"hash/fnv"
	"strings"
	"testing"
	"time"

	"catetin-backend/internal/users"
)

// ----- in-memory fakes, local to this package's tests -----

type fakeUserStore struct {
	byEmail map[string]users.User
	byPhone map[string]users.User
	byID    map[string]users.User
	nextID  int
}

func newFakeUserStore() *fakeUserStore {
	return &fakeUserStore{byEmail: map[string]users.User{}, byPhone: map[string]users.User{}, byID: map[string]users.User{}}
}

func (f *fakeUserStore) Create(_ context.Context, u users.User) (users.User, error) {
	if _, exists := f.byEmail[u.Email]; exists && u.Email != "" {
		return users.User{}, users.ErrEmailTaken
	}
	if _, exists := f.byPhone[u.Phone]; exists {
		return users.User{}, users.ErrPhoneTaken
	}
	f.nextID++
	u.ID = fmt.Sprintf("user-%d", f.nextID)
	u.CreatedAt = time.Now()
	if u.Email != "" {
		f.byEmail[u.Email] = u
	}
	f.byPhone[u.Phone] = u
	f.byID[u.ID] = u
	return u, nil
}

func (f *fakeUserStore) GetByPhone(_ context.Context, phone string) (users.User, error) {
	if u, ok := f.byPhone[phone]; ok {
		return u, nil
	}
	return users.User{}, users.ErrNotFound
}

// phoneFor gives each test email its own stable phone number.
func phoneFor(email string) string {
	h := fnv.New32a()
	_, _ = h.Write([]byte(strings.ToLower(strings.TrimSpace(email))))
	return fmt.Sprintf("+62812%08d", h.Sum32()%100000000)
}

// testRegister is what a completed signup does: hash the password, then
// create the account (phone derived from the email for these tests).
func testRegister(svc *Service, ctx context.Context, email, password, name string) (AuthResult, error) {
	hash, err := HashNewPassword(password)
	if err != nil {
		return AuthResult{}, err
	}
	return svc.CreateAccount(ctx, NewAccount{Phone: phoneFor(email), Email: email, PasswordHash: hash, DisplayName: name})
}

func (f *fakeUserStore) GetByEmail(_ context.Context, email string) (users.User, error) {
	if u, ok := f.byEmail[email]; ok {
		return u, nil
	}
	return users.User{}, users.ErrNotFound
}

func (f *fakeUserStore) GetByID(_ context.Context, id string) (users.User, error) {
	if u, ok := f.byID[id]; ok {
		return u, nil
	}
	return users.User{}, users.ErrNotFound
}

// SetPassword updates the hash; revoking refresh tokens in the same
// transaction is the Postgres store's job (its integration test).
func (f *fakeUserStore) SetPassword(_ context.Context, id, passwordHash string) error {
	u, ok := f.byID[id]
	if !ok {
		return users.ErrNotFound
	}
	u.PasswordHash = passwordHash
	f.byID[id] = u
	f.byPhone[u.Phone] = u
	if u.Email != "" {
		f.byEmail[u.Email] = u
	}
	return nil
}

func (f *fakeUserStore) Delete(_ context.Context, id string) error {
	u, ok := f.byID[id]
	if !ok {
		return users.ErrNotFound
	}
	delete(f.byID, id)
	delete(f.byEmail, u.Email)
	delete(f.byPhone, u.Phone)
	return nil
}

type fakeRefreshStore struct {
	byHash map[string]RefreshToken
	nextID int
}

func newFakeRefreshStore() *fakeRefreshStore {
	return &fakeRefreshStore{byHash: map[string]RefreshToken{}}
}

func (f *fakeRefreshStore) Create(_ context.Context, rt RefreshToken) (RefreshToken, error) {
	f.nextID++
	rt.ID = fmt.Sprintf("refresh-%d", f.nextID)
	rt.CreatedAt = time.Now()
	f.byHash[rt.TokenHash] = rt
	return rt, nil
}

func (f *fakeRefreshStore) GetByHash(_ context.Context, hash string) (RefreshToken, error) {
	if rt, ok := f.byHash[hash]; ok {
		return rt, nil
	}
	return RefreshToken{}, ErrInvalidToken
}

func (f *fakeRefreshStore) Revoke(_ context.Context, id string, replacedBy *string) error {
	for hash, rt := range f.byHash {
		if rt.ID == id {
			now := time.Now()
			rt.RevokedAt = &now
			rt.ReplacedBy = replacedBy
			f.byHash[hash] = rt
		}
	}
	return nil
}

func (f *fakeRefreshStore) Rotate(_ context.Context, oldID string, next RefreshToken) (RefreshToken, error) {
	for hash, rt := range f.byHash {
		if rt.ID != oldID {
			continue
		}
		if !rt.isUsable(time.Now()) {
			return RefreshToken{}, ErrInvalidToken
		}
		f.nextID++
		next.ID = fmt.Sprintf("refresh-%d", f.nextID)
		next.CreatedAt = time.Now()
		f.byHash[next.TokenHash] = next
		now := time.Now()
		rt.RevokedAt, rt.ReplacedBy = &now, &next.ID
		f.byHash[hash] = rt
		return next, nil
	}
	return RefreshToken{}, ErrInvalidToken
}

func (f *fakeRefreshStore) RevokeChain(_ context.Context, id string) error {
	byID := map[string]RefreshToken{}
	for _, rt := range f.byHash {
		byID[rt.ID] = rt
	}
	for cur := byID[id].ReplacedBy; cur != nil; {
		rt := byID[*cur]
		if rt.RevokedAt == nil {
			now := time.Now()
			rt.RevokedAt = &now
			f.byHash[rt.TokenHash] = rt
		}
		cur = rt.ReplacedBy
	}
	return nil
}

func newTestService() (*Service, *fakeUserStore, *fakeRefreshStore) {
	us := newFakeUserStore()
	rs := newFakeRefreshStore()
	return NewService(us, rs, NewTokenIssuer("test-key")), us, rs
}

// ----- Register -----

func TestService_Register_CreatesAUserAndReturnsASession(t *testing.T) {
	svc, _, _ := newTestService()

	result, err := testRegister(svc, context.Background(), "Ari@Example.com", "correct-horse", "Ari")
	if err != nil {
		t.Fatalf("register error = %v", err)
	}
	if result.User.Email != "ari@example.com" {
		t.Errorf("Email = %q, want normalized ari@example.com", result.User.Email)
	}
	if result.AccessToken == "" || result.RefreshToken == "" {
		t.Error("Register() did not return both an access token and a refresh token")
	}
}

func TestService_Register_RejectsADuplicateEmail(t *testing.T) {
	svc, _, _ := newTestService()
	ctx := context.Background()

	if _, err := testRegister(svc, ctx, "dup@example.com", "correct-horse", "A"); err != nil {
		t.Fatalf("first register error = %v", err)
	}
	if _, err := testRegister(svc, ctx, "dup@example.com", "correct-horse", "B"); !errors.Is(err, users.ErrEmailTaken) {
		t.Errorf("second Register() error = %v, want ErrEmailTaken", err)
	}
}

func TestService_Register_RejectsAShortPassword(t *testing.T) {
	svc, _, _ := newTestService()
	if _, err := testRegister(svc, context.Background(), "a@example.com", "short", "A"); !errors.Is(err, ErrPasswordTooShort) {
		t.Errorf("error = %v, want ErrPasswordTooShort", err)
	}
}

func TestService_Register_RejectsAnEmptyDisplayName(t *testing.T) {
	svc, _, _ := newTestService()
	if _, err := testRegister(svc, context.Background(), "a@example.com", "correct-horse", "   "); !errors.Is(err, ErrDisplayNameRequired) {
		t.Errorf("error = %v, want ErrDisplayNameRequired", err)
	}
}

// ----- Login -----

func TestService_Login_SucceedsWithCorrectCredentials(t *testing.T) {
	svc, _, _ := newTestService()
	ctx := context.Background()
	if _, err := testRegister(svc, ctx, "a@example.com", "correct-horse", "A"); err != nil {
		t.Fatalf("register error = %v", err)
	}

	result, err := svc.Login(ctx, "A@Example.com", "correct-horse")
	if err != nil {
		t.Fatalf("Login() error = %v", err)
	}
	if result.User.Email != "a@example.com" {
		t.Errorf("Email = %q, want a@example.com", result.User.Email)
	}
}

func TestService_Login_FailsWithWrongPassword(t *testing.T) {
	svc, _, _ := newTestService()
	ctx := context.Background()
	if _, err := testRegister(svc, ctx, "a@example.com", "correct-horse", "A"); err != nil {
		t.Fatalf("register error = %v", err)
	}

	if _, err := svc.Login(ctx, "a@example.com", "wrong-password"); !errors.Is(err, ErrInvalidCredentials) {
		t.Errorf("error = %v, want ErrInvalidCredentials", err)
	}
}

func TestService_Login_FailsForAnUnknownEmailWithTheSameError(t *testing.T) {
	svc, _, _ := newTestService()
	_, err := svc.Login(context.Background(), "nobody@example.com", "whatever1")
	if !errors.Is(err, ErrInvalidCredentials) {
		t.Errorf("error = %v, want ErrInvalidCredentials (must not reveal the email is unregistered)", err)
	}
}

// ----- Refresh -----

func TestService_Refresh_RotatesTheTokenAndTheOldOneStopsWorking(t *testing.T) {
	svc, _, _ := newTestService()
	ctx := context.Background()
	registered, err := testRegister(svc, ctx, "a@example.com", "correct-horse", "A")
	if err != nil {
		t.Fatalf("register error = %v", err)
	}

	rotated, err := svc.Refresh(ctx, registered.RefreshToken)
	if err != nil {
		t.Fatalf("Refresh() error = %v", err)
	}
	if rotated.RefreshToken == registered.RefreshToken {
		t.Error("Refresh() returned the same refresh token instead of a new one")
	}

	if _, err := svc.Refresh(ctx, rotated.RefreshToken); err != nil {
		t.Errorf("using the new refresh token: error = %v, want nil", err)
	}
}

// A rotated-away token presented again means two parties hold it: it is
// rejected and every token issued from it is revoked, so a thief who
// refreshed first loses their session too.
func TestService_Refresh_ReuseOfRotatedTokenRevokesItsDescendants(t *testing.T) {
	svc, _, _ := newTestService()
	ctx := context.Background()
	registered, err := testRegister(svc, ctx, "a@example.com", "correct-horse", "A")
	if err != nil {
		t.Fatalf("register error = %v", err)
	}
	second, err := svc.Refresh(ctx, registered.RefreshToken)
	if err != nil {
		t.Fatalf("Refresh() error = %v", err)
	}
	third, err := svc.Refresh(ctx, second.RefreshToken)
	if err != nil {
		t.Fatalf("Refresh() error = %v", err)
	}

	if _, err := svc.Refresh(ctx, registered.RefreshToken); !errors.Is(err, ErrInvalidToken) {
		t.Fatalf("reusing the first token: error = %v, want ErrInvalidToken", err)
	}
	if _, err := svc.Refresh(ctx, third.RefreshToken); !errors.Is(err, ErrInvalidToken) {
		t.Errorf("newest token after reuse: error = %v, want ErrInvalidToken (chain revoked)", err)
	}
}

// Logout revokes without a replacement: presenting a logged-out token is a
// plain rejection, not a reuse that revokes anything else.
func TestService_Refresh_LoggedOutTokenDoesNotTouchOtherSessions(t *testing.T) {
	svc, _, _ := newTestService()
	ctx := context.Background()
	a, err := testRegister(svc, ctx, "a@example.com", "correct-horse", "A")
	if err != nil {
		t.Fatalf("register error = %v", err)
	}
	other, err := svc.Login(ctx, "a@example.com", "correct-horse")
	if err != nil {
		t.Fatalf("Login() error = %v", err)
	}
	if err := svc.Logout(ctx, a.RefreshToken); err != nil {
		t.Fatalf("Logout() error = %v", err)
	}
	if _, err := svc.Refresh(ctx, a.RefreshToken); !errors.Is(err, ErrInvalidToken) {
		t.Fatalf("logged-out token: error = %v, want ErrInvalidToken", err)
	}
	if _, err := svc.Refresh(ctx, other.RefreshToken); err != nil {
		t.Errorf("other session: error = %v, want nil", err)
	}
}

func TestService_Refresh_RejectsAnUnknownToken(t *testing.T) {
	svc, _, _ := newTestService()
	if _, err := svc.Refresh(context.Background(), "not-a-real-token"); !errors.Is(err, ErrInvalidToken) {
		t.Errorf("error = %v, want ErrInvalidToken", err)
	}
}

func TestService_Refresh_RejectsAnExpiredToken(t *testing.T) {
	svc, _, rs := newTestService()
	ctx := context.Background()
	registered, err := testRegister(svc, ctx, "a@example.com", "correct-horse", "A")
	if err != nil {
		t.Fatalf("register error = %v", err)
	}

	hash := HashToken(registered.RefreshToken)
	expired := rs.byHash[hash]
	expired.ExpiresAt = time.Now().Add(-time.Hour)
	rs.byHash[hash] = expired

	if _, err := svc.Refresh(ctx, registered.RefreshToken); !errors.Is(err, ErrInvalidToken) {
		t.Errorf("error = %v, want ErrInvalidToken", err)
	}
}

// ----- Logout -----

func TestService_Logout_RevokesTheRefreshTokenSoItCannotBeUsedAgain(t *testing.T) {
	svc, _, _ := newTestService()
	ctx := context.Background()
	registered, err := testRegister(svc, ctx, "a@example.com", "correct-horse", "A")
	if err != nil {
		t.Fatalf("register error = %v", err)
	}

	if err := svc.Logout(ctx, registered.RefreshToken); err != nil {
		t.Fatalf("Logout() error = %v", err)
	}

	if _, err := svc.Refresh(ctx, registered.RefreshToken); !errors.Is(err, ErrInvalidToken) {
		t.Errorf("refreshing after logout: error = %v, want ErrInvalidToken", err)
	}
}

func TestService_Logout_IsIdempotent(t *testing.T) {
	svc, _, _ := newTestService()
	ctx := context.Background()
	registered, err := testRegister(svc, ctx, "a@example.com", "correct-horse", "A")
	if err != nil {
		t.Fatalf("register error = %v", err)
	}

	if err := svc.Logout(ctx, registered.RefreshToken); err != nil {
		t.Fatalf("first Logout() error = %v", err)
	}
	if err := svc.Logout(ctx, registered.RefreshToken); err != nil {
		t.Errorf("second Logout() error = %v, want nil (idempotent)", err)
	}
}

// ----- CurrentUser (ownership) -----

func TestService_CurrentUser_ReturnsExactlyTheOwningUser(t *testing.T) {
	svc, _, _ := newTestService()
	ctx := context.Background()
	a, err := testRegister(svc, ctx, "a@example.com", "correct-horse", "A")
	if err != nil {
		t.Fatalf("register error = %v", err)
	}
	if _, err := testRegister(svc, ctx, "b@example.com", "correct-horse", "B"); err != nil {
		t.Fatalf("register error = %v", err)
	}

	got, err := svc.CurrentUser(ctx, a.User.ID)
	if err != nil {
		t.Fatalf("CurrentUser() error = %v", err)
	}
	if got.Email != "a@example.com" {
		t.Errorf("Email = %q, want a@example.com (not user B's)", got.Email)
	}
}

// ----- DeleteAccount (Phase 8) -----

func TestService_DeleteAccount_RemovesTheUserSoCurrentUserThenFails(t *testing.T) {
	svc, _, _ := newTestService()
	ctx := context.Background()
	registered, err := testRegister(svc, ctx, "a@example.com", "correct-horse", "A")
	if err != nil {
		t.Fatalf("register error = %v", err)
	}

	if err := svc.DeleteAccount(ctx, registered.User.ID); err != nil {
		t.Fatalf("DeleteAccount() error = %v", err)
	}

	if _, err := svc.CurrentUser(ctx, registered.User.ID); !errors.Is(err, users.ErrNotFound) {
		t.Errorf("CurrentUser() after delete: error = %v, want ErrNotFound", err)
	}
}

func TestService_DeleteAccount_DoesNotAffectAnotherUser(t *testing.T) {
	svc, _, _ := newTestService()
	ctx := context.Background()
	a, err := testRegister(svc, ctx, "a@example.com", "correct-horse", "A")
	if err != nil {
		t.Fatalf("register error = %v", err)
	}
	b, err := testRegister(svc, ctx, "b@example.com", "correct-horse", "B")
	if err != nil {
		t.Fatalf("register error = %v", err)
	}

	if err := svc.DeleteAccount(ctx, a.User.ID); err != nil {
		t.Fatalf("DeleteAccount() error = %v", err)
	}

	if _, err := svc.CurrentUser(ctx, b.User.ID); err != nil {
		t.Errorf("CurrentUser() for user B after deleting user A: error = %v, want nil", err)
	}
}

func TestService_DeleteAccount_OfAnUnknownIDReturnsNotFound(t *testing.T) {
	svc, _, _ := newTestService()
	if err := svc.DeleteAccount(context.Background(), "no-such-user"); !errors.Is(err, users.ErrNotFound) {
		t.Errorf("error = %v, want ErrNotFound", err)
	}
}

func TestService_Login_AcceptsThePhoneNumberInAnyLocalFormat(t *testing.T) {
	svc, _, _ := newTestService()
	ctx := context.Background()
	hash, err := HashNewPassword("correct-horse")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.CreateAccount(ctx, NewAccount{Phone: "+6281200000000", PasswordHash: hash, DisplayName: "Budi Santoso"}); err != nil {
		t.Fatalf("CreateAccount() error = %v", err)
	}
	for _, id := range []string{"081200000000", "+62 812-0000-0000", "6281200000000"} {
		if _, err := svc.Login(ctx, id, "correct-horse"); err != nil {
			t.Errorf("Login(%q) error = %v, want success", id, err)
		}
	}
	if _, err := svc.Login(ctx, "081200000000", "wrong-password"); !errors.Is(err, ErrInvalidCredentials) {
		t.Errorf("Login with a wrong password error = %v, want ErrInvalidCredentials", err)
	}
}

func TestService_CreateAccount_RejectsATakenPhoneAndAnEmptyEmailIsAllowed(t *testing.T) {
	svc, _, _ := newTestService()
	ctx := context.Background()
	hash, _ := HashNewPassword("correct-horse")
	if _, err := svc.CreateAccount(ctx, NewAccount{Phone: "081200000000", PasswordHash: hash, DisplayName: "Budi"}); err != nil {
		t.Fatalf("first CreateAccount() error = %v", err)
	}
	if _, err := svc.CreateAccount(ctx, NewAccount{Phone: "+6281200000000", PasswordHash: hash, DisplayName: "Other"}); !errors.Is(err, users.ErrPhoneTaken) {
		t.Fatalf("second CreateAccount() error = %v, want ErrPhoneTaken", err)
	}
}

// ----- ChangePassword -----

func TestService_ChangePassword_ReplacesThePasswordAndReturnsANewSession(t *testing.T) {
	svc, _, _ := newTestService()
	ctx := context.Background()
	reg, err := testRegister(svc, ctx, "budi@example.com", "correct-horse", "Budi Santoso")
	if err != nil {
		t.Fatal(err)
	}

	result, err := svc.ChangePassword(ctx, reg.User.ID, "correct-horse", "battery-staple")
	if err != nil {
		t.Fatalf("ChangePassword error = %v", err)
	}
	if result.AccessToken == "" || result.RefreshToken == "" || result.RefreshToken == reg.RefreshToken {
		t.Fatalf("want a fresh session, got %+v", result)
	}
	if _, err := svc.Login(ctx, "budi@example.com", "correct-horse"); !errors.Is(err, ErrInvalidCredentials) {
		t.Fatalf("login with old password error = %v, want ErrInvalidCredentials", err)
	}
	if _, err := svc.Login(ctx, "budi@example.com", "battery-staple"); err != nil {
		t.Fatalf("login with new password error = %v", err)
	}
}

func TestService_ChangePassword_RejectsAWrongCurrentPasswordOrAShortNewOne(t *testing.T) {
	svc, _, _ := newTestService()
	ctx := context.Background()
	reg, err := testRegister(svc, ctx, "budi@example.com", "correct-horse", "Budi Santoso")
	if err != nil {
		t.Fatal(err)
	}

	if _, err := svc.ChangePassword(ctx, reg.User.ID, "wrong-horse", "battery-staple"); !errors.Is(err, ErrInvalidCredentials) {
		t.Fatalf("wrong current password error = %v, want ErrInvalidCredentials", err)
	}
	if _, err := svc.ChangePassword(ctx, reg.User.ID, "correct-horse", "short"); !errors.Is(err, ErrPasswordTooShort) {
		t.Fatalf("short new password error = %v, want ErrPasswordTooShort", err)
	}
	if _, err := svc.Login(ctx, "budi@example.com", "correct-horse"); err != nil {
		t.Fatalf("password must be unchanged after failures: %v", err)
	}
}
