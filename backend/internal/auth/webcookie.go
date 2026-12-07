package auth

import (
	"net/http"
	"time"
)

// The browser app (catetin.online, same origin as the API under /api) never
// sees its refresh token: it asks for cookie mode with WebClientHeader, and
// the token travels only in an HttpOnly cookie script cannot read. Mobile
// clients send no header and keep getting the token in the body.
//
// The cookie is SameSite=Strict, and the endpoints that read it also require
// the header, which a cross-site form or link cannot set: two independent
// CSRF guards.
const (
	WebClientHeader = "X-Catetin-Client"
	webClientValue  = "web"
	// __Host- pins the cookie to this exact host, Secure, Path=/.
	refreshCookieName = "__Host-catetin_rt"
)

// isWebClient reports a request from the browser app.
func isWebClient(r *http.Request) bool {
	return r.Header.Get(WebClientHeader) == webClientValue
}

func setRefreshCookie(w http.ResponseWriter, token string) {
	http.SetCookie(w, &http.Cookie{
		Name:     refreshCookieName,
		Value:    token,
		Path:     "/",
		MaxAge:   int(RefreshTokenTTL / time.Second),
		HttpOnly: true,
		Secure:   true,
		SameSite: http.SameSiteStrictMode,
	})
}

func clearRefreshCookie(w http.ResponseWriter) {
	http.SetCookie(w, &http.Cookie{
		Name:     refreshCookieName,
		Value:    "",
		Path:     "/",
		MaxAge:   -1,
		HttpOnly: true,
		Secure:   true,
		SameSite: http.SameSiteStrictMode,
	})
}

// refreshTokenFrom returns the refresh token a request presents: the cookie
// for the browser app, the body field otherwise. Never both, so a web
// request cannot fall back to a token smuggled in the body.
func refreshTokenFrom(r *http.Request, bodyToken string) string {
	if !isWebClient(r) {
		return bodyToken
	}
	c, err := r.Cookie(refreshCookieName)
	if err != nil {
		return ""
	}
	return c.Value
}
