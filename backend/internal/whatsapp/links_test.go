package whatsapp

import (
	"context"
	"errors"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"cashflow-backend/internal/ledger"
	"cashflow-backend/internal/mail"
	"cashflow-backend/internal/users"
	"cashflow-backend/internal/workspaces"
)

type fakeLinkStore struct {
	mu    sync.Mutex
	links map[string]Link
	seq   int
}

func newFakeLinkStore() *fakeLinkStore { return &fakeLinkStore{links: map[string]Link{}} }

func (f *fakeLinkStore) Create(_ context.Context, l Link) (Link, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, e := range f.links {
		if e.PhoneE164 == l.PhoneE164 && e.Status != StatusDeactivated {
			return Link{}, ErrPhoneTaken
		}
	}
	f.seq++
	l.ID = "link-" + string(rune('0'+f.seq))
	l.CreatedAt = time.Now()
	f.links[l.ID] = l
	return l, nil
}
func (f *fakeLinkStore) FindOpenByPhone(_ context.Context, p string) (Link, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, e := range f.links {
		if e.PhoneE164 == p && e.Status != StatusDeactivated {
			return e, nil
		}
	}
	return Link{}, ErrNotFound
}
func (f *fakeLinkStore) Get(_ context.Context, id string) (Link, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	l, ok := f.links[id]
	if !ok {
		return Link{}, ErrNotFound
	}
	return l, nil
}
func (f *fakeLinkStore) List(context.Context) ([]Link, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []Link
	for _, l := range f.links {
		out = append(out, l)
	}
	return out, nil
}
func (f *fakeLinkStore) Activate(_ context.Context, id, h string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	l, ok := f.links[id]
	if !ok || l.Status != StatusPending || l.VerifyCodeHash != h {
		return ErrLinkStateChanged
	}
	l.Status, l.VerifyCodeHash, l.VerifyExpiresAt = StatusActive, "", nil
	f.links[id] = l
	return nil
}
func (f *fakeLinkStore) ReplaceCode(_ context.Context, id, h string, exp time.Time) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	l, ok := f.links[id]
	if !ok || l.Status != StatusPending {
		return ErrLinkStateChanged
	}
	l.VerifyCodeHash, l.VerifyExpiresAt, l.VerifyAttempts = h, &exp, 0
	f.links[id] = l
	return nil
}
func (f *fakeLinkStore) Deactivate(_ context.Context, id string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	l, ok := f.links[id]
	if !ok || l.Status == StatusDeactivated {
		return ErrLinkStateChanged
	}
	l.Status, l.VerifyCodeHash, l.VerifyExpiresAt = StatusDeactivated, "", nil
	f.links[id] = l
	return nil
}
func (f *fakeLinkStore) RecordAttempt(_ context.Context, id string) (Link, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	l, ok := f.links[id]
	if !ok || l.Status != StatusPending {
		return Link{}, ErrNotFound
	}
	l.VerifyAttempts++
	f.links[id] = l
	return l, nil
}

type fakeUsers struct{}

var budi = users.User{ID: "u1", Email: "budi@example.com", DisplayName: "Budi Santoso"}

func (fakeUsers) GetByEmail(_ context.Context, e string) (users.User, error) {
	if e == budi.Email {
		return budi, nil
	}
	return users.User{}, users.ErrNotFound
}
func (fakeUsers) GetByID(_ context.Context, id string) (users.User, error) {
	if id == budi.ID {
		return budi, nil
	}
	return users.User{}, users.ErrNotFound
}

type fakeMembers struct{}

func (fakeMembers) RequireMembership(_ context.Context, ws, user string) (workspaces.Member, error) {
	if ws == "ws1" && user == "u1" {
		return workspaces.Member{WorkspaceID: ws, UserID: user}, nil
	}
	return workspaces.Member{}, workspaces.ErrNotFound
}

type fakeAccounts struct{}

