package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestRouter_AssetLinksListsTheAppAndItsFingerprints(t *testing.T) {
	deps := newTestDeps(fakePinger{})
	deps.AndroidCertSHA256 = []string{"AB:CD"}
	rec := httptest.NewRecorder()
	NewRouter(deps).ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/.well-known/assetlinks.json", nil))
	if rec.Code != http.StatusOK || rec.Header().Get("Content-Type") != "application/json" {
		t.Fatalf("status = %d, type = %q", rec.Code, rec.Header().Get("Content-Type"))
	}
	var got []struct {
		Relation []string `json:"relation"`
		Target   struct {
			Namespace    string   `json:"namespace"`
			PackageName  string   `json:"package_name"`
			Fingerprints []string `json:"sha256_cert_fingerprints"`
		} `json:"target"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil || len(got) != 1 {
		t.Fatalf("body = %s, err = %v", rec.Body.String(), err)
	}
	if got[0].Target.PackageName != "online.catetin.app" || got[0].Target.Namespace != "android_app" ||
		len(got[0].Target.Fingerprints) != 1 || got[0].Relation[0] != "delegate_permission/common.get_login_creds" {
		t.Fatalf("assetlinks = %+v", got[0])
	}
}

func TestRouter_AssetLinksAbsentWithoutFingerprints(t *testing.T) {
	rec := httptest.NewRecorder()
	NewRouter(newTestDeps(fakePinger{})).ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/.well-known/assetlinks.json", nil))
	if rec.Code != http.StatusNotFound {
		t.Fatalf("status = %d, want 404", rec.Code)
	}
}

func TestRouter_PasskeysAnswer503WhenNotConfigured(t *testing.T) {
	router := NewRouter(newTestDeps(fakePinger{}))
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/auth/passkeys/login/begin", nil))
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("login/begin status = %d, want 503", rec.Code)
	}
	rec = httptest.NewRecorder()
	router.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/auth/passkeys/register/begin", nil))
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("register/begin without a token = %d, want 401 (auth runs first)", rec.Code)
	}
}
