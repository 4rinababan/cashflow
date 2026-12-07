package config

import (
	"strings"
	"testing"
)

func withEnv(t *testing.T, kv map[string]string, fn func()) {
	t.Helper()
	for k, v := range kv {
		t.Setenv(k, v)
	}
	fn()
}

func TestLoad_UsesDefaultsWhenOptionalVarsAreMissing(t *testing.T) {
	withEnv(t, map[string]string{
		"DATABASE_URL": "postgres://user:pass@localhost:5432/db",
	}, func() {
		cfg, err := Load()
		if err != nil {
			t.Fatalf("Load() error = %v, want nil", err)
		}
		if cfg.Port != "8080" {
			t.Errorf("Port = %q, want 8080", cfg.Port)
		}
		if cfg.Env != "development" {
			t.Errorf("Env = %q, want development", cfg.Env)
		}
		if cfg.ReceiptScanDailyLimitPerUser != 10 {
			t.Errorf("ReceiptScanDailyLimitPerUser = %d, want 10", cfg.ReceiptScanDailyLimitPerUser)
		}
	})
}

func TestLoad_RequiresDatabaseURL(t *testing.T) {
	withEnv(t, map[string]string{"DATABASE_URL": ""}, func() {
		if _, err := Load(); err == nil {
			t.Fatal("Load() error = nil, want an error for a missing DATABASE_URL")
		}
	})
}

func TestLoad_RequiresJWTSigningKeyOutsideDevelopment(t *testing.T) {
	withEnv(t, map[string]string{
		"DATABASE_URL":    "postgres://user:pass@localhost:5432/db",
		"ENV":             "production",
		"JWT_SIGNING_KEY": "",
	}, func() {
		if _, err := Load(); err == nil {
			t.Fatal("Load() error = nil, want an error for a missing JWT_SIGNING_KEY in production")
		}
	})
}

func TestLoad_RejectsANonPositiveReceiptScanLimit(t *testing.T) {
	withEnv(t, map[string]string{
		"DATABASE_URL":                      "postgres://user:pass@localhost:5432/db",
		"RECEIPT_SCAN_DAILY_LIMIT_PER_USER": "0",
	}, func() {
		if _, err := Load(); err == nil {
			t.Fatal("Load() error = nil, want an error for a non-positive scan limit")
		}
	})
}

func TestLoad_RejectsANonNumericReceiptScanLimit(t *testing.T) {
	withEnv(t, map[string]string{
		"DATABASE_URL":                      "postgres://user:pass@localhost:5432/db",
		"RECEIPT_SCAN_DAILY_LIMIT_PER_USER": "not-a-number",
	}, func() {
		if _, err := Load(); err == nil {
			t.Fatal("Load() error = nil, want an error for a non-numeric scan limit")
		}
	})
}

func TestLoad_SMTPImplicitTLSDefaultsFromThePort(t *testing.T) {
	withEnv(t, map[string]string{
		"DATABASE_URL": "postgres://user:pass@localhost:5432/db",
		"SMTP_PORT":    "465",
	}, func() {
		cfg, err := Load()
		if err != nil {
			t.Fatalf("Load() error = %v", err)
		}
		if !cfg.SMTPImplicitTLS {
			t.Error("SMTPImplicitTLS = false, want true by default on port 465")
		}
	})

	withEnv(t, map[string]string{
		"DATABASE_URL": "postgres://user:pass@localhost:5432/db",
		"SMTP_PORT":    "587",
	}, func() {
		cfg, err := Load()
		if err != nil {
			t.Fatalf("Load() error = %v", err)
		}
		if cfg.SMTPImplicitTLS {
			t.Error("SMTPImplicitTLS = true, want false by default on port 587")
		}
	})
}

func TestLoad_SMTPImplicitTLSIgnoresAnEmptyOverride(t *testing.T) {
	// Mirrors docker-compose's ${VAR:-} form, which sets an empty-but-present
	// env var rather than leaving it unset when the user hasn't overridden it.
	withEnv(t, map[string]string{
		"DATABASE_URL":      "postgres://user:pass@localhost:5432/db",
		"SMTP_PORT":         "465",
		"SMTP_IMPLICIT_TLS": "",
	}, func() {
		cfg, err := Load()
		if err != nil {
			t.Fatalf("Load() error = %v, want the empty override to be ignored, not rejected", err)
		}
		if !cfg.SMTPImplicitTLS {
			t.Error("SMTPImplicitTLS = false, want the port-465 default to still apply")
		}
	})
}