func (fakeAccounts) GetAccount(_ context.Context, ws, id string) (ledger.AccountBalance, error) {
	now := time.Now()
	switch {
	case ws == "ws1" && id == "acc1":
		return ledger.AccountBalance{Account: ledger.Account{ID: id, WorkspaceID: ws}}, nil
	case ws == "ws1" && id == "accArchived":
		return ledger.AccountBalance{Account: ledger.Account{ID: id, WorkspaceID: ws, ArchivedAt: &now}}, nil
	}
	return ledger.AccountBalance{}, ledger.ErrNotFound
}

type fakeMailer struct {
	mu   sync.Mutex
	sent []mail.Message
	err  error
}

func (m *fakeMailer) Send(_ context.Context, msg mail.Message) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.err != nil {
		return m.err
	}
	m.sent = append(m.sent, msg)
	return nil
}

var codeRe = regexp.MustCompile(`DAFTAR (\d{6})`)

func newSvc() (*LinkService, *fakeLinkStore, *fakeMailer, *time.Time) {
	st, ml := newFakeLinkStore(), &fakeMailer{}
	now := time.Date(2026, 12, 5, 10, 0, 0, 0, time.UTC)
	return NewLinkService(st, fakeUsers{}, fakeMembers{}, fakeAccounts{}, ml, func() time.Time { return now }), st, ml, &now
}

func lastCode(t *testing.T, ml *fakeMailer) string {
	t.Helper()
	if len(ml.sent) == 0 {
		t.Fatal("no email sent")
	}
	m := codeRe.FindStringSubmatch(ml.sent[len(ml.sent)-1].TextBody)
	if m == nil {
		t.Fatalf("no code in %q", ml.sent[len(ml.sent)-1].TextBody)
	}
	return m[1]
}

const phone = "081200000000"

func register(t *testing.T, s *LinkService) Link {
	t.Helper()
	l, err := s.Register(context.Background(), phone, "budi@example.com", "ws1", "acc1")
	if err != nil {
		t.Fatal(err)
	}
	return l
}

func TestRegister_RejectsNonMemberWorkspace(t *testing.T) {
	s, _, ml, _ := newSvc()
	_, err := s.Register(context.Background(), phone, "budi@example.com", "ws2", "acc1")
	if !errors.Is(err, ErrNotWorkspaceMember) || len(ml.sent) != 0 {
		t.Fatalf("err = %v sent=%d", err, len(ml.sent))
	}
}

func TestRegister_RejectsAccountFromOtherWorkspace(t *testing.T) {
	s, _, _, _ := newSvc()
	_, err := s.Register(context.Background(), phone, "budi@example.com", "ws1", "accOther")
	if !errors.Is(err, ErrInvalidAccount) {
		t.Fatalf("err = %v", err)
	}
}

func TestRegister_RejectsArchivedAccount(t *testing.T) {
	s, _, _, _ := newSvc()
	_, err := s.Register(context.Background(), phone, "budi@example.com", "ws1", "accArchived")
	if !errors.Is(err, ErrInvalidAccount) {
		t.Fatalf("err = %v", err)
	}
}

func TestRegister_RejectsTakenPhoneBadPhoneUnknownUser(t *testing.T) {
	s, _, _, _ := newSvc()
	register(t, s)
	if _, err := s.Register(context.Background(), "+6281200000000", "budi@example.com", "ws1", "acc1"); !errors.Is(err, ErrPhoneTaken) {
		t.Fatalf("taken: %v", err)
	}
	if _, err := s.Register(context.Background(), "123", "budi@example.com", "ws1", "acc1"); !errors.Is(err, ErrInvalidPhone) {
		t.Fatalf("phone: %v", err)
	}
	if _, err := s.Register(context.Background(), "081200000001", "nobody@example.com", "ws1", "acc1"); !errors.Is(err, ErrUserNotFound) {
		t.Fatalf("user: %v", err)
	}
}

