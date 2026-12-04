package whatsapp

import (
	"strings"

	"cashflow-backend/internal/ledger"
)

// MatchCategory finds the active category of the given kind whose name equals
// name (case-insensitive, trimmed). Unknown names fall back to the seeded
// "Other Expense"/"Other Income" category; false when that is missing or
// archived.
func MatchCategory(name string, kind ledger.Direction, cats []ledger.Category) (ledger.Category, bool) {
	want := norm(name)
	fallbackName := "other expense"
	if kind == ledger.DirectionIncome {
		fallbackName = "other income"
	}
	var fallback ledger.Category
	haveFallback := false
	for _, c := range cats {
		if c.ArchivedAt != nil || c.Kind != kind {
			continue
		}
		n := norm(c.Name)
		if want != "" && n == want {
			return c, true
		}
		if n == fallbackName {
			fallback, haveFallback = c, true
		}
	}
	return fallback, haveFallback
}

// MatchAccount resolves name to a non-archived account by case-insensitive
// exact match, else unique prefix. Empty, unknown or ambiguous names resolve
// to the account with defaultID; false when that default is absent or
// archived.
func MatchAccount(name string, accounts []ledger.AccountBalance, defaultID string) (ledger.AccountBalance, bool) {
	want := norm(name)
	var def ledger.AccountBalance
	haveDef := false
	var prefixHit ledger.AccountBalance
	prefixCount := 0
	for _, a := range accounts {
		if a.ArchivedAt != nil {
			continue
		}
		if a.ID == defaultID {
			def, haveDef = a, true
		}
		if want == "" {
			continue
		}
		n := norm(a.Name)
		if n == want {
			return a, true
		}
		if strings.HasPrefix(n, want) {
			prefixHit = a
			prefixCount++
		}
	}
	if prefixCount == 1 {
		return prefixHit, true
	}
	return def, haveDef
}

func norm(s string) string { return strings.ToLower(strings.TrimSpace(s)) }
