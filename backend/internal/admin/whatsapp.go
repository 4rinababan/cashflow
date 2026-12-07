package admin

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"errors"
	"html/template"
	"log/slog"
	"net/http"
	"net/url"
	"regexp"
	"strings"

	"catetin-backend/internal/ledger"
	"catetin-backend/internal/whatsapp"
	"catetin-backend/internal/workspaces"
)

const (
	csrfCookie = "admin_csrf"
	csrfField  = "csrf_token"
	adminPage  = "/admin/whatsapp"
)

// WhatsAppLinks is the part of whatsapp.LinkService the page drives.
type WhatsAppLinks interface {
	List(ctx context.Context) ([]whatsapp.Link, error)
	Register(ctx context.Context, rawPhone, userIdent, workspaceID, defaultAccountID string) (whatsapp.Link, error)
	Renew(ctx context.Context, linkID string) error
	Deactivate(ctx context.Context, linkID string) error
}

type WorkspaceLister interface {
	ListWorkspacesForUser(ctx context.Context, userID string) ([]workspaces.WorkspaceWithRole, error)
}

type AccountLister interface {
	ListAccounts(ctx context.Context, workspaceID string) ([]ledger.AccountBalance, error)
}

type UsageSource interface {
	WhatsAppUsage(ctx context.Context) (WhatsAppUsage, error)
}

// WhatsAppDeps are the collaborators of the WhatsApp admin page.
type WhatsAppDeps struct {
	Links      WhatsAppLinks
	Users      whatsapp.UserLookup
	Workspaces WorkspaceLister
	Accounts   AccountLister
	Usage      UsageSource
}

// WhatsAppHandler serves the number-link admin page. Mount every handler
// behind RequireBasicAuth; because browsers resend basic-auth credentials
// automatically, every POST also needs the double-submit CSRF token.
type WhatsAppHandler struct{ d WhatsAppDeps }

func NewWhatsAppHandler(d WhatsAppDeps) *WhatsAppHandler { return &WhatsAppHandler{d: d} }

// flash messages are chosen by fixed key; the query string never carries text.
var flashMessages = map[string]string{
	"created":         "Nomor didaftarkan. Minta pengguna mengirim DAFTAR dari nomor itu dalam 24 jam.",
	"renewed":         "Batas waktu DAFTAR diperpanjang 24 jam.",
	"deactivated":     "Link dinonaktifkan.",
	"invalid_phone":   "Nomor telepon tidak valid.",
	"phone_taken":     "Nomor sudah terhubung.",
	"unknown_user":    "Pengguna tidak ditemukan (cek nomor HP atau email).",
	"not_member":      "Pengguna bukan anggota workspace itu.",
	"invalid_account": "Akun tidak valid atau diarsipkan.",
	"bad_request":     "Isian tidak valid.",
	"not_found":       "Link tidak ditemukan.",
	"not_pending":     "Link ini tidak sedang menunggu DAFTAR.",
	"internal_error":  "Terjadi kesalahan server; coba lagi.",
	"error":           "Terjadi kesalahan.",
}

var uuidRe = regexp.MustCompile(`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`)

type linkRow struct {
	whatsapp.Link
	UserLabel string
}

type accountOption struct{ Value, Label string }

type pageData struct {
	CSRF     string
	Flash    string
	FlashErr bool
	User     string
	Options  []accountOption
	Links    []linkRow
	Usage    WhatsAppUsage
}

// Page renders the list, the registration form and the usage stats.
func (h *WhatsAppHandler) Page() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h.render(w, r, http.StatusOK, r.URL.Query().Get("flash"), r.URL.Query().Get("user"))
	})
}

