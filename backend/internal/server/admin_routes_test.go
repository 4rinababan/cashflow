package server

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"catetin-backend/internal/admin"
)

func adminTestDeps() Deps {
	deps := newTestDeps(fakePinger{})
	deps.AdminService = admin.NewService(nil, nil, "")
	deps.AdminUser = "operator"
	deps.AdminPassword = "test-admin-password"
	return deps
}

func TestRouter_AdminRoutesAbsentWhenNotConfigured(t *testing.T) {
	router := NewRouter(newTestDeps(fakePinger{}))
	for _, path := range []string{"/admin", "/admin/users", "/admin/ai"} {
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
		if rec.Code != http.StatusNotFound {
			t.Errorf("%s: status = %d, want 404 when admin is not configured", path, rec.Code)
		}
	}
}

func TestRouter_AdminPagesRequireBasicAuthAndCarrySecureHeaders(t *testing.T) {
	router := NewRouter(adminTestDeps())
	for _, path := range []string{"/admin", "/admin/users", "/admin/users/00000000-0000-0000-0000-000000000001", "/admin/ai"} {
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodGet, path, nil)
		req.SetBasicAuth("operator", "wrong")
		router.ServeHTTP(rec, req)
		if rec.Code != http.StatusUnauthorized {
			t.Errorf("%s: status = %d, want 401", path, rec.Code)
		}
		if rec.Header().Get("X-Frame-Options") != "DENY" || rec.Header().Get("Cache-Control") != "no-store" {
			t.Errorf("%s: admin headers missing on 401", path)
		}
	}
}

// Validation runs after auth: a signed-in operator with a bad page gets 400,
// and a malformed user id gets 404, both without touching the database
// (this AdminService has no pool).
func TestRouter_AdminValidatesInputAfterAuth(t *testing.T) {
	router := NewRouter(adminTestDeps())
	cases := map[string]int{
		"/admin/users?page=abc":   http.StatusBadRequest,
		"/admin/users/not-a-uuid": http.StatusNotFound,
	}
	for path, want := range cases {
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodGet, path, nil)
		req.SetBasicAuth("operator", "test-admin-password")
		router.ServeHTTP(rec, req)
		if rec.Code != want {
			t.Errorf("%s: status = %d, want %d", path, rec.Code, want)
		}
	}
}

func TestRouter_AdminIsRateLimitedBeforeThePasswordCheck(t *testing.T) {
	router := NewRouter(adminTestDeps())
	var last int
	for i := 0; i < 21; i++ {
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodGet, "/admin", nil)
		req.SetBasicAuth("operator", "guess")
		router.ServeHTTP(rec, req)
		last = rec.Code
		if i < 20 && rec.Code != http.StatusUnauthorized {
			t.Fatalf("request %d: status = %d, want 401 within the burst", i+1, rec.Code)
		}
	}
	if last != http.StatusTooManyRequests {
		t.Errorf("21st guess: status = %d, want 429", last)
	}
}
