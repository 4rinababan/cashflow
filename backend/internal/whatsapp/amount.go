// Package whatsapp holds the pure helpers that guard AI output before the
// conversation engine posts ledger transactions: amount extraction, date
// validation and category/account matching.
package whatsapp

import (
	"regexp"
	"strings"
)

// MaxAmountMinor is the largest amount (in minor units) accepted anywhere.
const MaxAmountMinor int64 = 100_000_000_000

// amountRe matches an optional rp/idr prefix, a grouped/decimal number and an
// optional magnitude suffix. Neighbour checks that RE2 cannot express
// (lookaround) are done in AmountsInText.
var amountRe = regexp.MustCompile(`(?i)(?:\b(?:rp|idr)\.?\s*)?(\d+(?:[.,]\d+)*)(?:\s*(rb|ribu|jt|juta|k)\b)?`)

// AmountsInText returns every IDR amount written in text, in minor units
// (rupiah x 100), in order of appearance. Words are not parsed.
func AmountsInText(text string) []int64 {
	out := []int64{}
	for _, m := range amountRe.FindAllStringSubmatchIndex(text, -1) {
		numStart, numEnd := m[2], m[3]
		if !isAmountBoundary(text, numStart, numEnd, m[4] >= 0, m[0] != numStart) {
			continue
		}
		suffix := ""
		if m[4] >= 0 {
			suffix = strings.ToLower(text[m[4]:m[5]])
		}
		minor, ok := toMinor(text[numStart:numEnd], suffix)
		if ok && minor > 0 && minor <= MaxAmountMinor {
			out = append(out, minor)
		}
	}
	return out
}

// AmountStated reports whether amountMinor is one of the amounts in text.
func AmountStated(text string, amountMinor int64) bool {
	for _, a := range AmountsInText(text) {
		if a == amountMinor {
			return true
		}
	}
	return false
}

func isDigit(b byte) bool  { return b >= '0' && b <= '9' }
func isLetter(b byte) bool { return (b|0x20) >= 'a' && (b|0x20) <= 'z' }

// isAmountBoundary rejects numbers glued to a word or part of a date/time
// style token (2026-12-03, 08:30, 3/12).
func isAmountBoundary(text string, start, end int, hasSuffix, hasPrefix bool) bool {
	if start > 0 && !hasPrefix {
		p := text[start-1]
		if isLetter(p) || isDigit(p) {
			return false
		}
		if (p == '-' || p == ':' || p == '/') && start > 1 && isDigit(text[start-2]) {
			return false
		}
	}
	if !hasSuffix && end < len(text) {
		n := text[end]
		if isLetter(n) {
			return false
		}
		if (n == '-' || n == ':' || n == '/') && end+1 < len(text) && isDigit(text[end+1]) {
			return false
		}
	}
	return true
}

// toMinor converts a numeric token plus suffix to minor units.
func toMinor(token, suffix string) (int64, bool) {
	intPart, frac, ok := splitNumber(token)
	if !ok || len(intPart) > 13 {
		return 0, false
	}
	var mult int64 = 1
	switch suffix {
	case "rb", "ribu", "k":
		mult = 1_000
	case "jt", "juta":
		mult = 1_000_000
	}
	var iv int64
	for _, c := range []byte(intPart) {
		iv = iv*10 + int64(c-'0')
	}
	if iv > MaxAmountMinor/(mult*100) {
		return 0, false
	}
	rupiah := iv * mult
	if mult > 1 && frac != "" {
		var fv, scale int64 = 0, 1
		for _, c := range []byte(frac) {
			fv = fv*10 + int64(c-'0')
			scale *= 10
		}
		rupiah += fv * mult / scale
	}
	if suffix == "" && rupiah < 100 {
		return 0, false
	}
	return rupiah * 100, true
}

// splitNumber returns the integer digits and fractional digits of token,
// applying the separator rules: a separator followed by exactly 3 digits is
// a thousands separator; with both kinds present the last one is decimal; a
// single separator followed by 1-2 digits is decimal.
func splitNumber(token string) (intPart, frac string, ok bool) {
	last := strings.LastIndexAny(token, ".,")
	if last < 0 {
		return token, "", true
	}
	hasDot, hasComma := strings.Contains(token, "."), strings.Contains(token, ",")
	sepCount := strings.Count(token, ".") + strings.Count(token, ",")
	tail := token[last+1:]

	if hasDot && hasComma {
		head := token[:last]
		if !groupsValid(head) {
			return "", "", false
		}
		if len(tail) > 2 {
			return "", "", false
		}
		return stripSeparators(head), tail, true
	}
	if len(tail) == 3 {
		if !groupsValid(token) {
			return "", "", false
		}
		return stripSeparators(token), "", true
	}
	if sepCount == 1 && (len(tail) == 1 || len(tail) == 2) {
		return token[:last], tail, true
	}
	return "", "", false
}

// groupsValid checks that s is digits grouped by single separators with every
// group after the first exactly 3 digits wide.
func groupsValid(s string) bool {
	parts := strings.FieldsFunc(s, func(r rune) bool { return r == '.' || r == ',' })
	if len(parts) == 0 || strings.HasSuffix(s, ".") || strings.HasSuffix(s, ",") {
		return false
	}
	for _, p := range parts[1:] {
		if len(p) != 3 {
			return false
		}
	}
	return true
}

func stripSeparators(s string) string {
	return strings.NewReplacer(".", "", ",", "").Replace(s)
}
