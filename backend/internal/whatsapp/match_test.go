package whatsapp

import (
	"testing"
	"time"

	"cashflow-backend/internal/ledger"
)

func cat(name string, kind ledger.Direction, archived bool) ledger.Category {
	c := ledger.Category{ID: name, Name: name, Kind: kind}
	if archived {
		now := time.Now()
		c.ArchivedAt = &now
	}
	return c
}

func TestMatchCategory(t *testing.T) {
	cats := []ledger.Category{
		cat("Food & Drinks", ledger.DirectionExpense, false),
		cat("Other Expense", ledger.DirectionExpense, false),
		cat("Salary", ledger.DirectionIncome, false),
		cat("Other Income", ledger.DirectionIncome, false),
		cat("Old", ledger.DirectionExpense, true),
	}
	tests := []struct {
		name string
		kind ledger.Direction
		want string
		ok   bool
	}{
		{"makanan", ledger.DirectionExpense, "Other Expense", true},
		{"  FOOD & drinks ", ledger.DirectionExpense, "Food & Drinks", true},
		{"Salary", ledger.DirectionExpense, "Other Expense", true},
		{"Salary", ledger.DirectionIncome, "Salary", true},
		{"Old", ledger.DirectionExpense, "Other Expense", true},
		{"", ledger.DirectionIncome, "Other Income", true},
	}
	for _, tt := range tests {
		got, ok := MatchCategory(tt.name, tt.kind, cats)
		if ok != tt.ok || got.Name != tt.want {
			t.Errorf("%q/%s = %q,%v want %q,%v", tt.name, tt.kind, got.Name, ok, tt.want, tt.ok)
		}
	}

	archivedFallback := []ledger.Category{cat("Other Expense", ledger.DirectionExpense, true)}
	if _, ok := MatchCategory("x", ledger.DirectionExpense, archivedFallback); ok {
		t.Error("archived fallback must not match")
	}
}

func acct(id, name string, archived bool) ledger.AccountBalance {
	a := ledger.AccountBalance{Account: ledger.Account{ID: id, Name: name}}
	if archived {
		now := time.Now()
		a.ArchivedAt = &now
	}
	return a
}

func TestMatchAccount(t *testing.T) {
	accts := []ledger.AccountBalance{
		acct("cash", "Cash", false),
		acct("bca", "BCA", false),
		acct("bri", "BRI", false),
		acct("old", "Dana", true),
	}
	tests := []struct {
		name, def, want string
		ok              bool
	}{
		{"bca", "cash", "bca", true},
		{" BCA ", "cash", "bca", true},
		{"", "cash", "cash", true},
		{"b", "cash", "cash", true},
		{"ca", "bca", "cash", true},
		{"dana", "cash", "cash", true},
		{"", "old", "", false},
		{"", "missing", "", false},
	}
	for _, tt := range tests {
		got, ok := MatchAccount(tt.name, accts, tt.def)
		if ok != tt.ok || got.ID != tt.want {
			t.Errorf("%q def=%s = %q,%v want %q,%v", tt.name, tt.def, got.ID, ok, tt.want, tt.ok)
		}
	}
}
