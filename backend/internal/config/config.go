// Package config loads server configuration from the environment. There is no
// framework here on purpose — Phase 1 has few settings and a plain loader is
// easy to read and test.
package config

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"net/netip"
	"net/url"
	"os"
	"regexp"
	"strconv"
	"strings"
)

// signupNumberRe is E.164: "+", a non-zero digit, 7 to 14 more digits.
var signupNumberRe = regexp.MustCompile(`^\+[1-9]\d{7,14}$`)

// Config is the fully-resolved, validated set of settings the server needs to
// start. Load returns an error rather than letting a bad value surface later
// as a confusing runtime failure.
type Config struct {
	// Port the HTTP server listens on.
	Port string
	// Env is "development", "staging", or "production". Some checks (e.g. a
	// non-empty JWT signing key) are only enforced outside development.
	Env string
	// DatabaseURL is a Postgres connection string (see pgx docs for the format).
	DatabaseURL string
	// JWTSigningKey signs auth tokens (Phase 2). Required outside development.
	JWTSigningKey string
	// AIEndpoint is the base URL of an OpenAI-compatible chat-completions API
	// (Phase 4 receipt scanning) — currently Gemini's OpenAI-compatibility
	// layer, chosen because it is live-verified to actually read images (see
	// docs/adr/0002-ai-receipt-scanning.md; the original choice, Biznet
	// Gio's openai/gpt-oss-20b, was live-tested and confirmed NOT to support
	// vision at all). Must not include a trailing slash; "/chat/completions"
	// is appended to it.
	AIEndpoint string
	// AIAPIKey authenticates to AIEndpoint. Optional until Phase 4's scan
	// endpoint is actually used; the endpoint refuses requests without it.
	AIAPIKey string
	// AIModel is the model name passed to AIEndpoint. Configurable (not
	// hardcoded) so the provider/model can change without a code change.
	// Defaults to Gemini's "-latest" alias rather than a pinned version:
	// live-testing hit a pinned model (gemini-2.5-flash) being deprecated
	// mid-session, so pinning a specific version is a real, not theoretical,
	// maintenance burden here.
	AIModel string
	// ReceiptScanDailyLimitPerUser caps AI receipt scans per user per day
	// (Phase 4), so a free public app has a cost ceiling.
	ReceiptScanDailyLimitPerUser int

	// SMTP* configure outbound email (Phase 9 workspace invites). SMTPHost
	// empty means email is not configured: main.go falls back to a
	// logging-only Mailer instead of failing startup, since a fresh dev
	// environment has no mail server and invites are not required to run
	// the app solo.
	SMTPHost        string
	SMTPPort        int
	SMTPUsername    string
	SMTPPassword    string
	SMTPFromAddress string
	SMTPFromName    string
	// SMTPImplicitTLS selects implicit-TLS-from-connect (typically port 465,
	// "SslOnConnect") vs. plaintext-then-STARTTLS (typically port 587).
	SMTPImplicitTLS bool

	// AppBaseURL is where a workspace-invite link points (e.g.
	// "https://app.catetin.example"); the mobile app / a web landing page
	// owns the actual "/invites/{token}" route.
	AppBaseURL string

	// Admin* configure the internal /admin dashboard (Phase 9d — operator
	// analytics/log panel, never exposed to end users). Empty
	// AdminUser/AdminPassword disables the dashboard entirely (main.go
	// checks this) rather than serving it wide open.
	AdminUser     string
	AdminPassword string
	// GaweanDatabaseURL optionally points at a READ-ONLY role on the
	// sibling gawean-management app's own Postgres, purely to show its
	// total user count on the same dashboard. Left empty by default — that
	// app's database is not this project's to reach into without the
	// credentials being explicitly handed over for this purpose; the
	// dashboard shows "not connected" until it's set.
	GaweanDatabaseURL string
	// AdminErrorLogPath is where scripts/log-watch.py writes newline-delimited
	// JSON error/crash entries it scrapes from both apps' container logs
	// (see docs/ops/production-deployment.md). Read-only from here.
	AdminErrorLogPath string

	// Kirimdev* configure the WhatsApp channel (KirimDev). WhatsApp is off
	// unless WhatsAppEnabled() is true. KirimdevWebhookSecrets is
	// comma-separated so a secret can be rotated with both values live.
	KirimdevAPIKey         string
	KirimdevPhoneNumberID  string
	KirimdevWebhookSecrets []string

	// SignupWhatsAppNumber is the business WhatsApp number (E.164) new users
	// send "DAFTAR <code>" to. Empty disables app signup (503).
	SignupWhatsAppNumber string

	// WebAuthnRPID is the domain passkeys are bound to (e.g. catetin.online);
	// empty turns passkeys off (503). WebAuthnOrigins are the https web
	// origins allowed to use it. AndroidCertSHA256 are the Android app's
	// signing-certificate SHA-256 fingerprints ("AB:CD:…", upper case): they
	// are published in /.well-known/assetlinks.json and become the app's
	// "android:apk-key-hash:" origins (see AndroidOrigins).
	WebAuthnRPID      string
	WebAuthnOrigins   []string
	AndroidCertSHA256 []string

	// WorkersAI* configure Cloudflare Workers AI for text/vision parsing.
	// WorkersAIVisionEndpoint empty means "derive from WorkersAIAccountID".
	WorkersAIAccountID      string
	WorkersAIAPIToken       string
	WorkersAITextModel      string
	WorkersAIVisionModel    string
	WorkersAIVisionEndpoint string

	// R2* configure Cloudflare R2 receipt storage; see R2Enabled.
	R2AccountID       string
	R2AccessKeyID     string
	R2SecretAccessKey string
	R2Bucket          string

	// WAAutopostMinConfidence is the minimum model confidence ([0,1]) for a
	// WhatsApp entry to be posted without confirmation.
	WAAutopostMinConfidence float64
	// WADailyTextLimit / WADailyPhotoLimit cap WhatsApp AI calls per user/day.
	WADailyTextLimit  int
	WADailyPhotoLimit int
	// TrustedProxyCIDRs lists the reverse proxies (e.g. the Docker network
	// Caddy reaches the API over) whose X-Forwarded-For is believed for
	// per-client rate limiting. Empty means RemoteAddr only. From
	// TRUSTED_PROXY_CIDRS, comma-separated; an invalid entry fails startup.
	TrustedProxyCIDRs []netip.Prefix

	// VAPID* configure browser Web Push for admin broadcasts (RFC 8292).
	// All three empty turns push off (broadcasts still show in the app);
	// a partial set fails startup. Generate a pair with
	// "go run ./cmd/vapidkeys". The private key is a secret.
	VAPIDPublicKey  string
	VAPIDPrivateKey string
	VAPIDSubject    string
}