func TestLoad_SMTPImplicitTLSExplicitOverrideWins(t *testing.T) {
	withEnv(t, map[string]string{
		"DATABASE_URL":      "postgres://user:pass@localhost:5432/db",
		"SMTP_PORT":         "465",
		"SMTP_IMPLICIT_TLS": "false",
	}, func() {
		cfg, err := Load()
		if err != nil {
			t.Fatalf("Load() error = %v", err)
		}
		if cfg.SMTPImplicitTLS {
			t.Error("SMTPImplicitTLS = true, want the explicit false override to win over the port-465 default")
		}
	})
}

const testDBURL = "postgres://user:pass@localhost:5432/db"

func TestLoad_WhatsAppDisabledWithoutKeys(t *testing.T) {
	withEnv(t, map[string]string{"DATABASE_URL": testDBURL}, func() {
		cfg, err := Load()
		if err != nil {
			t.Fatalf("Load() error = %v, want nil", err)
		}
		if cfg.WhatsAppEnabled() {
			t.Error("WhatsAppEnabled() = true, want false without KIRIMDEV_* keys")
		}
		if cfg.R2Enabled() {
			t.Error("R2Enabled() = true, want false without R2_* keys")
		}
	})
}

func TestLoad_WhatsAppEnabledWithAllKeys(t *testing.T) {
	withEnv(t, map[string]string{
		"DATABASE_URL":             testDBURL,
		"KIRIMDEV_API_KEY":         "k",
		"KIRIMDEV_PHONE_NUMBER_ID": "p",
		"KIRIMDEV_WEBHOOK_SECRET":  "s",
	}, func() {
		cfg, err := Load()
		if err != nil {
			t.Fatalf("Load() error = %v, want nil", err)
		}
		if !cfg.WhatsAppEnabled() {
			t.Error("WhatsAppEnabled() = false, want true")
		}
	})
}

func TestLoad_WebhookSecretsSplitAndTrimmed(t *testing.T) {
	withEnv(t, map[string]string{
		"DATABASE_URL":            testDBURL,
		"KIRIMDEV_WEBHOOK_SECRET": "a, b,, ",
	}, func() {
		cfg, err := Load()
		if err != nil {
			t.Fatalf("Load() error = %v, want nil", err)
		}
		want := []string{"a", "b"}
		if len(cfg.KirimdevWebhookSecrets) != len(want) ||
			cfg.KirimdevWebhookSecrets[0] != "a" || cfg.KirimdevWebhookSecrets[1] != "b" {
			t.Errorf("KirimdevWebhookSecrets = %v, want %v", cfg.KirimdevWebhookSecrets, want)
		}
	})
}

func TestLoad_AutopostConfidenceOutOfRange(t *testing.T) {
	for _, v := range []string{"1.5", "-0.1", "abc"} {
		t.Run(v, func(t *testing.T) {
			withEnv(t, map[string]string{
				"DATABASE_URL":               testDBURL,
				"WA_AUTOPOST_MIN_CONFIDENCE": v,
			}, func() {
				if _, err := Load(); err == nil {
					t.Errorf("Load() error = nil for WA_AUTOPOST_MIN_CONFIDENCE=%q, want an error", v)
				}
			})
		})
	}
}

func TestLoad_WADefaults(t *testing.T) {
	withEnv(t, map[string]string{"DATABASE_URL": testDBURL}, func() {
		cfg, err := Load()
		if err != nil {
			t.Fatalf("Load() error = %v, want nil", err)
		}
		if cfg.WAAutopostMinConfidence != 0.8 {
			t.Errorf("WAAutopostMinConfidence = %v, want 0.8", cfg.WAAutopostMinConfidence)
		}
		if cfg.WADailyTextLimit != 50 {
			t.Errorf("WADailyTextLimit = %d, want 50", cfg.WADailyTextLimit)
		}
		if cfg.WADailyPhotoLimit != 10 {
			t.Errorf("WADailyPhotoLimit = %d, want 10", cfg.WADailyPhotoLimit)
		}
		if cfg.WorkersAITextModel != "@cf/meta/llama-3.3-70b-instruct-fp8-fast" {
			t.Errorf("WorkersAITextModel = %q", cfg.WorkersAITextModel)
		}
		if cfg.WorkersAIVisionModel != "@cf/meta/llama-3.2-11b-vision-instruct" {
			t.Errorf("WorkersAIVisionModel = %q", cfg.WorkersAIVisionModel)
		}
	})
}

