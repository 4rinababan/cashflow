package admin

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestParseUserQuery(t *testing.T) {
	cases := []struct {
		name, term, page string
		want             UserQuery
		wantErr          bool
	}{
		{"empty is page 1", "", "", UserQuery{Page: 1}, false},
		{"trims the term", "  budi  ", "", UserQuery{Term: "budi", Page: 1}, false},
		{"page number", "x", "3", UserQuery{Term: "x", Page: 3}, false},
		{"max page", "", "1000", UserQuery{Page: 1000}, false},
		{"64 runes allowed", strings.Repeat("é", 64), "", UserQuery{Term: strings.Repeat("é", 64), Page: 1}, false},
		{"65 runes rejected", strings.Repeat("a", 65), "", UserQuery{}, true},
		{"page 0", "", "0", UserQuery{}, true},
		{"negative page", "", "-1", UserQuery{}, true},
		{"page over max", "", "1001", UserQuery{}, true},
		{"page not a number", "", "2abc", UserQuery{}, true},
		{"invalid UTF-8", "\xff", "", UserQuery{}, true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got, err := ParseUserQuery(c.term, c.page)
			if c.wantErr {
				if !errors.Is(err, ErrBadQuery) {
					t.Fatalf("err = %v, want ErrBadQuery", err)
				}
				return
			}
			if err != nil || got != c.want {
				t.Fatalf("got %+v, %v; want %+v", got, err, c.want)
			}
		})
	}
}

func TestLikePatternEscapesWildcards(t *testing.T) {
	if got := likePattern(`50%_a\b`); got != `%50\%\_a\\b%` {
		t.Errorf("likePattern = %q", got)
	}
	if got := likePattern(""); got != "%%" {
		t.Errorf("likePattern(empty) = %q", got)
	}
}

func TestPhonePatternAcceptsLocalForm(t *testing.T) {
	if got := phonePattern("0812-0000 0000"); got != "%+6281200000000%" {
		t.Errorf("phonePattern = %q", got)
	}
	if got := phonePattern("+62812"); got != "%+62812%" {
		t.Errorf("phonePattern = %q", got)
	}
}

