package signup

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"catetin-backend/internal/auth"
	"catetin-backend/internal/users"
)

type memStore = MemoryStore

var newMemStore = NewMemoryStore

type fakeAccounts struct {
	created []auth.NewAccount
	taken   map[string]bool
}

func (f *fakeAccounts) CreateAccount(_ context.Context, a auth.NewAccount) (auth.AuthResult, error) {
	f.created = append(f.created, a)
	return auth.AuthResult{User: users.User{ID: "user-1", Phone: a.Phone}, AccessToken: "access", RefreshToken: "refresh"}, nil
}

func (f *fakeAccounts) GetByPhone(_ context.Context, phone string) (users.User, error) {
	if f.taken[phone] {
		return users.User{ID: "existing", Phone: phone}, nil
	}
	return users.User{}, users.ErrNotFound
}

const phone = "+6281200000000"

func newTestService() (*Service, *memStore, *fakeAccounts, *time.Time) {
	now := time.Date(2026, 12, 7, 10, 0, 0, 0, time.UTC)
	store, acc := newMemStore(), &fakeAccounts{taken: map[string]bool{}}
	svc := NewService(store, acc, acc, "+6281100000000", func() time.Time { return now })
	return svc, store, acc, &now
}

func start(t *testing.T, svc *Service) Started {
	t.Helper()
	s, err := svc.Start(context.Background(), StartInput{Phone: "0812-0000-0000", DisplayName: "Budi Santoso", Email: "budi@example.com", Password: "correct-horse"})
	if err != nil {
		t.Fatalf("Start() error = %v", err)
	}
	return s
}

func TestSignup_HappyPathCreatesTheAccountExactlyOnce(t *testing.T) {
	svc, _, acc, _ := newTestService()
	ctx := context.Background()
	s := start(t, svc)
	if !strings.HasPrefix(s.WALink, "https://wa.me/6281100000000?text=DAFTAR+") || !strings.HasSuffix(s.WALink, s.Code) {
		t.Fatalf("WALink = %q", s.WALink)
	}

	if _, status, err := svc.Complete(ctx, s.ID, s.Secret); err != nil || status != StatusPending {
		t.Fatalf("Complete before verify = %v, %v; want pending", status, err)
	}
	reply, handled, err := svc.VerifyFromWhatsApp(ctx, phone, "daftar "+s.Code)
	if err != nil || !handled || reply != replyVerified {
		t.Fatalf("VerifyFromWhatsApp = %q, %v, %v", reply, handled, err)
	}
	result, status, err := svc.Complete(ctx, s.ID, s.Secret)
	if err != nil || status != StatusCompleted || result.AccessToken == "" {
		t.Fatalf("Complete after verify = %v, %v", status, err)
	}
	if len(acc.created) != 1 || acc.created[0].Phone != phone || acc.created[0].Email != "budi@example.com" || acc.created[0].PasswordHash == "correct-horse" {
		t.Fatalf("created = %+v", acc.created)
	}
	if _, _, err := svc.Complete(ctx, s.ID, s.Secret); !errors.Is(err, ErrNotFound) {
		t.Fatalf("second Complete error = %v, want ErrNotFound", err)
	}
}

func TestSignup_CodeFromAnotherNumberDoesNotVerify(t *testing.T) {
	svc, _, _, _ := newTestService()
	s := start(t, svc)
	reply, handled, err := svc.VerifyFromWhatsApp(context.Background(), "+6281299999999", "DAFTAR "+s.Code)
	if err != nil || !handled || reply != replyNoSignup {
		t.Fatalf("VerifyFromWhatsApp from another number = %q, %v, %v", reply, handled, err)
	}
	if _, status, _ := svc.Complete(context.Background(), s.ID, s.Secret); status != StatusPending {
		t.Fatalf("status = %v, want still pending", status)
	}
}

