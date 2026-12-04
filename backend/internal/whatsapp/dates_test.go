package whatsapp

import (
	"errors"
	"testing"
	"time"
)

var testNow = time.Date(2026, 12, 3, 17, 30, 0, 0, time.UTC)

func TestValidateOccurredOn(t *testing.T) {
	tests := []struct {
		in      string
		want    string
		wantErr error
	}{
		{"", "2026-12-04", nil},
		{"2026-12-03", "2026-12-03", nil},
		{"2026-12-04", "2026-12-04", nil},
		{"2025-12-03", "2025-12-03", nil},
		{"2026-12-05", "", ErrDateInFuture},
		{"2025-12-02", "", ErrDateTooOld},
		{"30/11/2026", "", ErrDateInvalid},
		{"2026-02-30", "", ErrDateInvalid},
	}
	for _, tt := range tests {
		got, err := ValidateOccurredOn(tt.in, testNow)
		if !errors.Is(err, tt.wantErr) {
			t.Errorf("%q: err = %v, want %v", tt.in, err, tt.wantErr)
			continue
		}
		if err != nil {
			continue
		}
		if got.Format("2006-01-02") != tt.want || got.Hour() != 12 || got.Location() != Jakarta {
			t.Errorf("%q: got %v, want %s 12:00 Jakarta", tt.in, got, tt.want)
		}
	}
}

func TestToday_AroundMidnightUTC(t *testing.T) {
	got := Today(testNow)
	if got.Format("2006-01-02 15:04") != "2026-12-04 00:00" {
		t.Errorf("got %v", got)
	}
}
