package receiptstore

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"
)

var testJPEG = []byte{0xFF, 0xD8, 0xFF, 0xE0, 0, 0x10, 'J', 'F', 'I', 'F', 0}

type fakeObjects struct {
	mu       sync.Mutex
	puts     map[string]string // key -> content type
	deleted  []string
	failKeys map[string]bool
	ttl      time.Duration
}

func newFakeObjects() *fakeObjects {
	return &fakeObjects{puts: map[string]string{}, failKeys: map[string]bool{}}
}

func (f *fakeObjects) Put(_ context.Context, key string, _ []byte, ct string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.puts[key] = ct
	return nil
}

func (f *fakeObjects) Delete(_ context.Context, key string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.failKeys[key] {
		return errors.New("boom")
	}
	f.deleted = append(f.deleted, key)
	return nil
}

func (f *fakeObjects) PresignGet(_ context.Context, key string, ttl time.Duration) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.ttl = ttl
	return "https://r2.example/" + key + "?sig=x", nil
}

type fixture struct {
	svc   *Service
	obj   *fakeObjects
	store *memStore
	now   time.Time
}

func newFixture() *fixture {
	f := &fixture{obj: newFakeObjects(), now: time.Date(2026, 12, 4, 12, 0, 0, 0, time.UTC)}
	clock := func() time.Time { return f.now }
	f.store = newMemStore(clock)
	f.svc = NewService(f.obj, f.store, clock)
	return f
}

func TestSave_PutsObjectUnderWorkspacePrefix(t *testing.T) {
	f := newFixture()
	p, err := f.svc.Save(context.Background(), "ws1", "u1", "app", testJPEG)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(p.ObjectKey, "receipts/ws1/") || len(p.ObjectKey) <= len("receipts/ws1/") {
		t.Fatalf("bad key %q", p.ObjectKey)
	}
	if f.obj.puts[p.ObjectKey] != "image/jpeg" {
		t.Fatalf("object not put with sniffed type: %v", f.obj.puts)
	}
	if p.ContentType != "image/jpeg" || p.SizeBytes != len(testJPEG) || p.TransactionID != nil {
		t.Fatalf("bad photo %+v", p)
	}
}

func TestSave_RejectsInvalidImageBeforeUpload(t *testing.T) {
	f := newFixture()
	_, err := f.svc.Save(context.Background(), "ws1", "u1", "app", []byte("not an image"))
	if !errors.Is(err, ErrInvalidImage) || len(f.obj.puts) != 0 {
		t.Fatalf("err=%v puts=%v", err, f.obj.puts)
	}
}

// cancelOnCreate fails Create after cancelling the request context, as when
// the client goes away while the row is being written.
type cancelOnCreate struct {
	*memStore
	cancel context.CancelFunc
}

func (c cancelOnCreate) Create(context.Context, Photo) (Photo, error) {
	c.cancel()
	return Photo{}, errors.New("db down")
}

// ctxObjects records the context state seen by Delete.
type ctxObjects struct {
	*fakeObjects
	deleteCtxErr      error
	deleteHasDeadline bool
}

func (o *ctxObjects) Delete(ctx context.Context, key string) error {
	o.deleteCtxErr = ctx.Err()
	_, o.deleteHasDeadline = ctx.Deadline()
	return o.fakeObjects.Delete(ctx, key)
}

func TestSave_CleanupDeleteSurvivesCancelledRequest(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	obj := &ctxObjects{fakeObjects: newFakeObjects()}
	clock := func() time.Time { return time.Date(2026, 12, 4, 12, 0, 0, 0, time.UTC) }
	svc := NewService(obj, cancelOnCreate{memStore: newMemStore(clock), cancel: cancel}, clock)

	if _, err := svc.Save(ctx, "ws1", "u1", "app", testJPEG); err == nil {
		t.Fatal("Save succeeded, want record error")
	}
	if len(obj.deleted) != 1 {
		t.Fatalf("cleanup deleted %v, want the uploaded object", obj.deleted)
	}
	if obj.deleteCtxErr != nil || !obj.deleteHasDeadline {
		t.Fatalf("cleanup ctx err = %v, deadline = %v; want live ctx with its own timeout", obj.deleteCtxErr, obj.deleteHasDeadline)
	}
}

func TestAttach_OtherWorkspaceIsNotFound(t *testing.T) {
	f := newFixture()
	p, _ := f.svc.Save(context.Background(), "ws1", "u1", "app", testJPEG)
	if err := f.svc.Attach(context.Background(), "ws2", p.ID, "tx1"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("got %v", err)
	}
	if err := f.svc.CheckAttachable(context.Background(), "ws2", p.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("check got %v", err)
	}
}

