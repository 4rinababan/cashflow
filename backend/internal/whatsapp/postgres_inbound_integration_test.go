package whatsapp

import (
	"context"
	"errors"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

// Runs only when WHATSAPP_PG_DSN points at a fully migrated SCRATCH database
// (never a shared or production one). Every row uses the wamid prefix
// "it-wa-" and phones 6281299900001/2; only those rows are read, changed or
// removed. ClaimNext is global, so the test drains rows it does not own by
// asserting on the claimed wamid prefix instead of assuming an empty queue.
func TestPostgresInboundStore_Integration(t *testing.T) {
	dsn := os.Getenv("WHATSAPP_PG_DSN")
	if dsn == "" {
		t.Skip("WHATSAPP_PG_DSN not set")
	}
	ctx := context.Background()
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	s := NewPostgresInboundStore(pool)
	cleanup := func() {
		pool.Exec(context.Background(), `DELETE FROM whatsapp_inbound WHERE wamid LIKE 'it-wa-%'`)
	}
	cleanup()
	t.Cleanup(cleanup)

	const phoneA, phoneB = "6281299900001", "6281299900002"
	base := time.Date(2001, 1, 1, 0, 0, 0, 0, time.UTC) // older than any real row
	mk := func(wamid, phone string, k Kind, off time.Duration) InboundMessage {
		return InboundMessage{WAMID: "it-wa-" + wamid, FromPhone: phone, Kind: k, Body: "isi " + wamid, MediaRef: "mr", MediaURL: "mu", Caption: "cp", ReceivedAt: base.Add(off)}
	}
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	status := func(wamid string) (st string, attempts int, body *string, mediaRef *string) {
		t.Helper()
		must(pool.QueryRow(ctx, `SELECT status, attempts, body, media_ref FROM whatsapp_inbound WHERE wamid=$1`, "it-wa-"+wamid).Scan(&st, &attempts, &body, &mediaRef))
		return
	}
	claim := func() (InboundMessage, bool) {
		t.Helper()
		m, ok, err := s.ClaimNext(ctx)
		must(err)
		if ok && !strings.HasPrefix(m.WAMID, "it-wa-") {
			t.Fatalf("claimed foreign row %s: scratch DB must hold no other pending rows", m.WAMID)
		}
		return m, ok
	}

	// Enqueue + dedupe
	a1, a2, b1 := mk("a1", phoneA, KindText, 0), mk("a2", phoneA, KindImage, time.Second), mk("b1", phoneB, KindText, 2*time.Second)
	for _, m := range []InboundMessage{a1, a2, b1} {
		ins, err := s.Enqueue(ctx, m)
		must(err)
		if !ins {
			t.Fatal("first enqueue not inserted")
		}
	}
	if ins, err := s.Enqueue(ctx, a1); err != nil || ins {
		t.Fatalf("dup enqueue: %v %v", ins, err)
	}

	// ClaimNext: oldest first; a2 blocked while a1 processing; b1 claimable.
	m1, ok := claim()
	if !ok || m1.WAMID != "it-wa-a1" || m1.Body != "isi a1" || m1.Kind != KindText || m1.ID == "" {
		t.Fatalf("claim1 %+v %v", m1, ok)
	}
	m2, ok := claim()
	if !ok || m2.WAMID != "it-wa-b1" {
		t.Fatalf("claim2 %+v %v (a2 must wait for a1)", m2, ok)
	}
	if m, ok := claim(); ok {
		t.Fatalf("claim3 unexpectedly got %s", m.WAMID)
	}
	if st, att, _, _ := status("a1"); st != "processing" || att != 1 {
		t.Fatalf("a1 %s %d", st, att)
	}

	// MarkDone clears content and unblocks a2.
	must(s.MarkDone(ctx, m1))
	if st, _, body, mr := status("a1"); st != "done" || body != nil || mr != nil {
		t.Fatalf("a1 after done: %s %v %v", st, body, mr)
	}
	m3, ok := claim()
	if !ok || m3.WAMID != "it-wa-a2" || m3.Kind != KindImage || m3.MediaRef != "mr" || m3.MediaURL != "mu" || m3.Caption != "cp" {
		t.Fatalf("claim a2 %+v %v", m3, ok)
	}

	// MarkFailed retry -> pending with content, then final after attempts exhausted.
	must(s.MarkFailed(ctx, m3, "boom", true))
	if st, att, body, _ := status("a2"); st != "pending" || att != 1 || body == nil {
		t.Fatalf("a2 retry: %s %d %v", st, att, body)
	}
	for i := 2; i <= 3; i++ {
		m, ok := claim()
		if !ok || m.WAMID != "it-wa-a2" {
			t.Fatalf("reclaim %d: %+v %v", i, m, ok)
		}
		must(s.MarkFailed(ctx, m, "boom", true))
	}
	if st, att, body, mr := status("a2"); st != "failed" || att != 3 || body != nil || mr != nil {
		t.Fatalf("a2 final: %s %d %v %v", st, att, body, mr)
	}
	// retry=false fails immediately
	must(s.MarkFailed(ctx, m2, "bad", false))
	if st, _, body, _ := status("b1"); st != "failed" || body != nil {
		t.Fatalf("b1: %s %v", st, body)
	}

	// RequeueStale: a processing row claimed long ago goes back to pending.
	c1, c2 := mk("c1", phoneA, KindText, 3*time.Second), mk("c2", phoneB, KindText, 4*time.Second)
	for _, m := range []InboundMessage{c1, c2} {
		_, err := s.Enqueue(ctx, m)
		must(err)
	}
	cm1, ok := claim()
	if !ok {
		t.Fatal("claim c1")
	}
	_, err = pool.Exec(ctx, `UPDATE whatsapp_inbound SET processed_at=$2 WHERE id=$1`, cm1.ID, base)
	must(err)
	n, err := s.RequeueStale(ctx, base.Add(time.Hour))
	must(err)
	if n != 1 {
		t.Fatalf("requeued %d", n)
	}
	if st, _, _, _ := status(strings.TrimPrefix(cm1.WAMID, "it-wa-")); st != "pending" {
		t.Fatalf("c1 after requeue: %s", st)
	}
	// exhausted stale row is failed, not requeued
	_, err = pool.Exec(ctx, `UPDATE whatsapp_inbound SET status='processing', attempts=3, processed_at=$2 WHERE id=$1`, cm1.ID, base)
	must(err)
	if n, err := s.RequeueStale(ctx, base.Add(time.Hour)); err != nil || n != 0 {
		t.Fatalf("exhausted requeue: %d %v", n, err)
	}
	if st, _, body, _ := status(strings.TrimPrefix(cm1.WAMID, "it-wa-")); st != "failed" || body != nil {
		t.Fatalf("c1 exhausted: %s %v", st, body)
	}

	// PurgeBefore removes only done/failed rows older than the cutoff.
	// Pin c2 (still pending) to confirm it survives.
	n, err = s.PurgeBefore(ctx, base.Add(time.Hour))
	must(err)
	if n < 4 { // a1 done, a2 failed, b1 failed, c1 failed
		t.Fatalf("purged %d", n)
	}
	var left int
	must(pool.QueryRow(ctx, `SELECT count(*) FROM whatsapp_inbound WHERE wamid LIKE 'it-wa-%'`).Scan(&left))
	if left != 1 {
		t.Fatalf("left %d, want only pending c2", left)
	}
}

// Two workers racing for two rows of one phone: the unique index on
// processing rows lets only one win. Then a stale-requeued row re-claimed by
// another worker makes the first worker's MarkDone fail with ErrClaimLost.
func TestPostgresInboundStore_ConcurrencyIntegration(t *testing.T) {
	dsn := os.Getenv("WHATSAPP_PG_DSN")
	if dsn == "" {
		t.Skip("WHATSAPP_PG_DSN not set")
	}
	ctx := context.Background()
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	s := NewPostgresInboundStore(pool)
	cleanup := func() {
		pool.Exec(context.Background(), `DELETE FROM whatsapp_inbound WHERE wamid LIKE 'it-wa-%'`)
	}
	cleanup()
	t.Cleanup(cleanup)
	base := time.Date(2001, 1, 1, 0, 0, 0, 0, time.UTC)

	for round := 0; round < 20; round++ {
		cleanup()
		for i, w := range []string{"d1", "d2"} {
			if _, err := s.Enqueue(ctx, InboundMessage{WAMID: "it-wa-" + w, FromPhone: "6281299900003", Kind: KindText, Body: "x", ReceivedAt: base.Add(time.Duration(i) * time.Second)}); err != nil {
				t.Fatal(err)
			}
		}
		var wg sync.WaitGroup
		var mu sync.Mutex
		claimed := 0
		start := make(chan struct{})
		for w := 0; w < 2; w++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				<-start
				_, ok, err := s.ClaimNext(ctx)
				if err != nil {
					t.Errorf("ClaimNext: %v", err)
					return
				}
				if ok {
					mu.Lock()
					claimed++
					mu.Unlock()
				}
			}()
		}
		close(start)
		wg.Wait()
		if claimed != 1 {
			t.Fatalf("round %d: %d claims for one phone, want 1", round, claimed)
		}
	}

	cleanup()
	if _, err := s.Enqueue(ctx, InboundMessage{WAMID: "it-wa-e1", FromPhone: "6281299900003", Kind: KindText, Body: "x", ReceivedAt: base}); err != nil {
		t.Fatal(err)
	}
	first, ok, err := s.ClaimNext(ctx)
	if err != nil || !ok || first.Attempts != 1 {
		t.Fatalf("first claim %+v %v %v", first, ok, err)
	}
	if _, err := pool.Exec(ctx, `UPDATE whatsapp_inbound SET processed_at=$2 WHERE id=$1`, first.ID, base); err != nil {
		t.Fatal(err)
	}
	if n, err := s.RequeueStale(ctx, base.Add(time.Hour)); err != nil || n != 1 {
		t.Fatalf("requeue %d %v", n, err)
	}
	second, ok, err := s.ClaimNext(ctx)
	if err != nil || !ok || second.Attempts != 2 || second.ID != first.ID {
		t.Fatalf("second claim %+v %v %v", second, ok, err)
	}
	if err := s.MarkDone(ctx, first); !errors.Is(err, ErrClaimLost) {
		t.Fatalf("MarkDone old claim: %v", err)
	}
	if err := s.MarkFailed(ctx, first, "x", true); !errors.Is(err, ErrClaimLost) {
		t.Fatalf("MarkFailed old claim: %v", err)
	}
	if err := s.MarkDone(ctx, second); err != nil {
		t.Fatalf("MarkDone current claim: %v", err)
	}
	if err := s.MarkDone(ctx, second); !errors.Is(err, ErrClaimLost) {
		t.Fatalf("MarkDone twice: %v", err)
	}
}
