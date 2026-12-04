package receiptstore

import (
	"context"
	"fmt"
	"sync"
	"time"
)

type memStore struct {
	mu         sync.Mutex
	photos     []Photo
	tombstones []string
	seq        int
	now        func() time.Time
}

func newMemStore(now func() time.Time) *memStore { return &memStore{now: now} }

func (m *memStore) Create(_ context.Context, p Photo) (Photo, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.seq++
	p.ID = fmt.Sprintf("photo-%d", m.seq)
	if p.CreatedAt.IsZero() {
		p.CreatedAt = m.now()
	}
	m.photos = append(m.photos, p)
	return p, nil
}

func (m *memStore) Get(_ context.Context, ws, id string) (Photo, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, p := range m.photos {
		if p.ID == id && p.WorkspaceID == ws {
			return p, nil
		}
	}
	return Photo{}, ErrNotFound
}

func (m *memStore) GetByTransaction(_ context.Context, ws, txID string) (Photo, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, p := range m.photos {
		if p.WorkspaceID == ws && p.TransactionID != nil && *p.TransactionID == txID {
			return p, nil
		}
	}
	return Photo{}, ErrNotFound
}

func (m *memStore) Attach(_ context.Context, ws, photoID, txID string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	for i, p := range m.photos {
		if p.ID == photoID && p.WorkspaceID == ws {
			if p.TransactionID != nil {
				return ErrAlreadyAttached
			}
			m.photos[i].TransactionID = &txID
			return nil
		}
	}
	return ErrNotFound
}

// DeleteUnattachedBefore mimics the AFTER DELETE tombstone trigger.
func (m *memStore) DeleteUnattachedBefore(_ context.Context, before time.Time) (int, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	kept := m.photos[:0]
	n := 0
	for _, p := range m.photos {
		if p.TransactionID == nil && p.CreatedAt.Before(before) {
			m.tombstones = append(m.tombstones, p.ObjectKey)
			n++
			continue
		}
		kept = append(kept, p)
	}
	m.photos = kept
	return n, nil
}

func (m *memStore) TakeTombstones(_ context.Context, limit int) ([]string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if limit > len(m.tombstones) {
		limit = len(m.tombstones)
	}
	return append([]string(nil), m.tombstones[:limit]...), nil
}

func (m *memStore) DeleteTombstone(_ context.Context, key string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	for i, k := range m.tombstones {
		if k == key {
			m.tombstones = append(m.tombstones[:i], m.tombstones[i+1:]...)
			return nil
		}
	}
	return nil
}
