package webpush

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/ecdh"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/hkdf"
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"io"
	"math/big"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// RFC 8291 Appendix A.
const (
	rfcPlaintext = "When I grow up, I want to be a watermelon"
	rfcASPrivate = "yfWPiYE-n46HLnH0KqZOF1fJJU3MYrct3AELtAQ-oRw"
	rfcUAPrivate = "q1dXpw3UpT5VOmu_cf_v6ih07Aems3njxI-JWgLcM94"
	rfcUAPublic  = "BCVxsr7N_eNgVRqvHtD0zTZsEc6-VV-JvLexhqUzORcxaOzi6-AYWXvTBHm4bjyPjs7Vd8pZGH6SRpkNtoIAiw4"
	rfcSalt      = "DGv6ra1nlYgDCS1FRnbzlw"
	rfcAuth      = "BTBZMqHH6r4Tts7J_aSIgg"
	rfcBody      = "DGv6ra1nlYgDCS1FRnbzlwAAEABBBP4z9KsN6nGRTbVYI_c7VJSPQTBtkgcy27mlmlMoZIIgDll6e3vCYLocInmYWAmS6TlzAC8wEqKK6PBru3jl7A_yl95bQpu6cVPTpK4Mqgkf1CXztLVBSt2Ks3oZwbuwXPXLWyouBWLVWGNWQexSgSxsj_Qulcy4a-fN"
)

func mustB64(t *testing.T, s string) []byte {
	t.Helper()
	b, err := b64.DecodeString(s)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestEncryptMatchesRFC8291Vector(t *testing.T) {
	asPriv, err := ecdh.P256().NewPrivateKey(mustB64(t, rfcASPrivate))
	if err != nil {
		t.Fatal(err)
	}
	got, err := encrypt([]byte(rfcPlaintext), mustB64(t, rfcUAPublic), mustB64(t, rfcAuth), asPriv, mustB64(t, rfcSalt))
	if err != nil {
		t.Fatal(err)
	}
	if b64.EncodeToString(got) != rfcBody {
		t.Errorf("body =\n%s\nwant\n%s", b64.EncodeToString(got), rfcBody)
	}
}

// decrypt is the user agent's side of RFC 8291, used to prove a message
// built with random keys and salt decrypts back to the plaintext.
func decrypt(t *testing.T, body, uaPrivate, authSecret []byte) []byte {
	t.Helper()
	salt, idlen := body[:16], int(body[20])
	asPublic, ciphertext := body[21:21+idlen], body[21+idlen:]
	ua, err := ecdh.P256().NewPrivateKey(uaPrivate)
	if err != nil {
		t.Fatal(err)
	}
	asPub, err := ecdh.P256().NewPublicKey(asPublic)
	if err != nil {
		t.Fatal(err)
	}
	secret, err := ua.ECDH(asPub)
	if err != nil {
		t.Fatal(err)
	}
	info := append(append([]byte("WebPush: info\x00"), ua.PublicKey().Bytes()...), asPublic...)
	ikm, _ := hkdf.Key(sha256.New, secret, authSecret, string(info), 32)
	cek, _ := hkdf.Key(sha256.New, ikm, salt, "Content-Encoding: aes128gcm\x00", 16)
	nonce, _ := hkdf.Key(sha256.New, ikm, salt, "Content-Encoding: nonce\x00", 12)
	block, _ := aes.NewCipher(cek)
	gcm, _ := cipher.NewGCM(block)
	plain, err := gcm.Open(nil, nonce, ciphertext, nil)
	if err != nil {
		t.Fatal(err)
	}
	if plain[len(plain)-1] != 0x02 {
		t.Fatal("missing last-record delimiter")
	}
	return plain[:len(plain)-1]
}

func TestSendEncryptsSignsAndHandlesStatuses(t *testing.T) {
	priv, pub, err := GenerateVAPIDKeys()
	if err != nil {
		t.Fatal(err)
	}
	v, err := NewVAPID(priv, pub, "mailto:ops@example.com")
	if err != nil {
		t.Fatal(err)
	}

	ua, _ := ecdh.P256().GenerateKey(rand.Reader)
	authSecret := []byte("0123456789abcdef")
	sub := Subscription{
		Endpoint: "https://fcm.googleapis.com/fcm/send/abc",
		P256dh:   b64.EncodeToString(ua.PublicKey().Bytes()),
		Auth:     b64.EncodeToString(authSecret),
	}

	var gotReq *http.Request
	var gotBody []byte
	status := http.StatusCreated
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotReq = r
		gotBody, _ = io.ReadAll(r.Body)
		w.WriteHeader(status)
	}))
	defer srv.Close()

	s := NewSender(v)
	s.client = srv.Client()
	// Point the (validated) push-service URL at the test server.
	s.client.Transport = rewriteTo(srv.URL, s.client.Transport)

	if err := s.Send(context.Background(), sub, []byte(`{"title":"Hai"}`)); err != nil {
		t.Fatalf("Send: %v", err)
	}
	if string(decrypt(t, gotBody, ua.Bytes(), authSecret)) != `{"title":"Hai"}` {
		t.Error("payload did not round-trip")
	}
	if gotReq.Header.Get("Content-Encoding") != "aes128gcm" || gotReq.Header.Get("TTL") == "" {
		t.Errorf("headers = %v", gotReq.Header)
	}
	verifyVAPID(t, gotReq.Header.Get("Authorization"), pub, "https://fcm.googleapis.com")

	for _, st := range []int{http.StatusGone, http.StatusNotFound} {
		status = st
		if err := s.Send(context.Background(), sub, []byte("x")); !errors.Is(err, ErrGone) {
			t.Errorf("status %d: err = %v, want ErrGone", st, err)
		}
	}
	status = http.StatusTooManyRequests
	if err := s.Send(context.Background(), sub, []byte("x")); err == nil || errors.Is(err, ErrGone) {
		t.Errorf("429: err = %v, want a plain error", err)
	}
	if err := s.Send(context.Background(), Subscription{Endpoint: "https://169.254.169.254/x", P256dh: sub.P256dh, Auth: sub.Auth}, []byte("x")); !errors.Is(err, ErrInvalidSubscription) {
		t.Errorf("metadata endpoint: err = %v, want ErrInvalidSubscription", err)
	}
}