// Load reads and validates configuration from environment variables.
func Load() (Config, error) {
	cfg := Config{
		Port:              getEnv("PORT", "8080"),
		Env:               getEnv("ENV", "development"),
		DatabaseURL:       os.Getenv("DATABASE_URL"),
		JWTSigningKey:     os.Getenv("JWT_SIGNING_KEY"),
		AIEndpoint:        getEnv("AI_ENDPOINT", "https://generativelanguage.googleapis.com/v1beta/openai"),
		AIAPIKey:          os.Getenv("AI_API_KEY"),
		AIModel:           getEnv("AI_MODEL", "gemini-flash-latest"),
		SMTPHost:          os.Getenv("SMTP_HOST"),
		SMTPUsername:      os.Getenv("SMTP_USER"),
		SMTPPassword:      os.Getenv("SMTP_PASSWORD"),
		SMTPFromAddress:   os.Getenv("SMTP_FROM_ADDRESS"),
		SMTPFromName:      getEnv("SMTP_FROM_NAME", "Catetin"),
		AppBaseURL:        getEnv("APP_BASE_URL", "https://app.catetin.example"),
		AdminUser:         os.Getenv("ADMIN_USER"),
		AdminPassword:     os.Getenv("ADMIN_PASSWORD"),
		GaweanDatabaseURL: os.Getenv("GAWEAN_DATABASE_URL"),
		AdminErrorLogPath: getEnv("ADMIN_ERROR_LOG_PATH", "/data/monitor/error-log.jsonl"),

		KirimdevAPIKey:         os.Getenv("KIRIMDEV_API_KEY"),
		KirimdevPhoneNumberID:  os.Getenv("KIRIMDEV_PHONE_NUMBER_ID"),
		KirimdevWebhookSecrets: splitCSV(os.Getenv("KIRIMDEV_WEBHOOK_SECRET")),
		SignupWhatsAppNumber:   strings.TrimSpace(os.Getenv("SIGNUP_WHATSAPP_NUMBER")),

		WorkersAIAccountID:      os.Getenv("WORKERS_AI_ACCOUNT_ID"),
		WorkersAIAPIToken:       os.Getenv("WORKERS_AI_API_TOKEN"),
		WorkersAITextModel:      getEnv("WORKERS_AI_TEXT_MODEL", "@cf/meta/llama-3.3-70b-instruct-fp8-fast"),
		WorkersAIVisionModel:    getEnv("WORKERS_AI_VISION_MODEL", "@cf/meta/llama-3.2-11b-vision-instruct"),
		WorkersAIVisionEndpoint: os.Getenv("WORKERS_AI_VISION_ENDPOINT"),

		R2AccountID:       os.Getenv("R2_ACCOUNT_ID"),
		R2AccessKeyID:     os.Getenv("R2_ACCESS_KEY_ID"),
		R2SecretAccessKey: os.Getenv("R2_SECRET_ACCESS_KEY"),
		R2Bucket:          os.Getenv("R2_BUCKET"),
	}

	limitRaw := getEnv("RECEIPT_SCAN_DAILY_LIMIT_PER_USER", "10")
	limit, err := strconv.Atoi(limitRaw)
	if err != nil {
		return Config{}, fmt.Errorf("invalid RECEIPT_SCAN_DAILY_LIMIT_PER_USER %q: %w", limitRaw, err)
	}
	if limit <= 0 {
		return Config{}, fmt.Errorf("RECEIPT_SCAN_DAILY_LIMIT_PER_USER must be positive, got %d", limit)
	}
	cfg.ReceiptScanDailyLimitPerUser = limit

	confRaw := getEnv("WA_AUTOPOST_MIN_CONFIDENCE", "0.8")
	conf, err := strconv.ParseFloat(confRaw, 64)
	if err != nil {
		return Config{}, fmt.Errorf("invalid WA_AUTOPOST_MIN_CONFIDENCE %q: %w", confRaw, err)
	}
	if !(conf >= 0 && conf <= 1) { // also rejects NaN
		return Config{}, fmt.Errorf("WA_AUTOPOST_MIN_CONFIDENCE must be within [0,1], got %v", conf)
	}
	cfg.WAAutopostMinConfidence = conf

	if cfg.WADailyTextLimit, err = positiveIntEnv("WA_DAILY_TEXT_LIMIT", "50"); err != nil {
		return Config{}, err
	}
	if cfg.WADailyPhotoLimit, err = positiveIntEnv("WA_DAILY_PHOTO_LIMIT", "10"); err != nil {
		return Config{}, err
	}

	// A partial KirimDev config would silently switch WhatsApp off while
	// KirimDev keeps retrying a 404 webhook, so it is a startup error.
	if cfg.KirimdevAPIKey != "" {
		if strings.TrimSpace(cfg.KirimdevPhoneNumberID) == "" {
			return Config{}, fmt.Errorf("KIRIMDEV_API_KEY is set but KIRIMDEV_PHONE_NUMBER_ID is empty")
		}
		if len(cfg.KirimdevWebhookSecrets) == 0 {
			return Config{}, fmt.Errorf("KIRIMDEV_API_KEY is set but KIRIMDEV_WEBHOOK_SECRET is empty")
		}
	}

	if cfg.SignupWhatsAppNumber != "" {
		if !signupNumberRe.MatchString(cfg.SignupWhatsAppNumber) {
			return Config{}, fmt.Errorf("SIGNUP_WHATSAPP_NUMBER must be E.164, e.g. +6281200000000")
		}
		if !cfg.WhatsAppEnabled() {
			return Config{}, fmt.Errorf("SIGNUP_WHATSAPP_NUMBER is set but the KirimDev WhatsApp channel is not configured")
		}
	}

	if err := loadPasskeyConfig(&cfg); err != nil {
		return Config{}, err
	}

	cfg.VAPIDPublicKey = strings.TrimSpace(os.Getenv("VAPID_PUBLIC_KEY"))
	cfg.VAPIDPrivateKey = strings.TrimSpace(os.Getenv("VAPID_PRIVATE_KEY"))
	cfg.VAPIDSubject = strings.TrimSpace(os.Getenv("VAPID_SUBJECT"))
	if set := btoi(cfg.VAPIDPublicKey != "") + btoi(cfg.VAPIDPrivateKey != "") + btoi(cfg.VAPIDSubject != ""); set != 0 && set != 3 {
		return Config{}, fmt.Errorf("VAPID_PUBLIC_KEY, VAPID_PRIVATE_KEY and VAPID_SUBJECT must be set together")
	}

	smtpPortRaw := getEnv("SMTP_PORT", "465")
	smtpPort, err := strconv.Atoi(smtpPortRaw)
	if err != nil {
		return Config{}, fmt.Errorf("invalid SMTP_PORT %q: %w", smtpPortRaw, err)
	}
	cfg.SMTPPort = smtpPort
	// SMTP_IMPLICIT_TLS defaults to true on port 465 ("SslOnConnect", this
	// project's actual mail host) and false otherwise (e.g. 587/STARTTLS);
	// an explicit SMTP_IMPLICIT_TLS always wins.
	implicitTLSDefault := smtpPort == 465
	// Checked against "" as well as unset: docker-compose's ${VAR:-} form sets
	// an empty-but-present env var when the user hasn't overridden it, which
	// os.LookupEnv alone would otherwise mistake for an explicit "false".
	if raw, ok := os.LookupEnv("SMTP_IMPLICIT_TLS"); ok && raw != "" {
		parsed, err := strconv.ParseBool(raw)
		if err != nil {
			return Config{}, fmt.Errorf("invalid SMTP_IMPLICIT_TLS %q: %w", raw, err)
		}
		cfg.SMTPImplicitTLS = parsed
	} else {
		cfg.SMTPImplicitTLS = implicitTLSDefault
	}

	for _, raw := range splitCSV(os.Getenv("TRUSTED_PROXY_CIDRS")) {
		prefix, err := netip.ParsePrefix(raw)
		if err != nil {
			return Config{}, fmt.Errorf("invalid TRUSTED_PROXY_CIDRS entry %q: %w", raw, err)
		}
		cfg.TrustedProxyCIDRs = append(cfg.TrustedProxyCIDRs, prefix.Masked())
	}

	if cfg.DatabaseURL == "" {
		return Config{}, fmt.Errorf("DATABASE_URL is required")
	}

	if cfg.Env != "development" && cfg.JWTSigningKey == "" {
		return Config{}, fmt.Errorf("JWT_SIGNING_KEY is required outside development")
	}

	return cfg, nil
}

