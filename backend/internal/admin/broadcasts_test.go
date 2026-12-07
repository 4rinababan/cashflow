package admin

import (
	"bytes"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

var testNow = time.Date(2026, 12, 7, 5, 0, 0, 0, time.UTC) // 12:00 WIB

func validForm() BroadcastForm {
	return BroadcastForm{Title: "Fitur baru", Body: "Scan struk sekarang lebih cepat.", Audience: "all"}
}

func TestValidateBroadcastAcceptsMinimalAndFullForms(t *testing.T) {
	in, errs := ValidateBroadcast(validForm(), nil, "", testNow)
	if len(errs) != 0 || in.Title != "Fitur baru" || in.Audience != "all" || in.ExpiresAt != nil {
		t.Fatalf("minimal: %+v %v", in, errs)
	}
	f := validForm()
	f.CTALabel, f.CTAURL = "Coba", "/app/laporan"
	f.Audience, f.Phones = "selected", "0812 0000 0000,\n+6281200000001; 0812-0000-0000"
	f.ExpiresOn = "2026-12-07"
	in, errs = ValidateBroadcast(f, nil, "", testNow)
	if len(errs) != 0 {
		t.Fatalf("full: %v", errs)
	}
	if len(in.Phones) != 2 || in.Phones[0] != "+6281200000000" {
		t.Errorf("phones = %v, want two normalised, de-duplicated numbers", in.Phones)
	}
	if want := time.Date(2026, 12, 8, 0, 0, 0, 0, jakarta); !in.ExpiresAt.Equal(want) {
		t.Errorf("expires = %v, want end of 7 Dec WIB", in.ExpiresAt)
	}
}

func TestValidateBroadcastRejects(t *testing.T) {
	cases := map[string]func(*BroadcastForm){
		"empty title":      func(f *BroadcastForm) { f.Title = "  " },
		"long title":       func(f *BroadcastForm) { f.Title = strings.Repeat("a", 81) },
		"empty body":       func(f *BroadcastForm) { f.Body = "" },
		"long body":        func(f *BroadcastForm) { f.Body = strings.Repeat("a", 1001) },
		"label only":       func(f *BroadcastForm) { f.CTALabel = "Coba" },
		"url only":         func(f *BroadcastForm) { f.CTAURL = "https://catetin.online" },
		"http url":         func(f *BroadcastForm) { f.CTALabel, f.CTAURL = "x", "http://catetin.online" },
		"javascript url":   func(f *BroadcastForm) { f.CTALabel, f.CTAURL = "x", "javascript:alert(1)" },
		"protocol-rel url": func(f *BroadcastForm) { f.CTALabel, f.CTAURL = "x", "//evil.example" },
		"non-app path":     func(f *BroadcastForm) { f.CTALabel, f.CTAURL = "x", "/admin" },
		"userinfo url":     func(f *BroadcastForm) { f.CTALabel, f.CTAURL = "x", "https://a@evil.example" },
		"bad audience":     func(f *BroadcastForm) { f.Audience = "everyone" },
		"selected, none":   func(f *BroadcastForm) { f.Audience, f.Phones = "selected", " , " },
		"selected, bad":    func(f *BroadcastForm) { f.Audience, f.Phones = "selected", "12345" },
		"past expiry":      func(f *BroadcastForm) { f.ExpiresOn = "2026-12-06" },
		"bad expiry":       func(f *BroadcastForm) { f.ExpiresOn = "besok" },
	}
	for name, mutate := range cases {
		f := validForm()
		mutate(&f)
		if _, errs := ValidateBroadcast(f, nil, "", testNow); len(errs) == 0 {
			t.Errorf("%s: accepted", name)
		}
	}
}

func encodePNG(t *testing.T, w, h int) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	img.Set(0, 0, color.RGBA{37, 99, 235, 255})
	var b bytes.Buffer
	if err := png.Encode(&b, img); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

func TestNormalizeImage(t *testing.T) {
	out, ctype, err := NormalizeImage(encodePNG(t, 32, 18))
	if err != nil || ctype != "image/png" || len(out) == 0 {
		t.Fatalf("png: %v %s", err, ctype)
	}
	var jb bytes.Buffer
	_ = jpeg.Encode(&jb, image.NewRGBA(image.Rect(0, 0, 16, 9)), nil)
	// Append bytes after the JPEG end marker: re-encoding must drop them.
	jpg := append(jb.Bytes(), []byte("<script>trailer</script>")...)
	out, ctype, err = NormalizeImage(jpg)
	if err != nil || ctype != "image/jpeg" || bytes.Contains(out, []byte("trailer")) {
		t.Fatalf("jpeg: %v %s", err, ctype)
	}
	for name, data := range map[string][]byte{
		"empty":     nil,
		"not image": []byte("GIF89a not really"),
		"too wide":  encodePNG(t, maxImageSide+1, 1),
		"too big":   make([]byte, maxImageUpload+1),
	} {
		if _, _, err := NormalizeImage(data); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

func multipartBody(t *testing.T, fields map[string]string) (*bytes.Buffer, string) {
	t.Helper()
	var b bytes.Buffer
	mw := multipart.NewWriter(&b)
	for k, v := range fields {
		_ = mw.WriteField(k, v)
	}
	_ = mw.Close()
	return &b, mw.FormDataContentType()
}

// Validation errors re-render the form with 400 before any database call
// (this Service has no pool), and a POST without the CSRF pair is 403.
func TestCreateBroadcastHandlerCSRFAndValidation(t *testing.T) {
	h := NewBroadcastHandler(NewService(nil, nil, ""), nil)
	h.now = func() time.Time { return testNow }

	body, ctype := multipartBody(t, map[string]string{"title": "x", "body": "y", "audience": "all"})
	req := httptest.NewRequest(http.MethodPost, "/admin/broadcasts", body)
	req.Header.Set("Content-Type", ctype)
	rec := httptest.NewRecorder()
	h.Create().ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Errorf("no CSRF = %d, want 403", rec.Code)
	}

	tok := strings.Repeat("a", 43)
	body, ctype = multipartBody(t, map[string]string{"csrf_token": tok, "title": "", "body": "y", "audience": "all"})
	req = httptest.NewRequest(http.MethodPost, "/admin/broadcasts", body)
	req.Header.Set("Content-Type", ctype)
	req.AddCookie(&http.Cookie{Name: csrfCookie, Value: tok})
	rec = httptest.NewRecorder()
	h.Create().ServeHTTP(rec, req)
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "Judul wajib diisi") {
		t.Errorf("invalid form = %d", rec.Code)
	}
}

func TestBroadcastPagesRenderAndEscape(t *testing.T) {
	evil := `<img src=x onerror=alert(1)>`
	sent := testNow
	for name, data := range map[string]any{
		"broadcasts":     broadcastListData{Broadcasts: []BroadcastSummary{{ID: "id", Title: evil, Audience: "selected", Status: "sent", SentAt: &sent}}},
		"broadcast-form": broadcastFormData{CSRF: "t", Form: BroadcastForm{Title: evil, Audience: "selected"}, Errors: []string{evil}},
		"broadcast":      broadcastViewData{BroadcastView: BroadcastView{BroadcastSummary: BroadcastSummary{ID: "id", Title: evil, Status: "draft", Audience: "all"}, Body: evil, CTALabel: evil, CTAURL: "/app"}, CSRF: "t"},
	} {
		rec := httptest.NewRecorder()
		renderPage(rec, name, data)
		if !strings.Contains(rec.Body.String(), "</html>") || strings.Contains(rec.Body.String(), evil) {
			t.Errorf("%s: did not render, or rendered unescaped", name)
		}
	}
}
