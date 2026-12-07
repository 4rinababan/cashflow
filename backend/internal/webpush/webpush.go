// Package webpush sends Web Push messages (RFC 8030) to browser push
// services: the payload is encrypted for the subscription (RFC 8291,
// "aes128gcm" content coding from RFC 8188) and the request is signed with
// the server's VAPID key (RFC 8292). Standard library only.
package webpush

import (
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/ecdh"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/hkdf"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// Subscription is what the browser's PushManager.subscribe() returns.
type Subscription struct {
	Endpoint string
	P256dh   string // base64url, the browser's P-256 public key (65 bytes)
	Auth     string // base64url, the 16-byte auth secret
}

// ErrGone means the push service says the subscription no longer exists
// (404 or 410); the caller should delete it.
var ErrGone = errors.New("push subscription gone")

// ErrInvalidSubscription is a malformed endpoint or key.
var ErrInvalidSubscription = errors.New("invalid push subscription")

var b64 = base64.RawURLEncoding

// pushHostSuffixes are the browser push services we will send to. The
// endpoint is supplied by a client, so anything else is refused: the server
// must never POST to an arbitrary URL (SSRF).
var pushHostSuffixes = []string{
	"fcm.googleapis.com",                // Chrome, Edge (Chromium), Android browsers
	"push.services.mozilla.com",         // Firefox
	"updates.push.services.mozilla.com", // Firefox
	".push.apple.com",                   // Safari (macOS, iOS home-screen apps)
	".notify.windows.com",               // legacy Edge
}

// ValidEndpoint reports whether raw is an https URL on a known push service.
func ValidEndpoint(raw string) bool {
	if len(raw) > 1024 {
		return false
	}
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" || u.User != nil || u.Host == "" {
		return false
	}
	if p := u.Port(); p != "" && p != "443" {
		return false
	}
	host := strings.ToLower(u.Hostname())
	if net.ParseIP(host) != nil {
		return false
	}
	for _, s := range pushHostSuffixes {
		if strings.HasPrefix(s, ".") {
			if strings.HasSuffix(host, s) {
				return true
			}
		} else if host == s {
			return true
		}
	}
	return false
}

// ValidKeys reports whether p256dh is a P-256 public key and auth is 16 bytes.
func ValidKeys(p256dh, auth string) bool {
	pub, err := b64.DecodeString(p256dh)
	if err != nil {
		return false
	}
	if _, err := ecdh.P256().NewPublicKey(pub); err != nil {
		return false
	}
	a, err := b64.DecodeString(auth)
	return err == nil && len(a) == 16
}

// recordSize is the RFC 8188 record size advertised in the header; every
// message here fits in one record.
const recordSize = 4096

// maxPlaintext keeps a message inside one record and under the 4 KB most
// push services accept.
const maxPlaintext = 3000

