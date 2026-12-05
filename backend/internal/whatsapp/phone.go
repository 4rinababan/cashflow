package whatsapp

import (
	"errors"
	"regexp"
	"strings"
)

// ErrInvalidPhone means a phone number could not be turned into E.164.
var ErrInvalidPhone = errors.New("invalid phone number")

var e164Re = regexp.MustCompile(`^\+[1-9]\d{7,14}$`)

// NormalizePhone strips spaces, dashes, dots and parentheses and returns the
// number as E.164: "08…" becomes "+628…", "628…" becomes "+628…", "+…" is
// kept. Anything else (including bare digits with another prefix, which
// would be ambiguous) is rejected.
func NormalizePhone(raw string) (string, error) {
	s := strings.Map(func(r rune) rune {
		switch r {
		case ' ', '-', '.', '(', ')', '\t':
			return -1
		}
		return r
	}, raw)
	switch {
	case strings.HasPrefix(s, "+"):
	case strings.HasPrefix(s, "08"):
		s = "+62" + s[1:]
	case strings.HasPrefix(s, "628"):
		s = "+" + s
	default:
		return "", ErrInvalidPhone
	}
	if !e164Re.MatchString(s) {
		return "", ErrInvalidPhone
	}
	return s, nil
}