func (h *WhatsAppHandler) render(w http.ResponseWriter, r *http.Request, status int, flashKey, userIdent string) {
	ctx := r.Context()
	data := pageData{CSRF: ensureCSRF(w, r), User: strings.TrimSpace(userIdent)}
	if msg, ok := flashMessages[flashKey]; ok {
		data.Flash, data.FlashErr = msg, status >= 400
	}
	if data.User != "" {
		data.Options = h.optionsFor(ctx, data.User)
	}
	links, err := h.d.Links.List(ctx)
	if err != nil {
		h.fail(w, "list whatsapp links", err)
		return
	}
	labels := map[string]string{}
	for _, l := range links {
		label, ok := labels[l.UserID]
		if !ok {
			if u, err := h.d.Users.GetByID(ctx, l.UserID); err == nil {
				label = u.DisplayName + " (" + u.Phone + ")"
			}
			labels[l.UserID] = label
		}
		data.Links = append(data.Links, linkRow{Link: l, UserLabel: label})
	}
	if data.Usage, err = h.d.Usage.WhatsAppUsage(ctx); err != nil {
		h.fail(w, "whatsapp usage stats", err)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	if err := whatsappTemplate.Execute(w, data); err != nil {
		slog.Error("render whatsapp admin page", "error", err)
	}
}

func (h *WhatsAppHandler) optionsFor(ctx context.Context, userIdent string) []accountOption {
	u, err := whatsapp.FindUser(ctx, h.d.Users, userIdent)
	if err != nil {
		return nil
	}
	wss, err := h.d.Workspaces.ListWorkspacesForUser(ctx, u.ID)
	if err != nil {
		return nil
	}
	var opts []accountOption
	for _, ws := range wss {
		accs, err := h.d.Accounts.ListAccounts(ctx, ws.ID)
		if err != nil {
			continue
		}
		for _, a := range accs {
			if a.ArchivedAt == nil {
				opts = append(opts, accountOption{Value: ws.ID + "|" + a.ID, Label: ws.Name + " / " + a.Name})
			}
		}
	}
	return opts
}

func (h *WhatsAppHandler) fail(w http.ResponseWriter, what string, err error) {
	slog.Error("whatsapp admin: "+what, "error", err)
	http.Error(w, "internal error", http.StatusInternalServerError)
}

// CreateLink handles POST /admin/whatsapp/links.
func (h *WhatsAppHandler) CreateLink() http.Handler {
	return requireCSRF(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ident := strings.TrimSpace(r.PostFormValue("user"))
		ws, acc, ok := strings.Cut(r.PostFormValue("account"), "|")
		if !ok || !uuidRe.MatchString(ws) || !uuidRe.MatchString(acc) {
			h.render(w, r, http.StatusBadRequest, "bad_request", ident)
			return
		}
		_, err := h.d.Links.Register(r.Context(), r.PostFormValue("phone"), ident, ws, acc)
		switch {
		case err == nil:
			redirectFlash(w, r, "created")
		case errors.Is(err, whatsapp.ErrInvalidPhone):
			h.render(w, r, http.StatusBadRequest, "invalid_phone", ident)
		case errors.Is(err, whatsapp.ErrUserNotFound):
			h.render(w, r, http.StatusBadRequest, "unknown_user", ident)
		case errors.Is(err, whatsapp.ErrNotWorkspaceMember):
			h.render(w, r, http.StatusBadRequest, "not_member", ident)
		case errors.Is(err, whatsapp.ErrInvalidAccount):
			h.render(w, r, http.StatusBadRequest, "invalid_account", ident)
		case errors.Is(err, whatsapp.ErrPhoneTaken):
			h.render(w, r, http.StatusConflict, "phone_taken", ident)
		default:
			slog.Error("whatsapp admin: register link", "error", err)
			h.render(w, r, http.StatusInternalServerError, "internal_error", ident)
		}
	}))
}

// Renew handles POST /admin/whatsapp/links/{id}/renew.
func (h *WhatsAppHandler) Renew() http.Handler {
	return h.linkAction("renewed", h.d.Links.Renew)
}

// Deactivate handles POST /admin/whatsapp/links/{id}/deactivate.
func (h *WhatsAppHandler) Deactivate() http.Handler {
	return h.linkAction("deactivated", h.d.Links.Deactivate)
}

func (h *WhatsAppHandler) linkAction(okKey string, act func(context.Context, string) error) http.Handler {
	return requireCSRF(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		id := r.PathValue("id")
		if !uuidRe.MatchString(id) {
			h.render(w, r, http.StatusBadRequest, "bad_request", "")
			return
		}
		switch err := act(r.Context(), id); {
		case err == nil:
			redirectFlash(w, r, okKey)
		case errors.Is(err, whatsapp.ErrNotFound):
			h.render(w, r, http.StatusNotFound, "not_found", "")
		case errors.Is(err, whatsapp.ErrLinkNotPending):
			h.render(w, r, http.StatusConflict, "not_pending", "")
		default:
			slog.Error("whatsapp admin: link action", "action", okKey, "error", err)
			h.render(w, r, http.StatusInternalServerError, "internal_error", "")
		}
	}))
}

func redirectFlash(w http.ResponseWriter, r *http.Request, key string) {
	http.Redirect(w, r, adminPage+"?flash="+url.QueryEscape(key), http.StatusSeeOther)
}

// ensureCSRF returns the request's CSRF token, issuing a fresh random one in
// a cookie when there is none. Double-submit: the same value is embedded in
// each form, and a POST must present both and they must match.
func ensureCSRF(w http.ResponseWriter, r *http.Request) string {
	if c, err := r.Cookie(csrfCookie); err == nil && len(c.Value) == 43 {
		return c.Value
	}
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		panic("crypto/rand unavailable: " + err.Error())
	}
	tok := base64.RawURLEncoding.EncodeToString(b)
	http.SetCookie(w, &http.Cookie{
		Name: csrfCookie, Value: tok, Path: "/admin", SameSite: http.SameSiteStrictMode,
		Secure: r.TLS != nil || r.Header.Get("X-Forwarded-Proto") == "https",
	})
	return tok
}

