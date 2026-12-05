package receiptstore

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"time"
)

const (
	presignTTL        = 5 * time.Minute
	unattachedMaxAge  = 24 * time.Hour
	tombstoneBatchMax = 200
	// cleanupTimeout bounds the object delete after a failed row insert.
	cleanupTimeout = 10 * time.Second
)

// ObjectStore is the blob backend (R2).
type ObjectStore interface {
	Put(ctx context.Context, key string, body []byte, contentType string) error
	Delete(ctx context.Context, key string) error
	PresignGet(ctx context.Context, key string, ttl time.Duration) (string, error)
}

// Store is the photo bookkeeping persistence. Every method taking a
// workspaceID filters by it: workspace isolation is the authorization boundary.
type Store interface {
	Create(ctx context.Context, p Photo) (Photo, error)
	Get(ctx context.Context, workspaceID, id string) (Photo, error)
	GetByTransaction(ctx context.Context, workspaceID, txID string) (Photo, error)
	Attach(ctx context.Context, workspaceID, photoID, txID string) error
	DeleteUnattachedBefore(ctx context.Context, before time.Time) (int, error)
	TakeTombstones(ctx context.Context, limit int) ([]string, error)
	DeleteTombstone(ctx context.Context, key string) error
}

type Service struct {
	objects ObjectStore
	store   Store
	now     func() time.Time
}

func NewService(objects ObjectStore, store Store, now func() time.Time) *Service {
	return &Service{objects: objects, store: store, now: now}
}

// Save validates the image, uploads it and records an unattached photo row.
func (s *Service) Save(ctx context.Context, workspaceID, userID, source string, image []byte) (Photo, error) {
	ct, err := DetectImageType(image)
	if err != nil {
		return Photo{}, err
	}
	id, err := newUUID()
	if err != nil {
		return Photo{}, fmt.Errorf("receiptstore: generate key: %w", err)
	}
	key := "receipts/" + workspaceID + "/" + id
	if err := s.objects.Put(ctx, key, image, ct); err != nil {
		return Photo{}, fmt.Errorf("receiptstore: upload: %w", err)
	}
	p, err := s.store.Create(ctx, Photo{
		WorkspaceID:     workspaceID,
		ObjectKey:       key,
		ContentType:     ct,
		SizeBytes:       len(image),
		Source:          source,
		CreatedByUserID: userID,
	})
	if err != nil {
		// Row failed: remove the object so it is not orphaned (best effort).
		// Detached from the request so a cancelled request still cleans up.
		delCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), cleanupTimeout)
		defer cancel()
		_ = s.objects.Delete(delCtx, key)
		return Photo{}, fmt.Errorf("receiptstore: record photo: %w", err)
	}
	return p, nil
}

// CheckAttachable reports whether the photo exists in the workspace and is
// still unattached (ErrNotFound / ErrAlreadyAttached otherwise).
func (s *Service) CheckAttachable(ctx context.Context, workspaceID, photoID string) error {
	p, err := s.store.Get(ctx, workspaceID, photoID)
	if err != nil {
		return err
	}
	if p.TransactionID != nil {
		return ErrAlreadyAttached
	}
	return nil
}

func (s *Service) Attach(ctx context.Context, workspaceID, photoID, txID string) error {
	return s.store.Attach(ctx, workspaceID, photoID, txID)
}

// URLForTransaction returns a short-lived presigned GET URL for the photo
// attached to the transaction.
func (s *Service) URLForTransaction(ctx context.Context, workspaceID, txID string) (string, time.Time, error) {
	p, err := s.store.GetByTransaction(ctx, workspaceID, txID)
	if err != nil {
		return "", time.Time{}, err
	}
	expires := s.now().Add(presignTTL)
	url, err := s.objects.PresignGet(ctx, p.ObjectKey, presignTTL)
	if err != nil {
		return "", time.Time{}, fmt.Errorf("receiptstore: presign: %w", err)
	}
	return url, expires, nil
}

// Sweep deletes unattached photo rows older than 24h (the DB trigger leaves
// tombstones), then deletes the objects of one batch of tombstones. A tombstone
// is removed only after its object delete succeeded, so failures retry on the
// next sweep; all failures are joined into the returned error.
func (s *Service) Sweep(ctx context.Context) (int, error) {
	var errs []error
	if _, err := s.store.DeleteUnattachedBefore(ctx, s.now().Add(-unattachedMaxAge)); err != nil {
		errs = append(errs, fmt.Errorf("receiptstore: delete unattached: %w", err))
	}
	keys, err := s.store.TakeTombstones(ctx, tombstoneBatchMax)
	if err != nil {
		errs = append(errs, fmt.Errorf("receiptstore: take tombstones: %w", err))
		return 0, errors.Join(errs...)
	}
	deleted := 0
	for _, key := range keys {
		if err := s.objects.Delete(ctx, key); err != nil {
			errs = append(errs, fmt.Errorf("receiptstore: delete object %q: %w", key, err))
			continue
		}
		if err := s.store.DeleteTombstone(ctx, key); err != nil {
			errs = append(errs, fmt.Errorf("receiptstore: delete tombstone %q: %w", key, err))
			continue
		}
		deleted++
	}
	return deleted, errors.Join(errs...)
}

func newUUID() (string, error) {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	b[6] = (b[6] & 0x0f) | 0x40
	b[8] = (b[8] & 0x3f) | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:]), nil
}
