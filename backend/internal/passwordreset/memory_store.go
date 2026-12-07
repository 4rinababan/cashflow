package passwordreset

import (
	"context"
	"fmt"
	"sync"
	"time"
)

// MemoryStore is an in-process Store for tests: no persistence, one process
// only. CreatedAt is derived from ExpiresAt so it follows the service's own
// clock (tests fix it) rather than the wall clock.
type MemoryStore struct {
	mu     sync.Mutex
	rows   map[string]Request
	nextID int
}

func NewMemoryStore() *MemoryStore { return &MemoryStore{rows: map[string]Request{}} }

func (m *MemoryStore) Create(_ context.Context, r Request) (Request, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.nextID++
	r.ID = fmt.Sprintf("reset-%d", m.nextID)
	r.CreatedAt = r.ExpiresAt.Add(-codeTTL).Add(time.Duration(m.nextID) * time.Millisecond) // the service clock
	m.rows[r.ID] = r
	return r, nil
}

func (m *MemoryStore) CountSince(_ context.Context, phone string, since time.Time) (int, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	n := 0
	for _, r := range m.rows {
		if r.Phone == phone && !r.CreatedAt.Before(since) {
			n++
		}
	}
	return n, nil
}

func (m *MemoryStore) LatestPending(_ context.Context, phone string, now time.Time) (Request, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var best *Request
	for _, r := range m.rows {
		if r.Phone == phone && r.Status == StatusPending && now.Before(r.ExpiresAt) {
			if best == nil || r.CreatedAt.After(best.CreatedAt) {
				rr := r
				best = &rr
			}
		}
	}
	if best == nil {
		return Request{}, ErrNotFound
	}
	return *best, nil
}

func (m *MemoryStore) MarkVerified(_ context.Context, id string, now, expires time.Time) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	r, ok := m.rows[id]
	if !ok || r.Status != StatusPending || !now.Before(r.ExpiresAt) {
		return false, nil
	}
	r.Status, r.VerifiedAt, r.ExpiresAt = StatusVerified, &now, expires
	m.rows[id] = r
	return true, nil
}

func (m *MemoryStore) AddAttempt(_ context.Context, id string, max int) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	r := m.rows[id]
	if r.Status != StatusPending {
		return nil
	}
	r.Attempts++
	if r.Attempts >= max {
		r.Status = StatusExpired
	}
	m.rows[id] = r
	return nil
}

func (m *MemoryStore) Get(_ context.Context, id string) (Request, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	r, ok := m.rows[id]
	if !ok {
		return Request{}, ErrNotFound
	}
	return r, nil
}

func (m *MemoryStore) Claim(_ context.Context, id string, now time.Time) (Request, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	r, ok := m.rows[id]
	if !ok || r.Status != StatusVerified || !now.Before(r.ExpiresAt) {
		return Request{}, ErrNotFound
	}
	r.Status = StatusCompleted
	m.rows[id] = r
	return r, nil
}
