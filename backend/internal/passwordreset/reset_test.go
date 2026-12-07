package passwordreset

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"

	"catetin-backend/internal/auth"
	"catetin-backend/internal/users"
)

type reset struct{ userID, hash string }

// fakeAccounts is both the phone lookup and the password resetter.
type fakeAccounts struct {
	byPhone map[string]string // phone -> user id
	resets  []reset
}

func (f *fakeAccounts) GetByPhone(_ context.Context, phone string) (users.User, error) {
	if id, ok := f.byPhone[phone]; ok {
		return users.User{ID: id, Phone: phone}, nil
	}
	return users.User{}, users.ErrNotFound
}

func (f *fakeAccounts) ResetPassword(_ context.Context, userID, hash string) (auth.AuthResult, error) {
	f.resets = append(f.resets, reset{userID, hash})
	return auth.AuthResult{User: users.User{ID: userID}, AccessToken: "access", RefreshToken: "refresh"}, nil
}

const phone = "+6281200000000"

func newTestService() (*Service, *fakeAccounts, *time.Time) {
	now := time.Date(2026, 12, 7, 10, 0, 0, 0, time.UTC)
	acc := &fakeAccounts{byPhone: map[string]string{phone: "user-1"}}
	svc := NewService(NewMemoryStore(), acc, acc, "+6281100000000", func() time.Time { return now })
	return svc, acc, &now
}

func start(t *testing.T, svc *Service, rawPhone string) Started {
	t.Helper()
	s, err := svc.Start(context.Background(), rawPhone, "new-correct-horse")
	if err != nil {
		t.Fatalf("Start() error = %v", err)
	}
	return s
}

func TestReset_HappyPathSetsThePasswordExactlyOnce(t *testing.T) {
	svc, acc, _ := newTestService()
	ctx := context.Background()
	s := start(t, svc, "0812-0000-0000")
	if !strings.HasPrefix(s.WALink, "https://wa.me/6281100000000?text=RESET+") || !strings.HasSuffix(s.WALink, s.Code) {
		t.Fatalf("WALink = %q", s.WALink)
	}
	if _, status, err := svc.Complete(ctx, s.ID, s.Secret); err != nil || status != StatusPending {
		t.Fatalf("Complete before verify = %v, %v; want pending", status, err)
	}
	reply, handled, err := svc.VerifyFromWhatsApp(ctx, phone, "reset "+s.Code)
	if err != nil || !handled || reply != replyVerified {
		t.Fatalf("VerifyFromWhatsApp = %q, %v, %v", reply, handled, err)
	}
	result, status, err := svc.Complete(ctx, s.ID, s.Secret)
	if err != nil || status != StatusCompleted || result.AccessToken == "" {
		t.Fatalf("Complete after verify = %v, %v", status, err)
	}
	if len(acc.resets) != 1 || acc.resets[0].userID != "user-1" || !auth.VerifyPassword(acc.resets[0].hash, "new-correct-horse") {
		t.Fatalf("resets = %+v", acc.resets)
	}
	if _, _, err := svc.Complete(ctx, s.ID, s.Secret); !errors.Is(err, ErrNotFound) {
		t.Fatalf("second Complete error = %v, want ErrNotFound", err)
	}
}

func TestReset_UnknownNumberLooksLikeAKnownOne(t *testing.T) {
	svc, acc, _ := newTestService()
	ctx := context.Background()
	known := start(t, svc, phone)
	unknown := start(t, svc, "081399999999")
	shape := func(s Started) []bool {
		return []bool{s.ID != "", len(s.Secret) == 64, len(s.Code) == 6, strings.HasPrefix(s.WALink, "https://wa.me/"), !s.ExpiresAt.IsZero()}
	}
	if !reflect.DeepEqual(shape(known), shape(unknown)) {
		t.Fatalf("start answers differ: %v vs %v", shape(known), shape(unknown))
	}
	if _, status, err := svc.Complete(ctx, unknown.ID, unknown.Secret); err != nil || status != StatusPending {
		t.Fatalf("Complete for unknown number = %v, %v; want pending like a real one", status, err)
	}
	// Only the number's owner can verify it; even then nothing is reset.
	if _, _, err := svc.VerifyFromWhatsApp(ctx, "+6281399999999", "RESET "+unknown.Code); err != nil {
		t.Fatal(err)
	}
	if _, _, err := svc.Complete(ctx, unknown.ID, unknown.Secret); !errors.Is(err, ErrNotFound) {
		t.Fatalf("Complete for unknown number after verify = %v, want ErrNotFound", err)
	}
	if len(acc.resets) != 0 {
		t.Fatalf("resets = %+v, want none", acc.resets)
	}
}

