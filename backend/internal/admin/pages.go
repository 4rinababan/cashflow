package admin

import (
	"errors"
	"html/template"
	"log/slog"
	"net/http"
)

// SecureHeaders sets the response headers every /admin response carries: no
// framing, no caching (the pages hold personal data), no indexing, and a CSP
// that allows nothing but the pages' own inline CSS and same-origin forms.
func SecureHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'; img-src 'self' data:; form-action 'self'; frame-ancestors 'none'; base-uri 'none'")
		h.Set("X-Frame-Options", "DENY")
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Referrer-Policy", "no-referrer")
		h.Set("Cache-Control", "no-store")
		h.Set("X-Robots-Tag", "noindex, nofollow")
		next.ServeHTTP(w, r)
	})
}

// serverError logs the real error and answers with a generic 500, so no
// database detail ever reaches the browser.
func serverError(w http.ResponseWriter, what string, err error) {
	slog.Error("admin: "+what, "error", err)
	http.Error(w, "internal error", http.StatusInternalServerError)
}

func renderPage(w http.ResponseWriter, name string, data any) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if err := pages.ExecuteTemplate(w, name, data); err != nil {
		slog.Error("admin: render page", "page", name, "error", err)
	}
}

type usersPageData struct {
	UserPage
	PrevPage, NextPage int
}

// UsersPage serves GET /admin/users?q=&page=.
func UsersPage(svc *Service) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		q, err := ParseUserQuery(r.URL.Query().Get("q"), r.URL.Query().Get("page"))
		if err != nil {
			http.Error(w, "invalid search or page", http.StatusBadRequest)
			return
		}
		page, err := svc.ListUsers(r.Context(), q)
		if err != nil {
			serverError(w, "list users", err)
			return
		}
		data := usersPageData{UserPage: page}
		if q.Page > 1 {
			data.PrevPage = q.Page - 1
		}
		if page.HasNext {
			data.NextPage = q.Page + 1
		}
		renderPage(w, "users", data)
	}
}

// UserDetailPage serves GET /admin/users/{id}.
func UserDetailPage(svc *Service) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		d, err := svc.GetUser(r.Context(), r.PathValue("id"))
		if errors.Is(err, ErrUserNotFound) {
			http.NotFound(w, r)
			return
		}
		if err != nil {
			serverError(w, "get user", err)
			return
		}
		renderPage(w, "user", d)
	}
}

type aiPageData struct {
	AIOverview
	Chart template.HTML
}

// AIPage serves GET /admin/ai.
func AIPage(svc *Service) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		o, err := svc.AIOverview(r.Context())
		if err != nil {
			serverError(w, "ai overview", err)
			return
		}
		renderPage(w, "ai", aiPageData{AIOverview: o, Chart: barChartSVG(o.Chart(), "#59c1a3")})
	}
}

// adminNav is the link bar shared by every admin page.
const adminNav = `<nav class="adminnav"><a href="/admin">Ringkasan</a><a href="/admin/users">Pengguna</a><a href="/admin/ai">Pemakaian AI</a><a href="/admin/broadcasts">Broadcast</a><a href="/admin/whatsapp">WhatsApp</a></nav>`

const adminNavStyle = `.adminnav { display:flex; gap:16px; margin:0 0 20px; padding-bottom:12px; border-bottom:1px solid #2a332c; }
  .adminnav a { color:#59c1a3; text-decoration:none; font-weight:500; } .adminnav a:hover { text-decoration:underline; }`

