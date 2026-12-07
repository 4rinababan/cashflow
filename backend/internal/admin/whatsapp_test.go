package admin

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"catetin-backend/internal/ledger"
	"catetin-backend/internal/users"
	"catetin-backend/internal/whatsapp"
	"catetin-backend/internal/workspaces"
)

const (
	wsID  = "11111111-1111-1111-1111-111111111111"
	accID = "22222222-2222-2222-2222-222222222222"
	lnID  = "33333333-3333-3333-3333-333333333333"
)

type fakeLinks struct{ registered, renewed, deactivated int }

func (f *fakeLinks) List(context.Context) ([]whatsapp.Link, error) {
	return []whatsapp.Link{{ID: lnID, PhoneE164: "+6281200000000", UserID: "u1", Status: whatsapp.StatusPending, VerifyCodeHash: "HASHSECRET", CreatedAt: time.Now()}}, nil
}
func (f *fakeLinks) Register(context.Context, string, string, string, string) (whatsapp.Link, error) {
	f.registered++
	return whatsapp.Link{}, nil
}
func (f *fakeLinks) Renew(context.Context, string) error      { f.renewed++; return nil }
func (f *fakeLinks) Deactivate(context.Context, string) error { f.deactivated++; return nil }

type fakeDir struct{}

func (fakeDir) GetByEmail(context.Context, string) (users.User, error) {
	return users.User{ID: "u1", Email: "budi@example.com"}, nil
}
func (fakeDir) GetByPhone(context.Context, string) (users.User, error) {
	return users.User{ID: "u1", Email: "budi@example.com"}, nil
}
func (fakeDir) GetByID(context.Context, string) (users.User, error) {
	return users.User{ID: "u1", Email: "budi@example.com"}, nil
}
func (fakeDir) ListWorkspacesForUser(context.Context, string) ([]workspaces.WorkspaceWithRole, error) {
	return []workspaces.WorkspaceWithRole{{Workspace: workspaces.Workspace{ID: wsID, Name: "Pribadi"}}}, nil
}
func (fakeDir) ListAccounts(context.Context, string) ([]ledger.AccountBalance, error) {
	return []ledger.AccountBalance{{Account: ledger.Account{ID: accID, Name: "Kas"}}}, nil
}

type fakeUsage struct{}

func (fakeUsage) WhatsAppUsage(context.Context) (WhatsAppUsage, error) { return WhatsAppUsage{}, nil }

func newMux() (*http.ServeMux, *fakeLinks) {
	fl := &fakeLinks{}
	h := NewWhatsAppHandler(WhatsAppDeps{Links: fl, Users: fakeDir{}, Workspaces: fakeDir{}, Accounts: fakeDir{}, Usage: fakeUsage{}})
	mux := http.NewServeMux()
	mux.Handle("GET /admin/whatsapp", h.Page())
	mux.Handle("POST /admin/whatsapp/links", h.CreateLink())
	mux.Handle("POST /admin/whatsapp/links/{id}/renew", h.Renew())
	mux.Handle("POST /admin/whatsapp/links/{id}/deactivate", h.Deactivate())
	return mux, fl
}

func getPage(t *testing.T, mux http.Handler, query string) (*httptest.ResponseRecorder, *http.Cookie) {
	t.Helper()
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest("GET", "/admin/whatsapp"+query, nil))
	for _, c := range rec.Result().Cookies() {
		if c.Name == csrfCookie {
			return rec, c
		}
	}
	t.Fatal("no csrf cookie")
	return nil, nil
}

