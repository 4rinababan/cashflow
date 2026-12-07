package admin

import (
	"errors"
	"html/template"
	"io"
	"log/slog"
	"net/http"
	"strconv"
	"time"
)

// BroadcastDispatcher pushes a just-sent broadcast to subscribed browsers.
// notifications.Dispatcher implements it; nil means Web Push is off.
type BroadcastDispatcher interface {
	Dispatch(broadcastID string)
}

// BroadcastHandler serves /admin/broadcasts. Mount every handler behind
// Basic Auth; the POSTs also need the double-submit CSRF token.
type BroadcastHandler struct {
	svc        *Service
	dispatcher BroadcastDispatcher
	now        func() time.Time
}

func NewBroadcastHandler(svc *Service, dispatcher BroadcastDispatcher) *BroadcastHandler {
	return &BroadcastHandler{svc: svc, dispatcher: dispatcher, now: time.Now}
}

// maxBroadcastRequest caps the whole multipart request: the image plus room
// for the text fields.
const maxBroadcastRequest = maxImageUpload + 256<<10

type broadcastListData struct {
	Broadcasts []BroadcastSummary
	Flash      string
}

type broadcastFormData struct {
	CSRF   string
	Form   BroadcastForm
	Errors []string
}

type broadcastViewData struct {
	BroadcastView
	CSRF    string
	Flash   string
	PushOn  bool
	ImgPath string
}

var broadcastFlash = map[string]string{
	"created": "Draf tersimpan. Periksa pratinjau, lalu kirim.",
	"sent":    "Broadcast terkirim.",
	"deleted": "Broadcast dihapus.",
	"already": "Broadcast ini sudah pernah dikirim.",
}

// List serves GET /admin/broadcasts.
func (h *BroadcastHandler) List() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		list, err := h.svc.ListBroadcasts(r.Context())
		if err != nil {
			serverError(w, "list broadcasts", err)
			return
		}
		renderPage(w, "broadcasts", broadcastListData{Broadcasts: list, Flash: broadcastFlash[r.URL.Query().Get("flash")]})
	})
}

// New serves GET /admin/broadcasts/new.
func (h *BroadcastHandler) New() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		renderPage(w, "broadcast-form", broadcastFormData{CSRF: ensureCSRF(w, r), Form: BroadcastForm{Audience: "all"}})
	})
}

// Create serves POST /admin/broadcasts (multipart). On a validation error the
// form is shown again, filled in, with a 400.
func (h *BroadcastHandler) Create() http.Handler {
	create := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f := BroadcastForm{
			Title: r.PostFormValue("title"), Body: r.PostFormValue("body"),
			CTALabel: r.PostFormValue("cta_label"), CTAURL: r.PostFormValue("cta_url"),
			Audience: r.PostFormValue("audience"), Phones: r.PostFormValue("phones"),
			ExpiresOn: r.PostFormValue("expires_on"),
		}
		var errs []string
		var img []byte
		var imgType string
		if file, _, err := r.FormFile("image"); err == nil {
			data, readErr := io.ReadAll(io.LimitReader(file, maxImageUpload+1))
			file.Close()
			if readErr != nil {
				errs = append(errs, "Gambar gagal dibaca.")
			} else if img, imgType, err = NormalizeImage(data); err != nil {
				errs = append(errs, "Gambar harus JPG atau PNG, maksimal 2 MB dan 4096×4096 piksel.")
			}
		} else if !errors.Is(err, http.ErrMissingFile) {
			errs = append(errs, "Gambar gagal dibaca.")
		}
		in, verrs := ValidateBroadcast(f, img, imgType, h.now())
		errs = append(errs, verrs...)
		if len(errs) == 0 {
			id, err := h.svc.CreateBroadcast(r.Context(), in)
			var missing *MissingPhonesError
			switch {
			case errors.As(err, &missing):
				errs = append(errs, "Nomor ini belum punya akun Catetin: "+joinMax(missing.Phones, 10))
			case err != nil:
				serverError(w, "create broadcast", err)
				return
			default:
				http.Redirect(w, r, "/admin/broadcasts/"+id+"?flash=created", http.StatusSeeOther)
				return
			}
		}
		w.WriteHeader(http.StatusBadRequest)
		renderPage(w, "broadcast-form", broadcastFormData{CSRF: ensureCSRF(w, r), Form: f, Errors: errs})
	})
	return limitBody(maxBroadcastRequest, parseMultipart(requireCSRF(create)))
}

func joinMax(items []string, n int) string {
	out := ""
	for i, s := range items {
		if i == n {
			return out + ", … (+" + strconv.Itoa(len(items)-n) + ")"
		}
		if i > 0 {
			out += ", "
		}
		out += s
	}
	return out
}