var pages = template.Must(template.New("pages").Funcs(template.FuncMap{
	"date": func(t any) string {
		switch v := t.(type) {
		case interface{ Format(string) string }:
			return v.Format("2006-01-02 15:04")
		default:
			return "—"
		}
	},
}).Parse(`
{{define "head"}}<!doctype html>
<html lang="id">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<meta name="robots" content="noindex, nofollow">
<title>Catetin — Admin</title>
<style>
  :root { --bg:#101512; --surface:#171e1a; --border:#2a332c; --text:#e7ece7; --muted:#93a397; --accent:#59c1a3; --danger:#e79483; }
  * { box-sizing:border-box; }
  body { background:var(--bg); color:var(--text); margin:0; padding:24px; font:14px ui-sans-serif,system-ui,sans-serif; }
  h1 { font-size:1.3rem; margin:0 0 16px; }
  h2 { font-size:.95rem; text-transform:uppercase; letter-spacing:.05em; color:var(--muted); margin:0 0 12px; }
  section { background:var(--surface); border:1px solid var(--border); border-radius:10px; padding:20px; margin-bottom:20px; overflow-x:auto; }
  .grid { display:grid; grid-template-columns:repeat(auto-fit,minmax(180px,1fr)); gap:12px; margin-bottom:20px; }
  .tile { background:var(--surface); border:1px solid var(--border); border-radius:10px; padding:16px; }
  .tile .n { font-size:1.6rem; font-weight:600; font-variant-numeric:tabular-nums; } .tile .l { color:var(--muted); font-size:.8rem; }
  table { width:100%; border-collapse:collapse; font-size:.85rem; }
  th { text-align:left; color:var(--muted); font-weight:500; padding:6px 8px; border-bottom:1px solid var(--border); white-space:nowrap; }
  td { padding:6px 8px; border-bottom:1px solid var(--border); vertical-align:top; }
  td.num, th.num { text-align:right; font-variant-numeric:tabular-nums; }
  td.mono { font-family:ui-monospace,monospace; white-space:nowrap; }
  a { color:var(--accent); } .muted, .empty { color:var(--muted); } .bad { color:var(--danger); }
  input, button { font:inherit; padding:6px 10px; margin:2px 6px 2px 0; } input[type=search] { width:min(100%,320px); }
  .pager { display:flex; gap:16px; margin-top:12px; }
  .chart { width:100%; height:auto; } .chart-label { fill:var(--muted); font-size:8px; text-anchor:middle; }
  dl { display:grid; grid-template-columns:max-content 1fr; gap:6px 16px; margin:0; } dt { color:var(--muted); }
  .flash { padding:10px 14px; border-radius:8px; background:#1f3a30; margin-bottom:16px; } .flash.err { background:#4a2a24; } .flash ul { margin:0; padding-left:18px; }
  .btn, button { background:var(--accent); color:#0b1410; border:0; border-radius:8px; padding:8px 14px; font-weight:600; text-decoration:none; cursor:pointer; display:inline-block; }
  button.danger { background:var(--danger); } form.inline { display:inline; }
  .stack { display:grid; gap:14px; max-width:720px; } .stack label { display:grid; gap:4px; } label.inline { display:inline-flex; gap:6px; margin-right:16px; align-items:center; }
  .row { display:grid; grid-template-columns:1fr 1fr; gap:12px; } fieldset { border:1px solid var(--border); border-radius:8px; padding:12px; display:grid; gap:8px; }
  textarea, input[type=text], input[type=date], input[type=file] { width:100%; background:#0e1311; color:var(--text); border:1px solid var(--border); border-radius:6px; }
  .split { display:grid; grid-template-columns:repeat(auto-fit,minmax(320px,1fr)); gap:20px; }
  .phone { background:#0b0f0d; border-radius:24px; padding:28px 18px; display:flex; justify-content:center; }
  .card { background:#fff; color:#0f172a; border-radius:16px; overflow:hidden; width:300px; box-shadow:0 10px 30px rgba(0,0,0,.4); }
  .card img { display:block; width:100%; aspect-ratio:16/9; object-fit:cover; } .card-body { padding:16px; display:grid; gap:8px; }
  .card-body p { margin:0; white-space:pre-line; color:#334155; } .cta { background:#2563EB; color:#fff; border-radius:10px; padding:8px 12px; text-align:center; font-weight:600; }
  .close { text-align:center; color:#64748b; }
  ` + adminNavStyle + `
</style>
</head>
<body>
` + adminNav + `{{end}}

{{define "foot"}}</body>
</html>{{end}}

{{define "users"}}{{template "head"}}
<h1>Pengguna</h1>
<section>
  <form method="get" action="/admin/users">
    <input type="search" name="q" value="{{.Query.Term}}" maxlength="64" placeholder="nama, nomor HP atau email">
    <button type="submit">Cari</button>
    {{if .Query.Term}}<a href="/admin/users">hapus filter</a>{{end}}
  </form>
</section>
<section>
  {{if .Users}}
  <table>
    <thead><tr>
      <th>Nama</th><th>Nomor HP</th><th>Daftar</th><th>Terakhir aktif</th>
      <th class="num">Transaksi</th><th class="num">Workspace</th><th class="num">AI 30 hari</th>
      <th>WhatsApp</th><th class="num">Passkey</th>
    </tr></thead>
    <tbody>
    {{range .Users}}
      <tr>
        <td><a href="/admin/users/{{.ID}}">{{.Name}}</a></td>
        <td class="mono">{{.MaskedPhone}}</td>
        <td class="mono">{{date .CreatedAt}}</td>
        <td class="mono">{{if .LastActive}}{{date .LastActive}}{{else}}<span class="muted">—</span>{{end}}</td>
        <td class="num">{{.Transactions}}</td>
        <td class="num">{{.Workspaces}}</td>
        <td class="num">{{.AICalls30d}}</td>
        <td>{{if .WhatsApp}}aktif{{else}}<span class="muted">—</span>{{end}}</td>
        <td class="num">{{.Passkeys}}</td>
      </tr>
    {{end}}
    </tbody>
  </table>
  {{else}}
  <p class="empty">{{if .Query.Term}}Tidak ada pengguna yang cocok dengan pencarian ini.{{else}}Belum ada pengguna.{{end}}</p>
  {{end}}
  <div class="pager">
    {{if .PrevPage}}<a href="/admin/users?q={{.Query.Term}}&amp;page={{.PrevPage}}">&larr; Sebelumnya</a>{{end}}
    <span class="muted">Halaman {{.Query.Page}}</span>
    {{if .NextPage}}<a href="/admin/users?q={{.Query.Term}}&amp;page={{.NextPage}}">Berikutnya &rarr;</a>{{end}}
  </div>
</section>
{{template "foot"}}{{end}}

{{define "user"}}{{template "head"}}
<h1>{{.Name}}</h1>
<section>
  <dl>
    <dt>Nomor HP</dt><dd class="mono">{{.Phone}}</dd>
    <dt>Email</dt><dd>{{if .Email}}{{.Email}}{{else}}<span class="muted">—</span>{{end}}</dd>
    <dt>Daftar</dt><dd class="mono">{{date .CreatedAt}}</dd>
    <dt>Terakhir aktif</dt><dd class="mono">{{if .LastActive}}{{date .LastActive}}{{else}}<span class="muted">—</span>{{end}}</dd>
    <dt>Sesi aktif</dt><dd>{{.ActiveSessions}}</dd>
    <dt>Transaksi dibuat</dt><dd>{{.Transactions}}</dd>
    <dt>ID</dt><dd class="mono">{{.ID}}</dd>
  </dl>
</section>
<div class="grid">
  <div class="tile"><div class="n">{{.AIApp30d}}</div><div class="l">Scan struk di app (30 hari)</div></div>
  <div class="tile"><div class="n">{{.AIWhatsApp30d}}</div><div class="l">Pesan AI WhatsApp (30 hari)</div></div>
  <div class="tile"><div class="n">{{.AIFailed30d}}</div><div class="l">Panggilan AI gagal (30 hari)</div></div>
</div>
<section>
  <h2>Workspace</h2>
  {{if .WorkspaceList}}
  <table>
    <thead><tr><th>Nama</th><th>Peran</th><th class="num">Anggota</th><th class="num">Transaksi</th></tr></thead>
    <tbody>{{range .WorkspaceList}}<tr><td>{{.Name}}</td><td>{{.Role}}</td><td class="num">{{.Members}}</td><td class="num">{{.Transactions}}</td></tr>{{end}}</tbody>
  </table>
  {{else}}<p class="empty">Tidak ada workspace.</p>{{end}}
</section>
<section>
  <h2>Passkey</h2>
  {{if .PasskeyList}}
  <table>
    <thead><tr><th>Nama</th><th>Ditambahkan</th><th>Terakhir dipakai</th></tr></thead>
    <tbody>{{range .PasskeyList}}<tr><td>{{if .Name}}{{.Name}}{{else}}<span class="muted">tanpa nama</span>{{end}}</td><td class="mono">{{date .CreatedAt}}</td><td class="mono">{{if .LastUsedAt}}{{date .LastUsedAt}}{{else}}<span class="muted">belum pernah</span>{{end}}</td></tr>{{end}}</tbody>
  </table>
  {{else}}<p class="empty">Belum ada passkey.</p>{{end}}
</section>
<section>
  <h2>Nomor WhatsApp</h2>
  {{if .WhatsAppLinks}}
  <table>
    <thead><tr><th>Nomor</th><th>Status</th><th>Dibuat</th></tr></thead>
    <tbody>{{range .WhatsAppLinks}}<tr><td class="mono">{{.Phone}}</td><td>{{.Status}}</td><td class="mono">{{date .CreatedAt}}</td></tr>{{end}}</tbody>
  </table>
  {{else}}<p class="empty">Belum ada nomor WhatsApp yang ditautkan.</p>{{end}}
</section>
<p><a href="/admin/users">&larr; Kembali ke daftar pengguna</a></p>
{{template "foot"}}{{end}}

{{define "ai"}}{{template "head"}}
<h1>Pemakaian AI</h1>
<div class="grid">
  <div class="tile"><div class="n">{{.Today.App}}</div><div class="l">Scan struk di app hari ini</div></div>
  <div class="tile"><div class="n">{{.Today.WhatsApp}}</div><div class="l">Pesan AI WhatsApp hari ini</div></div>
  <div class="tile"><div class="n">{{.Today.Failed}}</div><div class="l">Gagal hari ini</div></div>
</div>
<section>
  <h2>Panggilan AI per hari (30 hari, WIB)</h2>
  {{.Chart}}
</section>
<section>
  <h2>Per provider / model (30 hari)</h2>
  {{if .Providers}}
  <table>
    <thead><tr><th>Provider</th><th class="num">Panggilan</th><th class="num">Gagal</th><th class="num">% gagal</th></tr></thead>
    <tbody>{{range .Providers}}<tr><td class="mono">{{.Provider}}</td><td class="num">{{.Calls}}</td><td class="num">{{.Failed}}</td><td class="num{{if gt .FailPercent 20}} bad{{end}}">{{.FailPercent}}%</td></tr>{{end}}</tbody>
  </table>
  <p class="muted">"none" berarti tidak ada provider yang berhasil menjawab.</p>
  {{else}}<p class="empty">Belum ada panggilan AI dalam 30 hari terakhir.</p>{{end}}
</section>
<section>
  <h2>Pengguna terbanyak (30 hari)</h2>
  {{if .TopUsers}}
  <table>
    <thead><tr><th>Nama</th><th>Nomor HP</th><th class="num">Panggilan</th><th class="num">Gagal</th></tr></thead>
    <tbody>{{range .TopUsers}}<tr><td><a href="/admin/users/{{.UserID}}">{{.Name}}</a></td><td class="mono">{{.MaskedPhone}}</td><td class="num">{{.Calls}}</td><td class="num">{{.Failed}}</td></tr>{{end}}</tbody>
  </table>
  {{else}}<p class="empty">Belum ada pemakaian.</p>{{end}}
</section>
<section>
  <h2>Per hari</h2>
  <table>
    <thead><tr><th>Tanggal</th><th class="num">App</th><th class="num">WhatsApp</th><th class="num">Gagal</th></tr></thead>
    <tbody>{{range .Days}}<tr><td class="mono">{{.Day}}</td><td class="num">{{.App}}</td><td class="num">{{.WhatsApp}}</td><td class="num">{{.Failed}}</td></tr>{{end}}</tbody>
  </table>
</section>
{{template "foot"}}{{end}}
`))