// encrypt builds the aes128gcm body for one message (RFC 8291 section 3).
// asPriv is a fresh ephemeral key and salt 16 random bytes, except in tests.
func encrypt(plaintext, uaPublic, authSecret []byte, asPriv *ecdh.PrivateKey, salt []byte) ([]byte, error) {
	if len(plaintext) > maxPlaintext {
		return nil, fmt.Errorf("push payload too large: %d bytes", len(plaintext))
	}
	uaPub, err := ecdh.P256().NewPublicKey(uaPublic)
	if err != nil {
		return nil, ErrInvalidSubscription
	}
	ecdhSecret, err := asPriv.ECDH(uaPub)
	if err != nil {
		return nil, err
	}
	asPublic := asPriv.PublicKey().Bytes()

	// IKM = HKDF(auth_secret, ecdh_secret, "WebPush: info" || 0x00 || ua_public || as_public, 32)
	keyInfo := append(append([]byte("WebPush: info\x00"), uaPublic...), asPublic...)
	ikm, err := hkdf.Key(sha256.New, ecdhSecret, authSecret, string(keyInfo), 32)
	if err != nil {
		return nil, err
	}
	cek, err := hkdf.Key(sha256.New, ikm, salt, "Content-Encoding: aes128gcm\x00", 16)
	if err != nil {
		return nil, err
	}
	nonce, err := hkdf.Key(sha256.New, ikm, salt, "Content-Encoding: nonce\x00", 12)
	if err != nil {
		return nil, err
	}

	block, err := aes.NewCipher(cek)
	if err != nil {
		return nil, err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	// One record: the plaintext followed by the 0x02 "last record" delimiter.
	record := append(append([]byte{}, plaintext...), 0x02)

	var out bytes.Buffer
	out.Write(salt)
	_ = binary.Write(&out, binary.BigEndian, uint32(recordSize))
	out.WriteByte(byte(len(asPublic)))
	out.Write(asPublic)
	out.Write(gcm.Seal(nil, nonce, record, nil))
	return out.Bytes(), nil
}

// VAPID is the application server's identity (RFC 8292).
type VAPID struct {
	key       *ecdsa.PrivateKey
	publicB64 string
	subject   string // "mailto:..." or an https URL
}

// NewVAPID parses a base64url private scalar (32 bytes) and checks it against
// the configured base64url public key, so a mismatched pair fails at startup.
func NewVAPID(privateB64, publicB64, subject string) (*VAPID, error) {
	d, err := b64.DecodeString(privateB64)
	if err != nil || len(d) != 32 {
		return nil, errors.New("VAPID_PRIVATE_KEY must be 32 bytes, base64url")
	}
	priv, err := ecdh.P256().NewPrivateKey(d)
	if err != nil {
		return nil, fmt.Errorf("VAPID_PRIVATE_KEY: %w", err)
	}
	if b64.EncodeToString(priv.PublicKey().Bytes()) != publicB64 {
		return nil, errors.New("VAPID_PUBLIC_KEY does not match VAPID_PRIVATE_KEY")
	}
	if !strings.HasPrefix(subject, "mailto:") && !strings.HasPrefix(subject, "https://") {
		return nil, errors.New("VAPID_SUBJECT must start with mailto: or https://")
	}
	key, err := ecdsa.ParseRawPrivateKey(elliptic.P256(), d)
	if err != nil {
		return nil, fmt.Errorf("VAPID_PRIVATE_KEY: %w", err)
	}
	return &VAPID{key: key, publicB64: publicB64, subject: subject}, nil
}

// PublicKey is what the browser passes to subscribe() as applicationServerKey.
func (v *VAPID) PublicKey() string { return v.publicB64 }

// GenerateVAPIDKeys returns a new base64url private scalar and public key.
func GenerateVAPIDKeys() (privateB64, publicB64 string, err error) {
	k, err := ecdh.P256().GenerateKey(rand.Reader)
	if err != nil {
		return "", "", err
	}
	return b64.EncodeToString(k.Bytes()), b64.EncodeToString(k.PublicKey().Bytes()), nil
}

// authorization builds the "vapid t=<jwt>, k=<key>" header for endpoint.
func (v *VAPID) authorization(endpoint string, now time.Time) (string, error) {
	u, err := url.Parse(endpoint)
	if err != nil {
		return "", err
	}
	header := b64.EncodeToString([]byte(`{"typ":"JWT","alg":"ES256"}`))
	claims, err := json.Marshal(map[string]any{
		"aud": u.Scheme + "://" + u.Host,
		"exp": now.Add(12 * time.Hour).Unix(),
		"sub": v.subject,
	})
	if err != nil {
		return "", err
	}
	signingInput := header + "." + b64.EncodeToString(claims)
	digest := sha256.Sum256([]byte(signingInput))
	r, s, err := ecdsa.Sign(rand.Reader, v.key, digest[:])
	if err != nil {
		return "", err
	}
	sig := make([]byte, 64)
	r.FillBytes(sig[:32])
	s.FillBytes(sig[32:])
	return "vapid t=" + signingInput + "." + b64.EncodeToString(sig) + ", k=" + v.publicB64, nil
}

// Sender delivers encrypted messages to push services.
type Sender struct {
	vapid  *VAPID
	client *http.Client
	now    func() time.Time
}

// NewSender returns a Sender with a 10 s timeout that never follows
// redirects (a redirect could point anywhere).
func NewSender(v *VAPID) *Sender {
	return &Sender{
		vapid: v,
		client: &http.Client{
			Timeout:       10 * time.Second,
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		},
		now: time.Now,
	}
}

// PublicKey is the VAPID public key for clients.
func (s *Sender) PublicKey() string { return s.vapid.PublicKey() }

// Send encrypts payload for sub and posts it with a one-day TTL. It returns
// ErrGone when the subscription has expired, ErrInvalidSubscription for a
// bad endpoint or key, and an error for any other non-2xx reply.
func (s *Sender) Send(ctx context.Context, sub Subscription, payload []byte) error {
	if !ValidEndpoint(sub.Endpoint) {
		return ErrInvalidSubscription
	}
	uaPublic, err := b64.DecodeString(sub.P256dh)
	if err != nil {
		return ErrInvalidSubscription
	}
	authSecret, err := b64.DecodeString(sub.Auth)
	if err != nil || len(authSecret) != 16 {
		return ErrInvalidSubscription
	}
	asPriv, err := ecdh.P256().GenerateKey(rand.Reader)
	if err != nil {
		return err
	}
	salt := make([]byte, 16)
	if _, err := rand.Read(salt); err != nil {
		return err
	}
	body, err := encrypt(payload, uaPublic, authSecret, asPriv, salt)
	if err != nil {
		return err
	}
	authz, err := s.vapid.authorization(sub.Endpoint, s.now())
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, sub.Endpoint, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", authz)
	req.Header.Set("Content-Encoding", "aes128gcm")
	req.Header.Set("Content-Type", "application/octet-stream")
	req.Header.Set("TTL", "86400")
	req.Header.Set("Urgency", "normal")
	resp, err := s.client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
	switch {
	case resp.StatusCode == http.StatusNotFound || resp.StatusCode == http.StatusGone:
		return ErrGone
	case resp.StatusCode >= 200 && resp.StatusCode < 300:
		return nil
	default:
		// The body may echo request details, so only the status is reported.
		return fmt.Errorf("push service %s returned HTTP %d", req.URL.Host, resp.StatusCode)
	}
}
