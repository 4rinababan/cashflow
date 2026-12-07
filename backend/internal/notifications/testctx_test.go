package notifications

import (
	"context"
	"net/http"
	"net/http/httptest"

	"catetin-backend/internal/auth"
)

// withUser returns ctx carrying userID exactly as auth.RequireAuth sets it,
// by running a request through the real middleware with a real token.
func withUser(ctx context.Context, userID string) context.Context {
	issuer := auth.NewTokenIssuer("notifications-test-key")
	token, _, err := issuer.IssueAccessToken(userID)
	if err != nil {
		panic(err)
	}
	var out context.Context
	h := auth.RequireAuth(issuer)(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) { out = r.Context() }))
	req := httptest.NewRequest(http.MethodGet, "/", nil).WithContext(ctx)
	req.Header.Set("Authorization", "Bearer "+token)
	h.ServeHTTP(httptest.NewRecorder(), req)
	if out == nil {
		panic("RequireAuth rejected the test token")
	}
	return out
}
