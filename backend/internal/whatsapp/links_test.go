package whatsapp

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"catetin-backend/internal/ledger"
	"catetin-backend/internal/users"
	"catetin-backend/internal/workspaces"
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

type fakeUsers struct{}

var budi = users.User{ID: "u1", Phone: "+6281200000009", Email: "budi@example.com", DisplayName: "Budi Santoso"}

func (fakeUsers) GetByEmail(_ context.Context, e string) (users.User, error) {
	if e == budi.Email {
		return budi, nil
	}
	return users.User{}, users.ErrNotFound
}
func (fakeUsers) GetByPhone(_ context.Context, p string) (users.User, error) {
	if p == budi.Phone {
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

func newSvc() (*LinkService, *fakeLinkStore, *time.Time) {
	st := newFakeLinkStore()
	now := time.Date(2026, 12, 5, 10, 0, 0, 0, time.UTC)
	return NewLinkService(st, fakeUsers{}, fakeMembers{}, fakeAccounts{}, func() time.Time { return now }), st, &now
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
	s, st, _ := newSvc()
	_, err := s.Register(context.Background(), phone, "budi@example.com", "ws2", "acc1")
	if !errors.Is(err, ErrNotWorkspaceMember) || len(st.links) != 0 {
		t.Fatalf("err = %v links=%d", err, len(st.links))
	}
}

func TestRegister_RejectsAccountFromOtherWorkspace(t *testing.T) {
	s, _, _ := newSvc()
	_, err := s.Register(context.Background(), phone, "budi@example.com", "ws1", "accOther")
	if !errors.Is(err, ErrInvalidAccount) {
		t.Fatalf("err = %v", err)
	}
}

func TestRegister_RejectsArchivedAccount(t *testing.T) {
	s, _, _ := newSvc()
	_, err := s.Register(context.Background(), phone, "budi@example.com", "ws1", "accArchived")
	if !errors.Is(err, ErrInvalidAccount) {
		t.Fatalf("err = %v", err)
	}
}

func TestRegister_RejectsTakenPhoneBadPhoneUnknownUser(t *testing.T) {
	s, _, _ := newSvc()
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

func TestRegister_CreatesPendingLinkWithoutTokenMaterial(t *testing.T) {
	s, st, now := newSvc()
	l := register(t, s)
	if l.Status != StatusPending || l.PhoneE164 != "+6281200000000" {
		t.Fatalf("link = %+v", l)
	}
	if l.VerifyCodeHash != "" || l.VerifyExpiresAt != nil {
		t.Fatalf("returned link leaks token material: %+v", l)
	}
	stored := st.links[l.ID]
	if len(stored.VerifyCodeHash) != 64 || stored.VerifyExpiresAt == nil || !stored.VerifyExpiresAt.Equal(now.Add(24*time.Hour)) {
		t.Fatalf("stored = %+v", stored)
	}
}

func TestActivate_PendingLinkBecomesActive(t *testing.T) {
	s, st, _ := newSvc()
	l := register(t, s)
	got, err := s.Activate(context.Background(), "6281200000000")
	if err != nil || got.Status != StatusActive || got.VerifyCodeHash != "" || got.VerifyExpiresAt != nil {
		t.Fatalf("got %+v err %v", got, err)
	}
	if st.links[l.ID].Status != StatusActive || st.links[l.ID].VerifyCodeHash != "" {
		t.Fatalf("stored = %+v", st.links[l.ID])
	}
	if _, err := s.Activate(context.Background(), phone); !errors.Is(err, ErrNotFound) {
		t.Fatalf("second activate: %v", err)
	}
	if _, err := s.Activate(context.Background(), "081299999999"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("unknown phone: %v", err)
	}
}

func TestActivate_ExpiredRejectedUntilRenewed(t *testing.T) {
	s, st, now := newSvc()
	l := register(t, s)
	*now = now.Add(24 * time.Hour)
	if _, err := s.Activate(context.Background(), phone); !errors.Is(err, ErrPendingExpired) {
		t.Fatalf("expired: %v", err)
	}
	if st.links[l.ID].Status != StatusPending {
		t.Fatal("expired activation changed the link")
	}
	if err := s.Renew(context.Background(), l.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Activate(context.Background(), phone); err != nil {
		t.Fatalf("after renew: %v", err)
	}
}

func TestActivate_RemovedMemberRejected(t *testing.T) {
	s, st, _ := newSvc()
	st.links["x"] = Link{ID: "x", PhoneE164: "+6281200000000", UserID: "u1", WorkspaceID: "ws2", Status: StatusPending, VerifyCodeHash: "h", VerifyExpiresAt: ptrTime(time.Date(2026, 12, 6, 0, 0, 0, 0, time.UTC))}
	if _, err := s.Activate(context.Background(), phone); !errors.Is(err, ErrNotWorkspaceMember) {
		t.Fatalf("err = %v", err)
	}
	if st.links["x"].Status != StatusPending {
		t.Fatal("non-member activated")
	}
}

func TestActivate_LosesRaceToRenew(t *testing.T) {
	s, st, _ := newSvc()
	exp := time.Date(2026, 12, 6, 0, 0, 0, 0, time.UTC)
	st.links["x"] = Link{ID: "x", PhoneE164: "+6281200000000", UserID: "u1", WorkspaceID: "ws1", Status: StatusPending, VerifyCodeHash: "old", VerifyExpiresAt: &exp}
	racing := &racingStore{fakeLinkStore: st}
	s.links = racing
	if _, err := s.Activate(context.Background(), phone); !errors.Is(err, ErrLinkStateChanged) {
		t.Fatalf("err = %v", err)
	}
	if st.links["x"].Status != StatusPending {
		t.Fatal("stale activation won")
	}
}

// racingStore renews the link between the read and the compare-and-set.
type racingStore struct{ *fakeLinkStore }

func (r *racingStore) Activate(ctx context.Context, id, h string) error {
	if err := r.fakeLinkStore.ReplaceCode(ctx, id, "new", time.Date(2026, 12, 7, 0, 0, 0, 0, time.UTC)); err != nil {
		return err
	}
	return r.fakeLinkStore.Activate(ctx, id, h)
}

func ptrTime(t time.Time) *time.Time { return &t }

func TestDeactivateAndFindOpenByPhone(t *testing.T) {
	s, _, _ := newSvc()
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
	if err := s.Renew(context.Background(), l.ID); !errors.Is(err, ErrLinkNotPending) {
		t.Fatalf("renew on deactivated: %v", err)
	}
}

func TestRenewAfterActivationFails(t *testing.T) {
	s, st, _ := newSvc()
	l := register(t, s)
	if _, err := s.Activate(context.Background(), phone); err != nil {
		t.Fatal(err)
	}
	if err := s.Renew(context.Background(), l.ID); !errors.Is(err, ErrLinkNotPending) {
		t.Fatalf("err = %v", err)
	}
	if st.links[l.ID].Status != StatusActive {
		t.Fatal("link no longer active")
	}
}

func TestRegister_FindsTheUserByPhoneToo(t *testing.T) {
	s, _, _ := newSvc()
	l, err := s.Register(context.Background(), phone, "0812-0000-0009", "ws1", "acc1")
	if err != nil || l.UserID != budi.ID {
		t.Fatalf("Register by user phone = %+v, %v", l, err)
	}
	if _, err := s.Register(context.Background(), "081200000001", "081299999999", "ws1", "acc1"); !errors.Is(err, ErrUserNotFound) {
		t.Fatalf("unknown phone: %v", err)
	}
	if _, err := s.Register(context.Background(), "081200000001", "bukan nomor", "ws1", "acc1"); !errors.Is(err, ErrUserNotFound) {
		t.Fatalf("malformed identifier: %v", err)
	}
}

func TestCreateActive_LinksTheSignupPhoneActiveRightAway(t *testing.T) {
	s, st, _ := newSvc()
	l, err := s.CreateActive(context.Background(), "+6281200000009", budi.ID, "ws1", "acc1")
	if err != nil {
		t.Fatal(err)
	}
	if l.Status != StatusActive || l.PhoneE164 != "+6281200000009" || l.VerifyCodeHash != "" || l.VerifyExpiresAt != nil {
		t.Fatalf("link = %+v", l)
	}
	if stored := st.links[l.ID]; stored.Status != StatusActive || stored.VerifyCodeHash != "" {
		t.Fatalf("stored = %+v", stored)
	}
	if _, err := s.CreateActive(context.Background(), "+6281200000009", budi.ID, "ws1", "acc1"); !errors.Is(err, ErrPhoneTaken) {
		t.Fatalf("second link for the phone: %v, want ErrPhoneTaken", err)
	}
	if _, err := s.CreateActive(context.Background(), "12", budi.ID, "ws1", "acc1"); !errors.Is(err, ErrInvalidPhone) {
		t.Fatalf("bad phone: %v", err)
	}
}