// limitBody caps the request body before anything parses it.
func limitBody(n int64, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		r.Body = http.MaxBytesReader(w, r.Body, n)
		next.ServeHTTP(w, r)
	})
}

// parseMultipart parses the form with a small in-memory budget, so the
// CSRF check's PostFormValue does not trigger the 32 MB default.
func parseMultipart(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := r.ParseMultipartForm(maxBroadcastRequest); err != nil {
			http.Error(w, "request too large or malformed", http.StatusBadRequest)
			return
		}
		defer func() {
			if r.MultipartForm != nil {
				_ = r.MultipartForm.RemoveAll()
			}
		}()
		next.ServeHTTP(w, r)
	})
}

// View serves GET /admin/broadcasts/{id}: details and a popup preview.
func (h *BroadcastHandler) View() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		v, err := h.svc.GetBroadcast(r.Context(), r.PathValue("id"))
		if errors.Is(err, ErrBroadcastNotFound) {
			http.NotFound(w, r)
			return
		}
		if err != nil {
			serverError(w, "get broadcast", err)
			return
		}
		renderPage(w, "broadcast", broadcastViewData{
			BroadcastView: v, CSRF: ensureCSRF(w, r), Flash: broadcastFlash[r.URL.Query().Get("flash")],
			PushOn: h.dispatcher != nil, ImgPath: "/admin/broadcasts/" + v.ID + "/image",
		})
	})
}

// Image serves GET /admin/broadcasts/{id}/image (drafts included).
func (h *BroadcastHandler) Image() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		data, ctype, err := h.svc.BroadcastImage(r.Context(), r.PathValue("id"))
		if errors.Is(err, ErrBroadcastNotFound) {
			http.NotFound(w, r)
			return
		}
		if err != nil {
			serverError(w, "broadcast image", err)
			return
		}
		w.Header().Set("Content-Type", ctype)
		_, _ = w.Write(data)
	})
}

// Send serves POST /admin/broadcasts/{id}/send.
func (h *BroadcastHandler) Send() http.Handler {
	return requireCSRF(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		id := r.PathValue("id")
		err := h.svc.SendBroadcast(r.Context(), id)
		switch {
		case errors.Is(err, ErrBroadcastNotFound):
			http.NotFound(w, r)
		case errors.Is(err, ErrAlreadySent):
			http.Redirect(w, r, "/admin/broadcasts/"+id+"?flash=already", http.StatusSeeOther)
		case err != nil:
			serverError(w, "send broadcast", err)
		default:
			if h.dispatcher != nil {
				h.dispatcher.Dispatch(id)
			}
			slog.Info("broadcast sent", "broadcast_id", id)
			http.Redirect(w, r, "/admin/broadcasts/"+id+"?flash=sent", http.StatusSeeOther)
		}
	}))
}

// Delete serves POST /admin/broadcasts/{id}/delete.
func (h *BroadcastHandler) Delete() http.Handler {
	return requireCSRF(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		err := h.svc.DeleteBroadcast(r.Context(), r.PathValue("id"))
		switch {
		case errors.Is(err, ErrBroadcastNotFound):
			http.NotFound(w, r)
		case err != nil:
			serverError(w, "delete broadcast", err)
		default:
			http.Redirect(w, r, "/admin/broadcasts?flash=deleted", http.StatusSeeOther)
		}
	}))
}

