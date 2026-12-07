package server

import (
	"encoding/json"
	"net/http"
)

// androidPackage is the Play Store application id; it cannot change after
// the first upload.
const androidPackage = "online.catetin.app"

// assetLinksHandler serves /.well-known/assetlinks.json: it tells Android
// that the Catetin app, signed with one of fingerprints, may use the
// passkeys of this domain (relation get_login_creds). The file must be
// reachable on the WebAuthn RP ID's own host (catetin.online); the edge
// proxy routes that path here.
func assetLinksHandler(fingerprints []string) http.HandlerFunc {
	body, _ := json.Marshal([]map[string]any{{
		"relation": []string{"delegate_permission/common.get_login_creds"},
		"target": map[string]any{
			"namespace":                "android_app",
			"package_name":             androidPackage,
			"sha256_cert_fingerprints": fingerprints,
		},
	}})
	return func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Cache-Control", "public, max-age=3600")
		_, _ = w.Write(body)
	}
}