func post(mux http.Handler, path string, form url.Values, cookie *http.Cookie) *httptest.ResponseRecorder {
	req := httptest.NewRequest("POST", path, strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	if cookie != nil {
		req.AddCookie(cookie)
	}
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	return rec
}

func TestAdminWhatsApp_RequiresCSRFToken(t *testing.T) {
	mux, fl := newMux()
	_, cookie := getPage(t, mux, "")
	create := url.Values{"phone": {"0812"}, "user": {"budi@example.com"}, "account": {wsID + "|" + accID}}
	paths := map[string]url.Values{
		"/admin/whatsapp/links":                         create,
		"/admin/whatsapp/links/" + lnID + "/renew":      {},
		"/admin/whatsapp/links/" + lnID + "/deactivate": {},
	}
	for path, form := range paths {
		if rec := post(mux, path, form, cookie); rec.Code != 403 { // no field
			t.Errorf("%s without field = %d", path, rec.Code)
		}
		if rec := post(mux, path, form, nil); rec.Code != 403 { // no cookie
			t.Errorf("%s without cookie = %d", path, rec.Code)
		}
		bad := url.Values{csrfField: {"wrong"}}
		for k, v := range form {
			bad[k] = v
		}
		if rec := post(mux, path, bad, cookie); rec.Code != 403 {
			t.Errorf("%s mismatch = %d", path, rec.Code)
		}
	}
	if fl.registered+fl.renewed+fl.deactivated != 0 {
		t.Fatal("action ran without CSRF")
	}
	for path, form := range paths {
		ok := url.Values{csrfField: {cookie.Value}}
		for k, v := range form {
			ok[k] = v
		}
		rec := post(mux, path, ok, cookie)
		if rec.Code != 303 || !strings.HasPrefix(rec.Header().Get("Location"), "/admin/whatsapp?flash=") {
			t.Errorf("%s valid = %d %q", path, rec.Code, rec.Header().Get("Location"))
		}
	}
	if fl.registered != 1 || fl.renewed != 1 || fl.deactivated != 1 {
		t.Fatalf("calls = %+v", fl)
	}
}

func TestAdminWhatsApp_CookieAttributes(t *testing.T) {
	mux, _ := newMux()
	_, c := getPage(t, mux, "")
	if c.Path != "/admin" || c.SameSite != http.SameSiteStrictMode || c.Secure {
		t.Fatalf("cookie = %+v", c)
	}
	rec := httptest.NewRecorder()
	req := httptest.NewRequest("GET", "/admin/whatsapp", nil)
	req.Header.Set("X-Forwarded-Proto", "https")
	mux.ServeHTTP(rec, req)
	if !rec.Result().Cookies()[0].Secure {
		t.Fatal("cookie not Secure over https")
	}
}

func TestAdminWhatsApp_ResponseNeverContainsTokenHash(t *testing.T) {
	mux, _ := newMux()
	rec, _ := getPage(t, mux, "?user=budi@example.com&flash=created")
	body := rec.Body.String()
	if strings.Contains(body, "HASHSECRET") {
		t.Error("page contains the token hash")
	}
	for _, want := range []string{"6281200000000", "Pribadi / Kas", "Belum ada pemakaian", "Nomor didaftarkan", "DAFTAR"} {
		if !strings.Contains(body, want) {
			t.Errorf("page missing %q", want)
		}
	}
}

func TestAdminWhatsApp_FlashIsFixedKeyNotReflected(t *testing.T) {
	mux, _ := newMux()
	rec, _ := getPage(t, mux, "?flash=%3Cscript%3Ealert(1)%3C/script%3E")
	if strings.Contains(rec.Body.String(), "<script>alert") {
		t.Fatal("flash text reflected")
	}
}

func TestAdminWhatsApp_RegisterErrorsReturn400(t *testing.T) {
	fl := &errLinks{err: whatsapp.ErrInvalidPhone}
	h := NewWhatsAppHandler(WhatsAppDeps{Links: fl, Users: fakeDir{}, Workspaces: fakeDir{}, Accounts: fakeDir{}, Usage: fakeUsage{}})
	mux := http.NewServeMux()
	mux.Handle("GET /admin/whatsapp", h.Page())
	mux.Handle("POST /admin/whatsapp/links", h.CreateLink())
	_, cookie := getPage(t, mux, "")
	rec := post(mux, "/admin/whatsapp/links", url.Values{csrfField: {cookie.Value}, "phone": {"1"}, "user": {"budi@example.com"}, "account": {wsID + "|" + accID}}, cookie)
	if rec.Code != 400 {
		t.Fatalf("code = %d", rec.Code)
	}
}

type errLinks struct {
	fakeLinks
	err error
}

func (e *errLinks) Register(context.Context, string, string, string, string) (whatsapp.Link, error) {
	return whatsapp.Link{}, e.err
}

func TestSummariseUsage(t *testing.T) {
	u := summariseUsage([]usageCell{
		{"2026-12-04", "gemini", "ok", 2}, {"2026-12-05", "workers-ai-text", "ok", 3},
		{"2026-12-05", "gemini", "failed", 1},
	})
	if u.Failures != 1 || len(u.Days) != 2 || u.Days[0].Day != "2026-12-05" || u.Days[0].Count != 4 {
		t.Fatalf("days %+v failures %d", u.Days, u.Failures)
	}
	if len(u.Providers) != 2 || u.Providers[0].Provider != "gemini" || u.Providers[0].Count != 3 {
		t.Fatalf("providers %+v", u.Providers)
	}
}

func TestAdminWhatsApp_UnexpectedErrorIs500(t *testing.T) {
	fl := &errLinks{err: errors.New("db down")}
	h := NewWhatsAppHandler(WhatsAppDeps{Links: fl, Users: fakeDir{}, Workspaces: fakeDir{}, Accounts: fakeDir{}, Usage: fakeUsage{}})
	mux := http.NewServeMux()
	mux.Handle("GET /admin/whatsapp", h.Page())
	mux.Handle("POST /admin/whatsapp/links", h.CreateLink())
	_, cookie := getPage(t, mux, "")
	rec := post(mux, "/admin/whatsapp/links", url.Values{csrfField: {cookie.Value}, "phone": {"0812"}, "user": {"budi@example.com"}, "account": {wsID + "|" + accID}}, cookie)
	if rec.Code != 500 || !strings.Contains(rec.Body.String(), "Terjadi kesalahan server") || strings.Contains(rec.Body.String(), "db down") {
		t.Fatalf("code %d body %q", rec.Code, rec.Body.String())
	}
}
