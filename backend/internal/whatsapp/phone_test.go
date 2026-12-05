package whatsapp

import "testing"

func TestNormalizePhone(t *testing.T) {
	good := map[string]string{
		"+62 812-3456-7890": "+6281234567890",
		"0812 3456 7890":    "+6281234567890",
		"6281234567890":     "+6281234567890",
		"+62(812)3456-7890": "+6281234567890",
		"+14155550123":      "+14155550123",
	}
	for in, want := range good {
		got, err := NormalizePhone(in)
		if err != nil || got != want {
			t.Errorf("NormalizePhone(%q) = %q, %v; want %q", in, got, err, want)
		}
	}
	for _, in := range []string{"12345", "", "+0812", "abc", "+62812", "0812345678901234567"} {
		if got, err := NormalizePhone(in); err == nil {
			t.Errorf("NormalizePhone(%q) = %q, want error", in, got)
		}
	}
}