func TestLoad_RejectsNonPositiveWALimits(t *testing.T) {
	for _, k := range []string{"WA_DAILY_TEXT_LIMIT", "WA_DAILY_PHOTO_LIMIT"} {
		for _, v := range []string{"0", "-3", "x"} {
			t.Run(k+"="+v, func(t *testing.T) {
				withEnv(t, map[string]string{"DATABASE_URL": testDBURL, k: v}, func() {
					if _, err := Load(); err == nil {
						t.Errorf("Load() error = nil for %s=%q, want an error", k, v)
					}
				})
			})
		}
	}
}

func TestLoad_R2EnabledNeedsAllFour(t *testing.T) {
	full := map[string]string{
		"DATABASE_URL":         testDBURL,
		"R2_ACCOUNT_ID":        "a",
		"R2_ACCESS_KEY_ID":     "b",
		"R2_SECRET_ACCESS_KEY": "c",
		"R2_BUCKET":            "d",
	}
	t.Run("all set", func(t *testing.T) {
		withEnv(t, full, func() {
			cfg, err := Load()
			if err != nil {
				t.Fatalf("Load() error = %v", err)
			}
			if !cfg.R2Enabled() {
				t.Error("R2Enabled() = false, want true")
			}
		})
	})
	t.Run("bucket only", func(t *testing.T) {
		withEnv(t, map[string]string{"DATABASE_URL": testDBURL, "R2_BUCKET": "d"}, func() {
			cfg, _ := Load()
			if cfg.R2Enabled() {
				t.Error("R2Enabled() = true with only bucket set, want false")
			}
		})
	})
}

func TestLoad_PartialKirimdevConfigFails(t *testing.T) {
	cases := map[string]map[string]string{
		"missing phone id": {"KIRIMDEV_API_KEY": "k", "KIRIMDEV_WEBHOOK_SECRET": "s"},
		"missing secret":   {"KIRIMDEV_API_KEY": "k", "KIRIMDEV_PHONE_NUMBER_ID": "p"},
		"blank secret":     {"KIRIMDEV_API_KEY": "k", "KIRIMDEV_PHONE_NUMBER_ID": "p", "KIRIMDEV_WEBHOOK_SECRET": " , "},
	}
	for name, env := range cases {
		env["DATABASE_URL"] = testDBURL
		t.Run(name, func(t *testing.T) {
			withEnv(t, env, func() {
				if _, err := Load(); err == nil {
					t.Error("Load() error = nil, want an error")
				}
			})
		})
	}
}

func TestLoad_TrustedProxyCIDRsParsesAList(t *testing.T) {
	withEnv(t, map[string]string{
		"DATABASE_URL":        "postgres://user:pass@localhost:5432/db",
		"TRUSTED_PROXY_CIDRS": " 172.18.0.0/16 , fd00::/8 ,",
	}, func() {
		cfg, err := Load()
		if err != nil {
			t.Fatalf("Load() error = %v", err)
		}
		if len(cfg.TrustedProxyCIDRs) != 2 || cfg.TrustedProxyCIDRs[0].String() != "172.18.0.0/16" {
			t.Fatalf("TrustedProxyCIDRs = %v", cfg.TrustedProxyCIDRs)
		}
	})
}

func TestLoad_TrustedProxyCIDRsEmptyByDefault(t *testing.T) {
	withEnv(t, map[string]string{
		"DATABASE_URL":        "postgres://user:pass@localhost:5432/db",
		"TRUSTED_PROXY_CIDRS": "",
	}, func() {
		cfg, err := Load()
		if err != nil {
			t.Fatalf("Load() error = %v", err)
		}
		if len(cfg.TrustedProxyCIDRs) != 0 {
			t.Fatalf("TrustedProxyCIDRs = %v, want empty", cfg.TrustedProxyCIDRs)
		}
	})
}