func getEnv(key, fallback string) string {
	if v, ok := os.LookupEnv(key); ok && v != "" {
		return v
	}
	return fallback
}

// WhatsAppEnabled reports whether every setting the WhatsApp channel needs is
// present; otherwise the feature stays off.
func (c Config) WhatsAppEnabled() bool {
	return c.KirimdevAPIKey != "" && c.KirimdevPhoneNumberID != "" && len(c.KirimdevWebhookSecrets) > 0
}

// R2Enabled reports whether receipt storage on Cloudflare R2 is fully configured.
// WebPushEnabled reports whether browser Web Push is configured.
func (c Config) WebPushEnabled() bool { return c.VAPIDPrivateKey != "" }

func btoi(b bool) int {
	if b {
		return 1
	}
	return 0
}

func (c Config) R2Enabled() bool {
	return c.R2AccountID != "" && c.R2AccessKeyID != "" && c.R2SecretAccessKey != "" && c.R2Bucket != ""
}

func positiveIntEnv(key, fallback string) (int, error) {
	raw := getEnv(key, fallback)
	n, err := strconv.Atoi(raw)
	if err != nil {
		return 0, fmt.Errorf("invalid %s %q: %w", key, raw, err)
	}
	if n <= 0 {
		return 0, fmt.Errorf("%s must be positive, got %d", key, n)
	}
	return n, nil
}