func requireCSRF(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c, err := r.Cookie(csrfCookie)
		field := r.PostFormValue(csrfField)
		if err != nil || c.Value == "" || field == "" ||
			subtle.ConstantTimeCompare([]byte(c.Value), []byte(field)) != 1 {
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}
		next.ServeHTTP(w, r)
	})
}

var whatsappTemplate = template.Must(template.New("whatsapp").Parse(`<!doctype html>
<html lang="id">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<meta name="robots" content="noindex, nofollow">
<title>Catetin — WhatsApp</title>
<style>
  body { background:#101512; color:#e7ece7; margin:0; padding:24px; font:14px ui-sans-serif,system-ui,sans-serif; }
  section { background:#171e1a; border:1px solid #2a332c; border-radius:10px; padding:20px; margin-bottom:20px; }
  h1 { font-size:1.3rem; margin:0 0 16px; } h2 { font-size:.95rem; color:#93a397; margin:0 0 12px; text-transform:uppercase; }
  table { width:100%; border-collapse:collapse; } th { text-align:left; color:#93a397; padding:6px 8px; border-bottom:1px solid #2a332c; }
  td { padding:6px 8px; border-bottom:1px solid #2a332c; } .empty { color:#93a397; }
  .flash { padding:10px 14px; border-radius:8px; background:#1f3a30; margin-bottom:16px; } .flash.err { background:#4a2a24; }
  input, select, button { font:inherit; padding:6px 10px; margin:2px 6px 2px 0; } form.inline { display:inline; }
  ` + adminNavStyle + `
</style>
</head>
<body>
` + adminNav + `
<h1>WhatsApp — nomor terdaftar</h1>
{{if .Flash}}<div class="flash{{if .FlashErr}} err{{end}}">{{.Flash}}</div>{{end}}

<section>
  <h2>Daftarkan nomor</h2>
  <form method="get" action="/admin/whatsapp">
    <input type="text" name="user" placeholder="nomor HP atau email pengguna" value="{{.User}}" required>
    <button type="submit">Muat workspace &amp; akun</button>
  </form>
  {{if .Options}}
  <form method="post" action="/admin/whatsapp/links">
    <input type="hidden" name="csrf_token" value="{{.CSRF}}">
    <input type="hidden" name="user" value="{{.User}}">
    <input type="text" name="phone" placeholder="0812…" required>
    <select name="account" required>{{range .Options}}<option value="{{.Value}}">{{.Label}}</option>{{end}}</select>
    <button type="submit">Daftarkan</button>
  </form>
  {{else if .User}}<p class="empty">Pengguna tidak ditemukan atau tidak punya akun aktif.</p>{{end}}
</section>

<section>
  <h2>Link</h2>
  {{if .Links}}
  <table>
    <thead><tr><th>Nomor</th><th>Pengguna</th><th>Status</th><th>Dibuat</th><th></th></tr></thead>
    <tbody>
    {{range .Links}}
    <tr>
      <td>{{.PhoneE164}}</td><td>{{.UserLabel}}</td><td>{{.Status}}</td><td>{{.CreatedAt.Format "2006-01-02 15:04"}}</td>
      <td>
        {{if eq (printf "%s" .Status) "pending"}}
        <form class="inline" method="post" action="/admin/whatsapp/links/{{.ID}}/renew"><input type="hidden" name="csrf_token" value="{{$.CSRF}}"><button type="submit">Perpanjang 24 jam</button></form>
        {{end}}
        {{if ne (printf "%s" .Status) "deactivated"}}
        <form class="inline" method="post" action="/admin/whatsapp/links/{{.ID}}/deactivate"><input type="hidden" name="csrf_token" value="{{$.CSRF}}"><button type="submit">Nonaktifkan</button></form>
        {{end}}
      </td>
    </tr>
    {{end}}
    </tbody>
  </table>
  {{else}}<p class="empty">Belum ada nomor terdaftar.</p>{{end}}
</section>

<section>
  <h2>Pemakaian AI WhatsApp (14 hari)</h2>
  {{if .Usage.Days}}
  <p>Gagal: {{.Usage.Failures}}</p>
  <table><thead><tr><th>Hari</th><th>Pesan</th></tr></thead><tbody>
  {{range .Usage.Days}}<tr><td>{{.Day}}</td><td>{{.Count}}</td></tr>{{end}}
  </tbody></table>
  <table><thead><tr><th>Provider</th><th>Panggilan</th></tr></thead><tbody>
  {{range .Usage.Providers}}<tr><td>{{.Provider}}</td><td>{{.Count}}</td></tr>{{end}}
  </tbody></table>
  {{else}}<p class="empty">Belum ada pemakaian.</p>{{end}}
</section>
</body>
</html>
`))