func TestAttach_TwiceIsAlreadyAttached(t *testing.T) {
	f := newFixture()
	p, _ := f.svc.Save(context.Background(), "ws1", "u1", "app", testJPEG)
	if err := f.svc.CheckAttachable(context.Background(), "ws1", p.ID); err != nil {
		t.Fatal(err)
	}
	if err := f.svc.Attach(context.Background(), "ws1", p.ID, "tx1"); err != nil {
		t.Fatal(err)
	}
	if err := f.svc.Attach(context.Background(), "ws1", p.ID, "tx2"); !errors.Is(err, ErrAlreadyAttached) {
		t.Fatalf("got %v", err)
	}
	if err := f.svc.CheckAttachable(context.Background(), "ws1", p.ID); !errors.Is(err, ErrAlreadyAttached) {
		t.Fatalf("check got %v", err)
	}
}

func TestURLForTransaction_FiveMinuteTTL(t *testing.T) {
	f := newFixture()
	ctx := context.Background()
	if _, _, err := f.svc.URLForTransaction(ctx, "ws1", "tx1"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("want ErrNotFound, got %v", err)
	}
	p, _ := f.svc.Save(ctx, "ws1", "u1", "app", testJPEG)
	_ = f.svc.Attach(ctx, "ws1", p.ID, "tx1")
	url, exp, err := f.svc.URLForTransaction(ctx, "ws1", "tx1")
	if err != nil {
		t.Fatal(err)
	}
	if f.obj.ttl != 5*time.Minute || !exp.Equal(f.now.Add(5*time.Minute)) || !strings.Contains(url, p.ObjectKey) {
		t.Fatalf("ttl=%v exp=%v url=%s", f.obj.ttl, exp, url)
	}
	if _, _, err := f.svc.URLForTransaction(ctx, "ws2", "tx1"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("other workspace got %v", err)
	}
}

func TestSweep_DeletesOldUnattachedAndTombstonedObjects(t *testing.T) {
	f := newFixture()
	ctx := context.Background()
	old, _ := f.store.Create(ctx, Photo{WorkspaceID: "ws1", ObjectKey: "receipts/ws1/old", CreatedAt: f.now.Add(-25 * time.Hour)})
	f.store.Create(ctx, Photo{WorkspaceID: "ws1", ObjectKey: "receipts/ws1/fresh", CreatedAt: f.now.Add(-23 * time.Hour)})
	att, _ := f.store.Create(ctx, Photo{WorkspaceID: "ws1", ObjectKey: "receipts/ws1/attached", CreatedAt: f.now.Add(-48 * time.Hour)})
	_ = f.store.Attach(ctx, "ws1", att.ID, "tx1")
	_ = old
	// a tombstone left by a transaction delete
	f.store.tombstones = append(f.store.tombstones, "receipts/ws1/txdeleted")

	n, err := f.svc.Sweep(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if n != 2 || len(f.obj.deleted) != 2 {
		t.Fatalf("n=%d deleted=%v", n, f.obj.deleted)
	}
	got := strings.Join(f.obj.deleted, ",")
	if !strings.Contains(got, "receipts/ws1/old") || !strings.Contains(got, "receipts/ws1/txdeleted") {
		t.Fatalf("deleted=%v", f.obj.deleted)
	}
	if len(f.store.tombstones) != 0 || len(f.store.photos) != 2 {
		t.Fatalf("tombstones=%v photos=%d", f.store.tombstones, len(f.store.photos))
	}
}

func TestSweep_ObjectDeleteFailureKeepsTombstone(t *testing.T) {
	f := newFixture()
	ctx := context.Background()
	f.store.Create(ctx, Photo{WorkspaceID: "ws1", ObjectKey: "receipts/ws1/bad", CreatedAt: f.now.Add(-25 * time.Hour)})
	f.store.Create(ctx, Photo{WorkspaceID: "ws1", ObjectKey: "receipts/ws1/good", CreatedAt: f.now.Add(-25 * time.Hour)})
	f.obj.failKeys["receipts/ws1/bad"] = true

	n, err := f.svc.Sweep(ctx)
	if err == nil {
		t.Fatal("want error from failed delete")
	}
	if n != 1 {
		t.Fatalf("n=%d", n)
	}
	if len(f.store.tombstones) != 1 || f.store.tombstones[0] != "receipts/ws1/bad" {
		t.Fatalf("tombstones=%v", f.store.tombstones)
	}
}