// splitCSV splits on commas, trims spaces and drops empty items.
// loadPasskeyConfig reads WEBAUTHN_RP_ID, WEBAUTHN_ORIGINS and
// ANDROID_CERT_SHA256. A fingerprint is 32 hex bytes, colons optional; it is
// kept as upper-case "AB:CD:…", the form assetlinks.json expects.
func loadPasskeyConfig(cfg *Config) error {
	cfg.WebAuthnRPID = strings.ToLower(strings.TrimSpace(os.Getenv("WEBAUTHN_RP_ID")))
	cfg.WebAuthnOrigins = splitCSV(os.Getenv("WEBAUTHN_ORIGINS"))
	for _, raw := range splitCSV(os.Getenv("ANDROID_CERT_SHA256")) {
		hexDigits := strings.ToUpper(strings.ReplaceAll(raw, ":", ""))
		b, err := hex.DecodeString(hexDigits)
		if err != nil || len(b) != sha256.Size {
			return fmt.Errorf("ANDROID_CERT_SHA256 entry is not a SHA-256 fingerprint (32 hex bytes)")
		}
		pairs := make([]string, len(b))
		for i, x := range b {
			pairs[i] = fmt.Sprintf("%02X", x)
		}
		cfg.AndroidCertSHA256 = append(cfg.AndroidCertSHA256, strings.Join(pairs, ":"))
	}
	for _, o := range cfg.WebAuthnOrigins {
		u, err := url.Parse(o)
		local := u != nil && u.Scheme == "http" && (u.Hostname() == "localhost" || u.Hostname() == "127.0.0.1")
		if err != nil || u.Host == "" || u.Path != "" || (u.Scheme != "https" && !(local && cfg.Env == "development")) {
			return fmt.Errorf("WEBAUTHN_ORIGINS entry %q must be an https origin like https://catetin.online", o)
		}
	}
	if cfg.WebAuthnRPID != "" && len(cfg.WebAuthnOrigins) == 0 && len(cfg.AndroidCertSHA256) == 0 {
		return fmt.Errorf("WEBAUTHN_RP_ID is set but neither WEBAUTHN_ORIGINS nor ANDROID_CERT_SHA256 is")
	}
	return nil
}

// AndroidOrigins are the WebAuthn origins Android reports for the app:
// "android:apk-key-hash:" + base64url (no padding) of each signing
// certificate's SHA-256.
func (c Config) AndroidOrigins() []string {
	out := make([]string, 0, len(c.AndroidCertSHA256))
	for _, fp := range c.AndroidCertSHA256 {
		b, _ := hex.DecodeString(strings.ReplaceAll(fp, ":", "")) // validated in Load
		out = append(out, "android:apk-key-hash:"+base64.RawURLEncoding.EncodeToString(b))
	}
	return out
}

func splitCSV(raw string) []string {
	var out []string
	for _, part := range strings.Split(raw, ",") {
		if p := strings.TrimSpace(part); p != "" {
			out = append(out, p)
		}
	}
	return out
}
