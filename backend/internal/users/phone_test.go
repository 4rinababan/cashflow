package users

import "testing"

func TestNormalizePhone(t *testing.T) {
	ok := map[string]string{
		"0812-3456-7890":     "+6281234567890",
		"62 812 3456 7890":   "+6281234567890",
		"+62 (812) 34567890": "+6281234567890",
		"+14155550100":       "+14155550100",
	}
	for in, want := range ok {
		if got, err := NormalizePhone(in); err != nil || got != want {
			t.Errorf("NormalizePhone(%q) = %q, %v; want %q", in, got, err, want)
		}
	}
	for _, in := range []string{"", "812345678", "+0812", "08abc", "+62812345678901234"} {
		if _, err := NormalizePhone(in); err == nil {
			t.Errorf("NormalizePhone(%q) error = nil, want ErrInvalidPhone", in)
		}
	}
}
