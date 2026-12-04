package whatsapp

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"strconv"
	"strings"
	"time"
)

// signatureTolerance is how far the signed timestamp may differ from now.
const signatureTolerance = 300 * time.Second

var errBadSignature = errors.New("invalid webhook signature")

// VerifySignature checks an X-Kirim-Signature header ("t=<unix>,v1=<hex>[,v1=<hex>]").
// The MAC is HMAC-SHA256 over "{t}.{body}"; any secret matching any v1 passes
// (secret rotation). One generic error is returned for every failure so
// callers cannot leak which part was wrong.
func VerifySignature(header string, body []byte, secrets []string, now time.Time) error {
	var ts string
	var sigs [][]byte
	for _, part := range strings.Split(header, ",") {
		k, v, ok := strings.Cut(strings.TrimSpace(part), "=")
		if !ok {
			continue
		}
		switch k {
		case "t":
			ts = v
		case "v1":
			if b, err := hex.DecodeString(v); err == nil && len(b) > 0 {
				sigs = append(sigs, b)
			}
		}
	}
	t, err := strconv.ParseInt(ts, 10, 64)
	if err != nil || len(sigs) == 0 {
		return errBadSignature
	}
	if d := now.Sub(time.Unix(t, 0)); d > signatureTolerance || d < -signatureTolerance {
		return errBadSignature
	}
	matched := false
	for _, secret := range secrets {
		if secret == "" {
			continue
		}
		m := hmac.New(sha256.New, []byte(secret))
		m.Write([]byte(ts + "."))
		m.Write(body)
		want := m.Sum(nil)
		for _, got := range sigs {
			if hmac.Equal(want, got) {
				matched = true
			}
		}
	}
	if !matched {
		return errBadSignature
	}
	return nil
}