func TestSignup_WrongCodesExpireTheSignup(t *testing.T) {
	svc, _, _, _ := newTestService()
	s := start(t, svc)
	wrong := "000000"
	if s.Code == wrong {
		wrong = "111111"
	}
	for i := 0; i < maxAttempts; i++ {
		if reply, _, _ := svc.VerifyFromWhatsApp(context.Background(), phone, "DAFTAR "+wrong); reply != replyWrongCode {
			t.Fatalf("attempt %d reply = %q", i, reply)
		}
	}
	if reply, _, _ := svc.VerifyFromWhatsApp(context.Background(), phone, "DAFTAR "+s.Code); reply != replyNoSignup {
		t.Fatalf("right code after lockout reply = %q, want no signup", reply)
	}
	if _, _, err := svc.Complete(context.Background(), s.ID, s.Secret); !errors.Is(err, ErrExpired) {
		t.Fatalf("Complete error = %v, want ErrExpired", err)
	}
}

func TestSignup_CodeExpiresAfterTTL(t *testing.T) {
	svc, _, _, now := newTestService()
	s := start(t, svc)
	*now = now.Add(codeTTL + time.Second)
	if reply, _, _ := svc.VerifyFromWhatsApp(context.Background(), phone, "DAFTAR "+s.Code); reply != replyNoSignup {
		t.Fatalf("reply = %q, want no signup", reply)
	}
	if _, _, err := svc.Complete(context.Background(), s.ID, s.Secret); !errors.Is(err, ErrExpired) {
		t.Fatalf("Complete error = %v, want ErrExpired", err)
	}
}

func TestSignup_WrongSecretIsNotFound(t *testing.T) {
	svc, _, _, _ := newTestService()
	s := start(t, svc)
	if _, _, err := svc.Complete(context.Background(), s.ID, "not-the-secret"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("error = %v, want ErrNotFound", err)
	}
}

func TestSignup_StartValidatesAndLimits(t *testing.T) {
	svc, _, acc, _ := newTestService()
	ctx := context.Background()
	bad := []StartInput{
		{Phone: "12345", DisplayName: "A", Password: "correct-horse"},
		{Phone: phone, DisplayName: "  ", Password: "correct-horse"},
		{Phone: phone, DisplayName: "A", Password: "short"},
		{Phone: phone, DisplayName: "A", Email: "not-an-email", Password: "correct-horse"},
	}
	for _, in := range bad {
		if _, err := svc.Start(ctx, in); err == nil {
			t.Errorf("Start(%+v) error = nil", in)
		}
	}
	for i := 0; i < maxStartsPerHour; i++ {
		start(t, svc)
	}
	if _, err := svc.Start(ctx, StartInput{Phone: phone, DisplayName: "A", Password: "correct-horse"}); !errors.Is(err, ErrTooManyAttempts) {
		t.Fatalf("Start over the hourly limit error = %v", err)
	}
	acc.taken["+6281300000000"] = true
	if _, err := svc.Start(ctx, StartInput{Phone: "081300000000", DisplayName: "A", Password: "correct-horse"}); !errors.Is(err, users.ErrPhoneTaken) {
		t.Fatalf("Start with a registered phone error = %v", err)
	}
}

func TestSignup_OtherTextIsNotHandled(t *testing.T) {
	svc, _, _, _ := newTestService()
	for _, body := range []string{"beli kopi 25rb", "DAFTAR", "DAFTAR 12345", "halo DAFTAR 123456"} {
		if _, handled, _ := svc.VerifyFromWhatsApp(context.Background(), phone, body); handled {
			t.Errorf("%q handled = true", body)
		}
	}
}

func TestSignup_DisabledWithoutAWhatsAppNumber(t *testing.T) {
	svc := NewService(newMemStore(), &fakeAccounts{}, &fakeAccounts{}, "", nil)
	if _, err := svc.Start(context.Background(), StartInput{Phone: phone, DisplayName: "A", Password: "correct-horse"}); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("error = %v, want ErrUnavailable", err)
	}
}