func TestRegister_EmailsCodeToAccountEmail(t *testing.T) {
	s, st, ml, _ := newSvc()
	l := register(t, s)
	if len(ml.sent) != 1 {
		t.Fatalf("sent %d", len(ml.sent))
	}
	m := ml.sent[0]
	code := lastCode(t, ml)
	if m.To != "budi@example.com" || m.Subject != "Kode verifikasi WhatsApp Cashflow" {
		t.Fatalf("msg = %+v", m)
	}
	want := "Halo Budi Santoso, nomor +6281200000000 akan dihubungkan ke akun Cashflow Anda. Kirim pesan berikut dari WhatsApp nomor tersebut ke nomor Cashflow: DAFTAR " + code + ". Kode berlaku 24 jam. Abaikan email ini jika Anda tidak memintanya."
	if m.TextBody != want {
		t.Fatalf("body = %q", m.TextBody)
	}
	if l.Status != StatusPending || l.PhoneE164 != "+6281200000000" {
		t.Fatalf("link = %+v", l)
	}
	if strings.Contains(l.VerifyCodeHash, code) || l.VerifyCodeHash != "" {
		t.Fatalf("returned link leaks code material: %+v", l)
	}
	if st.links[l.ID].VerifyCodeHash == "" || st.links[l.ID].VerifyCodeHash == code {
		t.Fatal("stored hash missing or plaintext")
	}
}

func TestRegister_EmailFailureDoesNotLeavePendingLink(t *testing.T) {
	s, st, ml, _ := newSvc()
	ml.err = errors.New("smtp down")
	if _, err := s.Register(context.Background(), phone, "budi@example.com", "ws1", "acc1"); err == nil {
		t.Fatal("want error")
	}
	if _, err := st.FindOpenByPhone(context.Background(), "+6281200000000"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("link left open: %v", err)
	}
	ml.err = nil
	register(t, s) // phone is free again
}

func TestVerify_CorrectCodeActivates(t *testing.T) {
	s, st, ml, _ := newSvc()
	l := register(t, s)
	got, err := s.Verify(context.Background(), "6281200000000", lastCode(t, ml))
	if err != nil || got.Status != StatusActive || got.VerifyCodeHash != "" || got.VerifyExpiresAt != nil {
		t.Fatalf("got %+v err %v", got, err)
	}
	if st.links[l.ID].VerifyCodeHash != "" || st.links[l.ID].VerifyExpiresAt != nil {
		t.Fatal("hash/expiry not cleared in store")
	}
	if _, err := s.Verify(context.Background(), phone, "000000"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("active link must not verify again: %v", err)
	}
	if _, err := s.Verify(context.Background(), "081299999999", "123456"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("unknown: %v", err)
	}
}

func wrong(code string) string {
	if code == "000000" {
		return "000001"
	}
	return "000000"
}

func TestVerify_WrongCodeIncrementsAttempts(t *testing.T) {
	s, st, ml, _ := newSvc()
	l := register(t, s)
	if _, err := s.Verify(context.Background(), phone, wrong(lastCode(t, ml))); !errors.Is(err, ErrCodeInvalid) {
		t.Fatalf("err = %v", err)
	}
	if st.links[l.ID].VerifyAttempts != 1 {
		t.Fatalf("attempts = %d", st.links[l.ID].VerifyAttempts)
	}
}

func TestVerify_FifthWrongLocks(t *testing.T) {
	s, _, ml, _ := newSvc()
	register(t, s)
	code := lastCode(t, ml)
	for i := 0; i < 4; i++ {
		if _, err := s.Verify(context.Background(), phone, wrong(code)); !errors.Is(err, ErrCodeInvalid) {
			t.Fatalf("attempt %d: %v", i, err)
		}
	}
	if _, err := s.Verify(context.Background(), phone, wrong(code)); !errors.Is(err, ErrCodeLocked) {
		t.Fatalf("fifth: %v", err)
	}
	if _, err := s.Verify(context.Background(), phone, code); !errors.Is(err, ErrCodeLocked) {
		t.Fatalf("correct after lock: %v", err)
	}
}

func TestVerify_ConcurrentGuessesAreBounded(t *testing.T) {
	s, _, ml, _ := newSvc()
	register(t, s)
	code := lastCode(t, ml)
	var wg sync.WaitGroup
	var mu sync.Mutex
	invalid := 0
	for i := 0; i < 20; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, err := s.Verify(context.Background(), phone, wrong(code)); errors.Is(err, ErrCodeInvalid) {
				mu.Lock()
				invalid++
				mu.Unlock()
			}
		}()
	}
	wg.Wait()
	if invalid != 4 {
		t.Fatalf("invalid answers = %d, want exactly 4 before lock", invalid)
	}
}

