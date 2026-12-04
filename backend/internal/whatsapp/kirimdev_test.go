package whatsapp

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// rewriteTransport sends requests for the real base URL to a test server.
type rewriteTransport struct{ target string }

func (rt rewriteTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	if r.URL.Host == "api.kirimdev.com" {
		r = r.Clone(r.Context())
		r.URL.Scheme = "http"
		r.URL.Host = rt.target
	}
	return http.DefaultTransport.RoundTrip(r)
}

func TestKirimdev_SendTextBody(t *testing.T) {
	var gotPath, gotAuth string
	var got map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath, gotAuth = r.URL.Path, r.Header.Get("Authorization")
		json.NewDecoder(r.Body).Decode(&got)
		w.WriteHeader(200)
	}))
	defer srv.Close()
	c := NewKirimdevClient("kdv_test_key", "PNID", &http.Client{Transport: rewriteTransport{strings.TrimPrefix(srv.URL, "http://")}})
	if err := c.SendText(context.Background(), "6281200000000", "halo", "wamid.X"); err != nil {
		t.Fatal(err)
	}
	if gotPath != "/v1/PNID/messages" || gotAuth != "Bearer kdv_test_key" {
		t.Fatalf("%s %s", gotPath, gotAuth)
	}
	ctxm, _ := got["context"].(map[string]any)
	txt, _ := got["text"].(map[string]any)
	if got["messaging_product"] != "whatsapp" || got["to"] != "6281200000000" || got["type"] != "text" || txt["body"] != "halo" || ctxm["message_id"] != "wamid.X" {
		t.Fatalf("%v", got)
	}
}

func TestKirimdev_SendTextOmitsEmptyReplyContext(t *testing.T) {
	var got map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		json.NewDecoder(r.Body).Decode(&got)
	}))
	defer srv.Close()
	c := NewKirimdevClient("k", "P", &http.Client{Transport: rewriteTransport{strings.TrimPrefix(srv.URL, "http://")}})
	if err := c.SendText(context.Background(), "1", "x", ""); err != nil {
		t.Fatal(err)
	}
	if _, ok := got["context"]; ok {
		t.Fatal("context present")
	}
}

func TestKirimdev_ErrorOmitsKeyAndBody(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(500)
		w.Write([]byte("secret-body kdv_test_key"))
	}))
	defer srv.Close()
	c := NewKirimdevClient("kdv_test_key", "P", &http.Client{Transport: rewriteTransport{strings.TrimPrefix(srv.URL, "http://")}})
	err := c.SendText(context.Background(), "1", "x", "")
	if err == nil || strings.Contains(err.Error(), "kdv_test_key") || strings.Contains(err.Error(), "secret-body") || !strings.Contains(err.Error(), "500") {
		t.Fatalf("%v", err)
	}
}

func TestKirimdev_DownloadMediaFollowsRedirectAndCapsSize(t *testing.T) {
	payload := bytes.Repeat([]byte("x"), 100)
	var cdnAuth string
	cdn := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		cdnAuth = r.Header.Get("Authorization")
		w.Write(payload)
	}))
	defer cdn.Close()
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/PNID/messages/wamid.X/media" || r.Header.Get("Authorization") != "Bearer kdv_test_key" {
			w.WriteHeader(400)
			return
		}
		// 127.0.0.1 vs localhost makes the redirect target a different host.
		http.Redirect(w, r, strings.Replace(cdn.URL, "127.0.0.1", "localhost", 1)+"/f", http.StatusFound)
	}))
	defer api.Close()
	c := NewKirimdevClient("kdv_test_key", "PNID", &http.Client{Transport: rewriteTransport{strings.TrimPrefix(api.URL, "http://")}})

	b, err := c.DownloadMedia(context.Background(), "wamid.X", 100)
	if err != nil || !bytes.Equal(b, payload) {
		t.Fatalf("exact cap: %v len=%d", err, len(b))
	}
	if cdnAuth != "" {
		t.Fatalf("Authorization forwarded to redirect host: %q", cdnAuth)
	}
	if _, err := c.DownloadMedia(context.Background(), "wamid.X", 99); err == nil {
		t.Fatal("expected size error")
	}
}

func TestKirimdev_DownloadMediaErrorStatusOnly(t *testing.T) {
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(404)
		io.WriteString(w, "leak")
	}))
	defer api.Close()
	c := NewKirimdevClient("k", "P", &http.Client{Transport: rewriteTransport{strings.TrimPrefix(api.URL, "http://")}})
	_, err := c.DownloadMedia(context.Background(), "w", 10)
	if err == nil || strings.Contains(err.Error(), "leak") || !strings.Contains(err.Error(), "404") {
		t.Fatalf("%v", err)
	}
}