var _ = template.Must(pages.Parse(`
{{define "broadcasts"}}{{template "head"}}
<h1>Broadcast</h1>
{{if .Flash}}<div class="flash">{{.Flash}}</div>{{end}}
<p><a class="btn" href="/admin/broadcasts/new">+ Buat broadcast</a></p>
<section>
  {{if .Broadcasts}}
  <table>
    <thead><tr><th>Judul</th><th>Target</th><th>Status</th><th>Dibuat</th><th>Dikirim</th><th>Berakhir</th><th class="num">Dibaca</th></tr></thead>
    <tbody>{{range .Broadcasts}}<tr>
      <td><a href="/admin/broadcasts/{{.ID}}">{{.Title}}</a></td>
      <td>{{if eq .Audience "all"}}Semua pengguna{{else}}{{.Recipients}} pengguna{{end}}</td>
      <td>{{if eq .Status "sent"}}terkirim{{else}}<span class="muted">draf</span>{{end}}</td>
      <td class="mono">{{date .CreatedAt}}</td>
      <td class="mono">{{if .SentAt}}{{date .SentAt}}{{else}}<span class="muted">—</span>{{end}}</td>
      <td class="mono">{{if .ExpiresAt}}{{date .ExpiresAt}}{{else}}<span class="muted">—</span>{{end}}</td>
      <td class="num">{{.Reads}}</td>
    </tr>{{end}}</tbody>
  </table>
  {{else}}<p class="empty">Belum ada broadcast.</p>{{end}}
</section>
{{template "foot"}}{{end}}

{{define "broadcast-form"}}{{template "head"}}
<h1>Buat broadcast</h1>
{{if .Errors}}<div class="flash err"><ul>{{range .Errors}}<li>{{.}}</li>{{end}}</ul></div>{{end}}
<section>
<form method="post" action="/admin/broadcasts" enctype="multipart/form-data" class="stack">
  <input type="hidden" name="csrf_token" value="{{.CSRF}}">
  <label>Judul <span class="muted">(maks. 80)</span><input type="text" name="title" maxlength="80" required value="{{.Form.Title}}"></label>
  <label>Isi <span class="muted">(maks. 1000, teks biasa)</span><textarea name="body" maxlength="1000" rows="5" required>{{.Form.Body}}</textarea></label>
  <label>Gambar <span class="muted">(opsional, JPG/PNG, maks. 2 MB; disarankan rasio 16:9)</span><input type="file" name="image" accept="image/jpeg,image/png"></label>
  <div class="row">
    <label>Teks tombol <span class="muted">(opsional)</span><input type="text" name="cta_label" maxlength="30" value="{{.Form.CTALabel}}" placeholder="Coba sekarang"></label>
    <label>Link tombol<input type="text" name="cta_url" maxlength="500" value="{{.Form.CTAURL}}" placeholder="https://… atau /app/laporan"></label>
  </div>
  <fieldset>
    <legend>Target</legend>
    <label class="inline"><input type="radio" name="audience" value="all" {{if eq .Form.Audience "all"}}checked{{end}}> Semua pengguna</label>
    <label class="inline"><input type="radio" name="audience" value="selected" {{if eq .Form.Audience "selected"}}checked{{end}}> Pengguna tertentu</label>
    <label>Nomor HP <span class="muted">(untuk pengguna tertentu; pisahkan dengan koma atau baris baru)</span><textarea name="phones" rows="3" placeholder="0812 0000 0000">{{.Form.Phones}}</textarea></label>
  </fieldset>
  <label>Berakhir <span class="muted">(opsional; tidak tampil lagi setelah tanggal ini)</span><input type="date" name="expires_on" value="{{.Form.ExpiresOn}}"></label>
  <p><button type="submit">Simpan draf &amp; pratinjau</button> <a href="/admin/broadcasts">Batal</a></p>
</form>
</section>
{{template "foot"}}{{end}}

{{define "broadcast"}}{{template "head"}}
<h1>{{.Title}}</h1>
{{if .Flash}}<div class="flash">{{.Flash}}</div>{{end}}
<div class="split">
  <section>
    <h2>Detail</h2>
    <dl>
      <dt>Status</dt><dd>{{if eq .Status "sent"}}terkirim {{date .SentAt}}{{else}}draf (belum terlihat oleh pengguna){{end}}</dd>
      <dt>Target</dt><dd>{{if eq .Audience "all"}}Semua pengguna yang sudah terdaftar saat dikirim{{else}}{{.Recipients}} pengguna{{end}}</dd>
      {{if .Phones}}<dt>Nomor</dt><dd class="mono">{{range $i, $p := .Phones}}{{if $i}}, {{end}}{{$p}}{{end}}</dd>{{end}}
      <dt>Berakhir</dt><dd>{{if .ExpiresAt}}{{date .ExpiresAt}}{{else}}<span class="muted">tidak ada</span>{{end}}</dd>
      <dt>Dibaca</dt><dd>{{.Reads}}</dd>
      <dt>Push browser</dt><dd>{{if .PushOn}}aktif{{else}}<span class="muted">mati (VAPID belum diatur); hanya tampil di dalam app</span>{{end}}</dd>
    </dl>
    <p>
    {{if eq .Status "draft"}}
      <form class="inline" method="post" action="/admin/broadcasts/{{.ID}}/send">
        <input type="hidden" name="csrf_token" value="{{.CSRF}}"><button type="submit">Kirim sekarang</button>
      </form>
    {{end}}
      <form class="inline" method="post" action="/admin/broadcasts/{{.ID}}/delete">
        <input type="hidden" name="csrf_token" value="{{.CSRF}}"><button type="submit" class="danger">Hapus</button>
      </form>
    </p>
  </section>
  <section>
    <h2>Pratinjau popup</h2>
    <div class="phone">
      <div class="card">
        {{if .HasImage}}<img src="{{.ImgPath}}" alt="">{{end}}
        <div class="card-body">
          <strong>{{.Title}}</strong>
          <p>{{.Body}}</p>
          {{if .CTAURL}}<span class="cta">{{.CTALabel}}</span> <span class="muted mono">{{.CTAURL}}</span>{{end}}
          <span class="close">Tutup</span>
        </div>
      </div>
    </div>
  </section>
</div>
<p><a href="/admin/broadcasts">&larr; Semua broadcast</a></p>
{{template "foot"}}{{end}}
`))