func TestLoad_TrustedProxyCIDRsRejectsAnInvalidEntry(t *testing.T) {
	for _, bad := range []string{"172.18.0.1", "not-a-cidr", "10.0.0.0/33"} {
		withEnv(t, map[string]string{
			"DATABASE_URL":        "postgres://user:pass@localhost:5432/db",
			"TRUSTED_PROXY_CIDRS": bad,
		}, func() {
			if _, err := Load(); err == nil {
				t.Errorf("Load() with TRUSTED_PROXY_CIDRS=%q error = nil, want an error", bad)
			}
		})
	}
}

func TestLoad_SignupWhatsAppNumber(t *testing.T) {
	wa := map[string]string{
		"DATABASE_URL":             "postgres://user:pass@localhost:5432/db",
		"KIRIMDEV_API_KEY":         "k",
		"KIRIMDEV_PHONE_NUMBER_ID": "p",
		"KIRIMDEV_WEBHOOK_SECRET":  "s",
	}
	t.Run("E.164 with WhatsApp configured is accepted", func(t *testing.T) {
		wa["SIGNUP_WHATSAPP_NUMBER"] = " +6281100000000 "
		withEnv(t, wa, func() {
			cfg, err := Load()
			if err != nil || cfg.SignupWhatsAppNumber != "+6281100000000" {
				t.Fatalf("Load() = %q, %v", cfg.SignupWhatsAppNumber, err)
			}
		})
	})
	t.Run("local format is rejected", func(t *testing.T) {
		wa["SIGNUP_WHATSAPP_NUMBER"] = "081100000000"
		withEnv(t, wa, func() {
			if _, err := Load(); err == nil {
				t.Fatal("Load() error = nil, want an error for a non-E.164 number")
			}
		})
	})
	t.Run("without the WhatsApp channel it is rejected", func(t *testing.T) {
		withEnv(t, map[string]string{
			"DATABASE_URL":           "postgres://user:pass@localhost:5432/db",
			"KIRIMDEV_API_KEY":       "",
			"SIGNUP_WHATSAPP_NUMBER": "+6281100000000",
		}, func() {
			if _, err := Load(); err == nil {
				t.Fatal("Load() error = nil, want an error: signup needs the WhatsApp channel")
			}
		})
	})
}

func TestLoad_PasskeyConfig(t *testing.T) {
	const fp = "ab:cd:ef:01:23:45:67:89:ab:cd:ef:01:23:45:67:89:ab:cd:ef:01:23:45:67:89:ab:cd:ef:01:23:45:67:89"
	base := func(extra map[string]string) map[string]string {
		m := map[string]string{"DATABASE_URL": "postgres://user:pass@localhost:5432/db"}
		for k, v := range extra {
			m[k] = v
		}
		return m
	}
	t.Run("fingerprints are normalized and become android origins", func(t *testing.T) {
		withEnv(t, base(map[string]string{
			"WEBAUTHN_RP_ID": "Catetin.Online", "WEBAUTHN_ORIGINS": "https://catetin.online",
			"ANDROID_CERT_SHA256": strings.ReplaceAll(fp, ":", ""),
		}), func() {
			cfg, err := Load()
			if err != nil {
				t.Fatal(err)
			}
			if cfg.WebAuthnRPID != "catetin.online" || cfg.AndroidCertSHA256[0] != strings.ToUpper(fp) {
				t.Fatalf("rp = %q, fp = %v", cfg.WebAuthnRPID, cfg.AndroidCertSHA256)
			}
			want := "android:apk-key-hash:q83vASNFZ4mrze8BI0VniavN7wEjRWeJq83vASNFZ4k"
			if got := cfg.AndroidOrigins(); len(got) != 1 || got[0] != want {
				t.Fatalf("AndroidOrigins = %v, want [%s]", got, want)
			}
		})
	})
	for name, env := range map[string]map[string]string{
		"short fingerprint":       {"ANDROID_CERT_SHA256": "AB:CD"},
		"http origin":             {"WEBAUTHN_RP_ID": "catetin.online", "WEBAUTHN_ORIGINS": "http://catetin.online"},
		"origin with a path":      {"WEBAUTHN_RP_ID": "catetin.online", "WEBAUTHN_ORIGINS": "https://catetin.online/app"},
		"rp id without an origin": {"WEBAUTHN_RP_ID": "catetin.online"},
	} {
		t.Run(name+" is rejected", func(t *testing.T) {
			withEnv(t, base(env), func() {
				if _, err := Load(); err == nil {
					t.Fatal("Load() error = nil")
				}
			})
		})
	}
}
