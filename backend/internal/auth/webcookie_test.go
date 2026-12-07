package auth

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func webLogin(t *testing.T, svc *Service, web bool) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, "/auth/login",
		strings.NewReader(`{"identifier":"budi@example.com","password":"correct-horse"}`))
	if web {
		req.Header.Set(WebClientHeader, "web")
	}
	rec := httptest.NewRecorder()
	LoginHandler(svc).ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("login: status %d body %s", rec.Code, rec.Body)
	}
	return rec
}

func refreshCookie(t *testing.T, rec *httptest.ResponseRecorder) *http.Cookie {
	t.Helper()
	for _, c := range rec.Result().Cookies() {
		if c.Name == refreshCookieName {
			return c
		}
	}
	return nil
}

func bodyRefreshToken(t *testing.T, rec *httptest.ResponseRecorder) string {
	t.Helper()
	var body struct {
		AccessToken  string `json:"accessToken"`
		RefreshToken string `json:"refreshToken"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if body.AccessToken == "" {
		t.Fatal("no access token in body")
	}
	return body.RefreshToken
}

func newCookieTestService(t *testing.T) *Service {
	t.Helper()
	svc, _, _ := newTestService()
	if _, err := testRegister(svc, context.Background(), "budi@example.com", "correct-horse", "Budi Santoso"); err != nil {
		t.Fatal(err)
	}
	return svc
}

func TestWebLogin_PutsRefreshTokenOnlyInAHardenedCookie(t *testing.T) {
	rec := webLogin(t, newCookieTestService(t), true)
	if tok := bodyRefreshToken(t, rec); tok != "" {
		t.Fatal("web response body must not carry the refresh token")
	}
	c := refreshCookie(t, rec)
	if c == nil || c.Value == "" {
		t.Fatal("no refresh cookie")
	}
	if !c.HttpOnly || !c.Secure || c.SameSite != http.SameSiteStrictMode || c.Path != "/" || c.MaxAge <= 0 {
		t.Fatalf("cookie not hardened: %+v", c)
	}
}

func TestMobileLogin_KeepsRefreshTokenInBodyAndSetsNoCookie(t *testing.T) {
	rec := webLogin(t, newCookieTestService(t), false)
	if bodyRefreshToken(t, rec) == "" {
		t.Fatal("mobile body must carry the refresh token")
	}
	if refreshCookie(t, rec) != nil {
		t.Fatal("mobile login must not set a cookie")
	}
}

func refreshReq(web bool, cookie *http.Cookie, body string) *http.Request {
	req := httptest.NewRequest(http.MethodPost, "/auth/refresh", strings.NewReader(body))
	if web {
		req.Header.Set(WebClientHeader, "web")
	}
	if cookie != nil {
		req.AddCookie(&http.Cookie{Name: cookie.Name, Value: cookie.Value})
	}
	return req
}

func TestWebRefresh_RotatesTheCookie(t *testing.T) {
	svc := newCookieTestService(t)
	first := refreshCookie(t, webLogin(t, svc, true))

	rec := httptest.NewRecorder()
	RefreshHandler(svc).ServeHTTP(rec, refreshReq(true, first, `{}`))
	if rec.Code != http.StatusOK {
		t.Fatalf("refresh: %d %s", rec.Code, rec.Body)
	}
	next := refreshCookie(t, rec)
	if next == nil || next.Value == "" || next.Value == first.Value {
		t.Fatal("refresh must set a new cookie")
	}
	if bodyRefreshToken(t, rec) != "" {
		t.Fatal("refresh body must not carry the token for web")
	}

	// The rotated-out token is dead.
	rec = httptest.NewRecorder()
	RefreshHandler(svc).ServeHTTP(rec, refreshReq(true, first, `{}`))
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("replayed cookie: want 401, got %d", rec.Code)
	}
}

func TestWebRefresh_RequiresTheHeaderToReadTheCookie(t *testing.T) {
	svc := newCookieTestService(t)
	c := refreshCookie(t, webLogin(t, svc, true))

	// A cross-site request can carry cookies (if SameSite ever failed) but
	// not the custom header: without it the cookie is ignored.
	rec := httptest.NewRecorder()
	RefreshHandler(svc).ServeHTTP(rec, refreshReq(false, c, `{}`))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("want 400 without header, got %d", rec.Code)
	}
}

func TestWebRefresh_IgnoresATokenInTheBody(t *testing.T) {
	svc := newCookieTestService(t)
	mobileToken := bodyRefreshToken(t, webLogin(t, svc, false))

	rec := httptest.NewRecorder()
	RefreshHandler(svc).ServeHTTP(rec, refreshReq(true, nil, `{"refreshToken":"`+mobileToken+`"}`))
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("web refresh without cookie: want 401, got %d", rec.Code)
	}
}

func TestWebLogout_RevokesAndClearsTheCookie(t *testing.T) {
	svc := newCookieTestService(t)
	c := refreshCookie(t, webLogin(t, svc, true))

	req := httptest.NewRequest(http.MethodPost, "/auth/logout", strings.NewReader(`{}`))
	req.Header.Set(WebClientHeader, "web")
	req.AddCookie(&http.Cookie{Name: c.Name, Value: c.Value})
	rec := httptest.NewRecorder()
	LogoutHandler(svc).ServeHTTP(rec, req)
	if rec.Code != http.StatusNoContent {
		t.Fatalf("logout: %d %s", rec.Code, rec.Body)
	}
	if cleared := refreshCookie(t, rec); cleared == nil || cleared.MaxAge >= 0 {
		t.Fatal("logout must clear the cookie")
	}

	rec = httptest.NewRecorder()
	RefreshHandler(svc).ServeHTTP(rec, refreshReq(true, c, `{}`))
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("revoked cookie: want 401, got %d", rec.Code)
	}
}
