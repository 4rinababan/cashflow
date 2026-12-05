package whatsapp

import (
	"context"
	"errors"
	"fmt"
	"time"

	"cashflow-backend/internal/ai"
	"cashflow-backend/internal/ledger"
)

// memorySessionStore is the in-memory SessionStore used by the engine tests.
// It stores copies so a test cannot observe the engine mutating saved state.
type memorySessionStore struct{ rows map[string]Session }

func newMemorySessionStore() *memorySessionStore {
	return &memorySessionStore{rows: map[string]Session{}}
}

func (m *memorySessionStore) Load(_ context.Context, linkID string) (Session, error) {
	s, ok := m.rows[linkID]
	if !ok {
		return Session{LinkID: linkID}, nil
	}
	return cloneSession(s), nil
}

func (m *memorySessionStore) Save(_ context.Context, s Session) error {
	m.rows[s.LinkID] = cloneSession(s)
	return nil
}

func cloneSession(s Session) Session {
	c := s
	c.History = append([]Turn(nil), s.History...)
	c.LastTxIDs = append([]string(nil), s.LastTxIDs...)
	if s.Pending != nil {
		p := *s.Pending
		p.Items = append([]DraftItem(nil), s.Pending.Items...)
		p.Missing = append([]string(nil), s.Pending.Missing...)
		c.Pending = &p
	}
	if s.LastTxAt != nil {
		t := *s.LastTxAt
		c.LastTxAt = &t
	}
	return c
}

// fakeChat returns scripted replies in order and records every request.
type fakeChat struct {
	replies []string
	err     error
	reqs    []ai.Request
}

func (f *fakeChat) Complete(_ context.Context, r ai.Request) (ai.Response, error) {
	f.reqs = append(f.reqs, r)
	if f.err != nil {
		return ai.Response{}, f.err
	}
	if len(f.replies) == 0 {
		return ai.Response{}, errors.New("fakeChat: no scripted reply left")
	}
	c := f.replies[0]
	f.replies = f.replies[1:]
	return ai.Response{Content: c, Provider: "fake"}, nil
}

// fakeLedger enforces idempotency keys the way ledger.Service does: a create
// with an existing key returns the original transaction.
type fakeLedger struct {
	cats     []ledger.Category
	accounts []ledger.AccountBalance
	txs      map[string]ledger.Transaction
	byKey    map[string]string
	inserted []ledger.CreateTransactionInput
	nextID   int
	// failNote makes creates whose Note matches fail failCount more times.
	failNote  string
	failCount int
}

func newFakeLedger() *fakeLedger {
	cat := func(id, name string, kind ledger.Direction) ledger.Category {
		return ledger.Category{ID: id, WorkspaceID: "ws-1", Name: name, Kind: kind}
	}
	archived := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	acc := func(id, name string) ledger.AccountBalance {
		return ledger.AccountBalance{Account: ledger.Account{ID: id, WorkspaceID: "ws-1", Name: name, Currency: "IDR"}}
	}
	old := acc("acc-old", "Dompet Lama")
	old.ArchivedAt = &archived
	oldCat := cat("cat-old", "Hobi", ledger.DirectionExpense)
	oldCat.ArchivedAt = &archived
	return &fakeLedger{
		cats: []ledger.Category{
			cat("cat-food", "Food", ledger.DirectionExpense),
			cat("cat-transport", "Transport", ledger.DirectionExpense),
			cat("cat-other-exp", "Other Expense", ledger.DirectionExpense),
			cat("cat-salary", "Salary", ledger.DirectionIncome),
			cat("cat-other-inc", "Other Income", ledger.DirectionIncome),
			oldCat,
		},
		accounts: []ledger.AccountBalance{acc("acc-kas", "Kas"), acc("acc-bca", "BCA"), old},
		txs:      map[string]ledger.Transaction{},
		byKey:    map[string]string{},
	}
}

func (f *fakeLedger) ListCategories(_ context.Context, ws string) ([]ledger.Category, error) {
	if ws != "ws-1" {
		return nil, nil
	}
	return f.cats, nil
}

func (f *fakeLedger) ListAccounts(_ context.Context, ws string) ([]ledger.AccountBalance, error) {
	if ws != "ws-1" {
		return nil, nil
	}
	return f.accounts, nil
}

func (f *fakeLedger) CreateTransaction(_ context.Context, ws, userID string, in ledger.CreateTransactionInput) (ledger.Transaction, error) {
	if f.failCount > 0 && in.Note == f.failNote {
		f.failCount--
		return ledger.Transaction{}, errors.New("fakeLedger: injected failure")
	}
	if in.IdempotencyKey != "" {
		if id, ok := f.byKey[ws+"/"+in.IdempotencyKey]; ok {
			return f.txs[id], nil
		}
	}
	f.nextID++
	t := ledger.Transaction{
		ID: fmt.Sprintf("tx-%d", f.nextID), WorkspaceID: ws, CreatedByUserID: userID,
		AccountID: in.AccountID, CategoryID: in.CategoryID, Direction: in.Direction,
		AmountMinor: in.AmountMinor, Currency: in.Currency, OccurredAt: in.OccurredAt,
		Note: in.Note, IdempotencyKey: in.IdempotencyKey, Source: in.Source,
	}
	f.txs[t.ID] = t
	if in.IdempotencyKey != "" {
		f.byKey[ws+"/"+in.IdempotencyKey] = t.ID
	}
	f.inserted = append(f.inserted, in)
	return t, nil
}

func (f *fakeLedger) GetTransaction(_ context.Context, ws, id string) (ledger.Transaction, error) {
	t, ok := f.txs[id]
	if !ok || t.WorkspaceID != ws {
		return ledger.Transaction{}, ledger.ErrNotFound
	}
	return t, nil
}

func (f *fakeLedger) DeleteTransaction(_ context.Context, ws, id string) error {
	t, ok := f.txs[id]
	if !ok || t.WorkspaceID != ws || t.DeletedAt != nil {
		return ledger.ErrNotFound
	}
	now := time.Now()
	t.DeletedAt = &now
	f.txs[id] = t
	return nil
}

// put stores a transaction directly (as if created through the app).
func (f *fakeLedger) put(t ledger.Transaction) { f.txs[t.ID] = t }

// live counts transactions that are not soft-deleted.
func (f *fakeLedger) live() int {
	n := 0
	for _, t := range f.txs {
		if t.DeletedAt == nil {
			n++
		}
	}
	return n
}
