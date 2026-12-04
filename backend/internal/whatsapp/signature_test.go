package whatsapp

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"testing"
	"time"
)

func sign(secret string, t int64, body []byte) string {
	m := hmac.New(sha256.New, []byte(secret))
	fmt.Fprintf(m, "%d.", t)
	m.Write(body)
	return hex.EncodeToString(m.Sum(nil))
}

func TestVerifySignature(t *testing.T) {
	now := time.Unix(1733300000, 0)
	body := []byte(`{"a":1}`)
	good := func(secret string, ts int64) string {
		return fmt.Sprintf("t=%d,v1=%s", ts, sign(secret, ts, body))
	}
	cases := []struct {
		name    string
		header  string
		secrets []string
		ok      bool
	}{
		{"valid", good("s1", now.Unix()), []string{"s1"}, true},
		{"wrong secret", good("s2", now.Unix()), []string{"s1"}, false},
		{"stale", good("s1", now.Unix()-301), []string{"s1"}, false},
		{"edge 300s ok", good("s1", now.Unix()-300), []string{"s1"}, true},
		{"future too far", good("s1", now.Unix()+301), []string{"s1"}, false},
		{"rotation second secret", good("s2", now.Unix()), []string{"s1", "s2"}, true},
		{"rotation second v1", fmt.Sprintf("t=%d,v1=%s,v1=%s", now.Unix(), "deadbeef", sign("s1", now.Unix(), body)), []string{"s1"}, true},
		{"empty header", "", []string{"s1"}, false},
		{"no t", "v1=" + sign("s1", 1, body), []string{"s1"}, false},
		{"no v1", fmt.Sprintf("t=%d", now.Unix()), []string{"s1"}, false},
		{"bad t", "t=abc,v1=00", []string{"s1"}, false},
		{"non-hex v1", fmt.Sprintf("t=%d,v1=zz", now.Unix()), []string{"s1"}, false},
		{"no secrets", good("s1", now.Unix()), nil, false},
		{"empty secret never matches", good("", now.Unix()), []string{""}, false},
		{"garbage", "hello", []string{"s1"}, false},
	}
	for _, c := range cases {
		err := VerifySignature(c.header, body, c.secrets, now)
		if (err == nil) != c.ok {
			t.Errorf("%s: err=%v want ok=%v", c.name, err, c.ok)
		}
	}
	if err := VerifySignature(good("s1", now.Unix()), []byte(`{"a":2}`), []string{"s1"}, now); err == nil {
		t.Error("tampered body accepted")
	}
}