func TestReset_CodeFromAnotherNumberDoesNotVerify(t *testing.T) {
	svc, _, _ := newTestService()
	s := start(t, svc, phone)
	reply, handled, err := svc.VerifyFromWhatsApp(context.Background(), "+6281299999999", "RESET "+s.Code)
	if err != nil || !handled || reply != replyNoReset {
		t.Fatalf("VerifyFromWhatsApp from another number = %q, %v, %v", reply, handled, err)
	}
	if _, status, _ := svc.Complete(context.Background(), s.ID, s.Secret); status != StatusPending {
		t.Fatalf("status = %v, want still pending", status)
	}
}

func TestReset_WrongCodesExpireTheReset(t *testing.T) {
	svc, _, _ := newTestService()
	s := start(t, svc, phone)
	wrong := "000000"
	if s.Code == wrong {
		wrong = "111111"
	}
	for i := 0; i < maxAttempts; i++ {
		if reply, _, _ := svc.VerifyFromWhatsApp(context.Background(), phone, "RESET "+wrong); reply != replyWrongCode {
			t.Fatalf("attempt %d reply = %q", i, reply)
		}
	}
	if reply, _, _ := svc.VerifyFromWhatsApp(context.Background(), phone, "RESET "+s.Code); reply != replyNoReset {
		t.Fatalf("right code after lockout reply = %q", reply)
	}
	if _, _, err := svc.Complete(context.Background(), s.ID, s.Secret); !errors.Is(err, ErrExpired) {
		t.Fatalf("Complete error = %v, want ErrExpired", err)
	}
}

func TestReset_CodeExpiresAfterTTL(t *testing.T) {
	svc, _, now := newTestService()
	s := start(t, svc, phone)
	*now = now.Add(codeTTL + time.Second)
	if reply, _, _ := svc.VerifyFromWhatsApp(context.Background(), phone, "RESET "+s.Code); reply != replyNoReset {
		t.Fatalf("reply = %q", reply)
	}
	if _, _, err := svc.Complete(context.Background(), s.ID, s.Secret); !errors.Is(err, ErrExpired) {
		t.Fatalf("Complete error = %v, want ErrExpired", err)
	}
}

func TestReset_WrongSecretIsNotFound(t *testing.T) {
	svc, _, _ := newTestService()
	s := start(t, svc, phone)
	if _, _, err := svc.Complete(context.Background(), s.ID, "not-the-secret"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("error = %v, want ErrNotFound", err)
	}
}

func TestReset_StartValidatesAndLimits(t *testing.T) {
	svc, _, _ := newTestService()
	ctx := context.Background()
	if _, err := svc.Start(ctx, "12345", "new-correct-horse"); !errors.Is(err, users.ErrInvalidPhone) {
		t.Errorf("bad phone error = %v", err)
	}
	if _, err := svc.Start(ctx, phone, "short"); !errors.Is(err, auth.ErrPasswordTooShort) {
		t.Errorf("short password error = %v", err)
	}
	for i := 0; i < maxStartsPerHour; i++ {
		start(t, svc, phone)
	}
	if _, err := svc.Start(ctx, phone, "new-correct-horse"); !errors.Is(err, ErrTooManyAttempts) {
		t.Fatalf("Start over the hourly limit error = %v", err)
	}
}

func TestReset_OtherTextIsNotHandled(t *testing.T) {
	svc, _, _ := newTestService()
	for _, body := range []string{"beli kopi 25rb", "RESET", "RESET 12345", "DAFTAR 123456", "tolong reset 123456"} {
		if _, handled, _ := svc.VerifyFromWhatsApp(context.Background(), phone, body); handled {
			t.Errorf("%q handled = true", body)
		}
	}
}

func TestReset_DisabledWithoutAWhatsAppNumber(t *testing.T) {
	acc := &fakeAccounts{}
	svc := NewService(NewMemoryStore(), acc, acc, "", nil)
	if _, err := svc.Start(context.Background(), phone, "new-correct-horse"); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("error = %v, want ErrUnavailable", err)
	}
}
