package whatsapp

import (
	"errors"
	"time"
)

// Sentinel errors returned by ValidateOccurredOn.
var (
	ErrDateInFuture = errors.New("date is in the future")
	ErrDateTooOld   = errors.New("date is more than 366 days ago")
	ErrDateInvalid  = errors.New("date must be YYYY-MM-DD")
)

// maxAgeDays is how far back a transaction may be dated.
const maxAgeDays = 366

// Jakarta is Asia/Jakarta. Indonesia has no DST, so a fixed UTC+7 zone is an
// exact fallback when tzdata is missing (no time/tzdata import, saving binary
// size).
var Jakarta = loadJakarta()

func loadJakarta() *time.Location {
	if loc, err := time.LoadLocation("Asia/Jakarta"); err == nil {
		return loc
	}
	return time.FixedZone("WIB", 7*3600)
}

// Today returns midnight of now's calendar day in Jakarta.
func Today(now time.Time) time.Time {
	n := now.In(Jakarta)
	return time.Date(n.Year(), n.Month(), n.Day(), 0, 0, 0, 0, Jakarta)
}

// ValidateOccurredOn parses an ISO date (YYYY-MM-DD). Empty means today.
// The result is that date at 12:00 Jakarta.
func ValidateOccurredOn(isoDate string, now time.Time) (time.Time, error) {
	today := Today(now)
	day := today
	if isoDate != "" {
		d, err := time.ParseInLocation("2006-01-02", isoDate, Jakarta)
		if err != nil {
			return time.Time{}, ErrDateInvalid
		}
		day = d
	}
	if day.After(today) {
		return time.Time{}, ErrDateInFuture
	}
	if day.Before(today.AddDate(0, 0, -maxAgeDays)) {
		return time.Time{}, ErrDateTooOld
	}
	return time.Date(day.Year(), day.Month(), day.Day(), 12, 0, 0, 0, Jakarta), nil
}