// verifyVAPID checks the JWT's audience and its ES256 signature.
func verifyVAPID(t *testing.T, header, publicB64, wantAud string) {
	t.Helper()
	if !strings.HasPrefix(header, "vapid t=") || !strings.HasSuffix(header, ", k="+publicB64) {
		t.Fatalf("Authorization = %q", header)
	}
	jwt := strings.TrimSuffix(strings.TrimPrefix(header, "vapid t="), ", k="+publicB64)
	parts := strings.Split(jwt, ".")
	if len(parts) != 3 {
		t.Fatalf("jwt = %q", jwt)
	}
	var claims struct {
		Aud string `json:"aud"`
		Exp int64  `json:"exp"`
		Sub string `json:"sub"`
	}
	_ = json.Unmarshal(mustB64(t, parts[1]), &claims)
	if claims.Aud != wantAud || claims.Sub != "mailto:ops@example.com" || claims.Exp <= time.Now().Unix() {
		t.Errorf("claims = %+v", claims)
	}
	pub := mustB64(t, publicB64)
	key := ecdsa.PublicKey{Curve: elliptic.P256(), X: new(big.Int).SetBytes(pub[1:33]), Y: new(big.Int).SetBytes(pub[33:])}
	sig := mustB64(t, parts[2])
	digest := sha256.Sum256([]byte(parts[0] + "." + parts[1]))
	if !ecdsa.Verify(&key, digest[:], new(big.Int).SetBytes(sig[:32]), new(big.Int).SetBytes(sig[32:])) {
		t.Error("VAPID signature does not verify")
	}
}

type rewriteTransport struct {
	target string
	next   http.RoundTripper
}

func rewriteTo(target string, next http.RoundTripper) http.RoundTripper {
	return rewriteTransport{target: strings.TrimPrefix(target, "https://"), next: next}
}

func (r rewriteTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	req = req.Clone(req.Context())
	req.URL.Host = r.target
	return r.next.RoundTrip(req)
}

func TestValidEndpoint(t *testing.T) {
	ok := []string{
		"https://fcm.googleapis.com/fcm/send/abc",
		"https://updates.push.services.mozilla.com/wpush/v2/abc",
		"https://web.push.apple.com/abc",
		"https://wns2-par02p.notify.windows.com/w/?token=abc",
	}
	bad := []string{
		"http://fcm.googleapis.com/fcm/send/abc",
		"https://evil.example/fcm.googleapis.com",
		"https://fcm.googleapis.com.evil.example/x",
		"https://push.apple.com.evil.example/x",
		"https://169.254.169.254/latest",
		"https://user@fcm.googleapis.com/x",
		"https://fcm.googleapis.com:8443/x",
		"https://localhost/x",
		"https://" + strings.Repeat("a", 1100),
	}
	for _, u := range ok {
		if !ValidEndpoint(u) {
			t.Errorf("ValidEndpoint(%q) = false", u)
		}
	}
	for _, u := range bad {
		if ValidEndpoint(u) {
			t.Errorf("ValidEndpoint(%q) = true", u)
		}
	}
}

func TestValidKeys(t *testing.T) {
	if !ValidKeys(rfcUAPublic, rfcAuth) {
		t.Error("RFC keys should be valid")
	}
	if ValidKeys("AAAA", rfcAuth) || ValidKeys(rfcUAPublic, "AAAA") || ValidKeys("!!", rfcAuth) {
		t.Error("bad keys accepted")
	}
}

func TestNewVAPIDRejectsMismatchedOrBadKeys(t *testing.T) {
	priv, pub, _ := GenerateVAPIDKeys()
	_, otherPub, _ := GenerateVAPIDKeys()
	if _, err := NewVAPID(priv, otherPub, "mailto:a@example.com"); err == nil {
		t.Error("mismatched pair accepted")
	}
	if _, err := NewVAPID("short", pub, "mailto:a@example.com"); err == nil {
		t.Error("bad private key accepted")
	}
	if _, err := NewVAPID(priv, pub, "a@example.com"); err == nil {
		t.Error("subject without mailto:/https:// accepted")
	}
}

func TestEncryptRejectsOversizedPayload(t *testing.T) {
	asPriv, _ := ecdh.P256().GenerateKey(rand.Reader)
	if _, err := encrypt(make([]byte, maxPlaintext+1), mustB64(t, rfcUAPublic), mustB64(t, rfcAuth), asPriv, make([]byte, 16)); err == nil {
		t.Error("oversized payload accepted")
	}
}