func TestVerify_ExpiredRejected(t *testing.T) {
	s, _, ml, now := newSvc()
	register(t, s)
	code := lastCode(t, ml)
	*now = now.Add(24*time.Hour + time.Second)
	if _, err := s.Verify(context.Background(), phone, code); !errors.Is(err, ErrCodeExpired) {
		t.Fatalf("err = %v", err)
	}
}

func TestVerify_ResendResetsAttemptsAndInvalidatesOldCode(t *testing.T) {
	s, st, ml, _ := newSvc()
	l := register(t, s)
	old := lastCode(t, ml)
	for i := 0; i < 5; i++ {
		s.Verify(context.Background(), phone, wrong(old))
	}
	if err := s.ResendCode(context.Background(), l.ID); err != nil {
		t.Fatal(err)
	}
	if st.links[l.ID].VerifyAttempts != 0 || len(ml.sent) != 2 {
		t.Fatalf("attempts=%d sent=%d", st.links[l.ID].VerifyAttempts, len(ml.sent))
	}
	fresh := lastCode(t, ml)
	if fresh != old {
		if _, err := s.Verify(context.Background(), phone, old); !errors.Is(err, ErrCodeInvalid) {
			t.Fatalf("old code: %v", err)
		}
	}
	if _, err := s.Verify(context.Background(), phone, fresh); err != nil {
		t.Fatalf("fresh: %v", err)
	}
}

func TestDeactivateAndFindOpenByPhone(t *testing.T) {
	s, _, _, _ := newSvc()
	l := register(t, s)
	if got, err := s.FindOpenByPhone(context.Background(), "6281200000000"); err != nil || got.ID != l.ID {
		t.Fatalf("find: %+v %v", got, err)
	}
	if err := s.Deactivate(context.Background(), l.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.FindOpenByPhone(context.Background(), phone); !errors.Is(err, ErrNotFound) {
		t.Fatalf("err = %v", err)
	}
	if err := s.ResendCode(context.Background(), l.ID); err == nil {
		t.Fatal("resend on deactivated must fail")
	}
}

func TestGenerateCodeIsSixDigits(t *testing.T) {
	re := regexp.MustCompile(`^\d{6}$`)
	for i := 0; i < 200; i++ {
		c, err := generateCode()
		if err != nil || !re.MatchString(c) {
			t.Fatalf("code %q err %v", c, err)
		}
	}
}

func TestRegisterAndResend_FailClosedWithoutMailer(t *testing.T) {
	st := newFakeLinkStore()
	now := time.Date(2026, 12, 5, 10, 0, 0, 0, time.UTC)
	s := NewLinkService(st, fakeUsers{}, fakeMembers{}, fakeAccounts{}, nil, func() time.Time { return now })
	if _, err := s.Register(context.Background(), phone, "budi@example.com", "ws1", "acc1"); !errors.Is(err, ErrMailNotConfigured) {
		t.Fatalf("register: %v", err)
	}
	if len(st.links) != 0 {
		t.Fatal("link created without mail")
	}
	st.links["x"] = Link{ID: "x", Status: StatusPending, UserID: "u1", VerifyCodeHash: "h"}
	if err := s.ResendCode(context.Background(), "x"); !errors.Is(err, ErrMailNotConfigured) {
		t.Fatalf("resend: %v", err)
	}
	if st.links["x"].VerifyCodeHash != "h" {
		t.Fatal("resend changed link without mail")
	}
}

func TestResendAfterActivationFails(t *testing.T) {
	s, st, ml, _ := newSvc()
	l := register(t, s)
	if _, err := s.Verify(context.Background(), phone, lastCode(t, ml)); err != nil {
		t.Fatal(err)
	}
	if err := s.ResendCode(context.Background(), l.ID); !errors.Is(err, ErrLinkNotPending) {
		t.Fatalf("err = %v", err)
	}
	if st.links[l.ID].Status != StatusActive {
		t.Fatal("link no longer active")
	}
}