func TestMaskPhone(t *testing.T) {
	cases := map[string]string{
		"+6281200000000": "+62812****0000",
		"+1555123":       "+15****",
		"+1":             "****",
		"":               "****",
	}
	for in, want := range cases {
		if got := maskPhone(in); got != want {
			t.Errorf("maskPhone(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestAIProviderFailPercent(t *testing.T) {
	if got := (AIProvider{Calls: 0}).FailPercent(); got != 0 {
		t.Errorf("no calls = %d", got)
	}
	if got := (AIProvider{Calls: 3, Failed: 1}).FailPercent(); got != 33 {
		t.Errorf("1/3 = %d", got)
	}
}

func TestAIOverviewTodayAndChart(t *testing.T) {
	if (AIOverview{}).Today() != (AIDay{}) {
		t.Error("empty overview should have a zero Today")
	}
	o := AIOverview{Days: []AIDay{{Day: "2026-12-06", App: 1}, {Day: "2026-12-07", App: 2, WhatsApp: 3, Failed: 1}}}
	if o.Today().Day != "2026-12-07" {
		t.Errorf("Today = %+v", o.Today())
	}
	chart := o.Chart()
	if len(chart) != 2 || chart[1].Count != 5 || chart[0].Label != "2026-12-06" {
		t.Errorf("Chart = %+v", chart)
	}
}

// A malformed id must be rejected before any query: this Service has no
// pool, so reaching the database would panic.
func TestGetUserRejectsMalformedIDWithoutQuerying(t *testing.T) {
	svc := NewService(nil, nil, "")
	for _, id := range []string{"", "abc", "1; DROP TABLE users", "00000000-0000-0000-0000-00000000000"} {
		if _, err := svc.GetUser(context.Background(), id); !errors.Is(err, ErrUserNotFound) {
			t.Errorf("GetUser(%q) err = %v, want ErrUserNotFound", id, err)
		}
	}
}

func TestUsersPageRejectsBadQueryWith400(t *testing.T) {
	h := UsersPage(NewService(nil, nil, ""))
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/admin/users?page=0", nil))
	if rec.Code != http.StatusBadRequest {
		t.Errorf("status = %d, want 400", rec.Code)
	}
}

func TestUserDetailPageMalformedIDIs404(t *testing.T) {
	mux := http.NewServeMux()
	mux.Handle("GET /admin/users/{id}", UserDetailPage(NewService(nil, nil, "")))
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/admin/users/not-a-uuid", nil))
	if rec.Code != http.StatusNotFound {
		t.Errorf("status = %d, want 404", rec.Code)
	}
}

func TestSecureHeaders(t *testing.T) {
	h := SecureHeaders(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/admin", nil))
	want := map[string]string{
		"X-Frame-Options":        "DENY",
		"X-Content-Type-Options": "nosniff",
		"Cache-Control":          "no-store",
		"Referrer-Policy":        "no-referrer",
	}
	for k, v := range want {
		if got := rec.Header().Get(k); got != v {
			t.Errorf("%s = %q, want %q", k, got, v)
		}
	}
	csp := rec.Header().Get("Content-Security-Policy")
	for _, part := range []string{"default-src 'none'", "frame-ancestors 'none'", "form-action 'self'"} {
		if !strings.Contains(csp, part) {
			t.Errorf("CSP %q lacks %q", csp, part)
		}
	}
}

// The page templates must render every page shape without error, and
// html/template must escape user-controlled text.
func TestPagesRenderAndEscape(t *testing.T) {
	evil := `<script>alert(1)</script>`
	rows := []UserRow{{ID: "00000000-0000-0000-0000-000000000001", Name: evil, Phone: "+6281200000000"}}
	data := []struct {
		name string
		v    any
	}{
		{"users", usersPageData{UserPage: UserPage{Query: UserQuery{Term: evil, Page: 2}, Users: rows, HasNext: true}, PrevPage: 1, NextPage: 3}},
		{"users", usersPageData{UserPage: UserPage{Query: UserQuery{Page: 1}}}},
		{"user", UserDetail{UserRow: rows[0], WorkspaceList: []UserWorkspace{{Name: evil, Role: "owner"}}, PasskeyList: []UserPasskey{{Name: evil}}}},
		{"ai", aiPageData{AIOverview: AIOverview{
			Days:      []AIDay{{Day: "2026-12-07", App: 1}},
			Providers: []AIProvider{{Provider: evil, Calls: 4, Failed: 2}},
			TopUsers:  []AIUser{{UserID: rows[0].ID, Name: evil, Phone: "+6281200000000", Calls: 4}},
		}}},
		{"ai", aiPageData{}},
	}
	for _, d := range data {
		rec := httptest.NewRecorder()
		renderPage(rec, d.name, d.v)
		body := rec.Body.String()
		if !strings.Contains(body, "</html>") {
			t.Errorf("%s: page did not render fully", d.name)
		}
		if strings.Contains(body, evil) {
			t.Errorf("%s: unescaped user text in output", d.name)
		}
	}
}

func TestUserListShowsOnlyMaskedPhones(t *testing.T) {
	rec := httptest.NewRecorder()
	renderPage(rec, "users", usersPageData{UserPage: UserPage{Query: UserQuery{Page: 1}, Users: []UserRow{
		{ID: "00000000-0000-0000-0000-000000000001", Name: "Budi Santoso", Phone: "+6281200000000"},
	}}})
	body := rec.Body.String()
	// html/template writes "+" as "&#43;", so compare without it.
	if strings.Contains(body, "6281200000000") || !strings.Contains(body, "62812****0000") {
		t.Error("the list must show the masked phone, never the full one")
	}
}
