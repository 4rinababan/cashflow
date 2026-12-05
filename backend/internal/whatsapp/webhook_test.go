package whatsapp

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
	"time"
)

type memInbound struct {
	mu   sync.Mutex
	rows []InboundMessage
	seen map[string]bool
	err  error
}

func (m *memInbound) Enqueue(_ context.Context, msg InboundMessage) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.err != nil {
		return false, m.err
	}
	if m.seen == nil {
		m.seen = map[string]bool{}
	}
	if m.seen[msg.WAMID] {
		return false, nil
	}
	m.seen[msg.WAMID] = true
	m.rows = append(m.rows, msg)
	return true, nil
}
func (m *memInbound) ClaimNext(context.Context) (InboundMessage, bool, error) {
	return InboundMessage{}, false, nil
}
func (m *memInbound) MarkDone(context.Context, InboundMessage) error                 { return nil }
func (m *memInbound) MarkFailed(context.Context, InboundMessage, string, bool) error { return nil }
func (m *memInbound) RequeueStale(context.Context, time.Time) (int, error)           { return 0, nil }
func (m *memInbound) PurgeBefore(context.Context, time.Time) (int, error)            { return 0, nil }

var hookNow = time.Unix(1733300100, 0)

func fixture(t *testing.T, name string) []byte {
	t.Helper()
	b, err := os.ReadFile("testdata/" + name)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func post(h http.Handler, body []byte, event, sigHeader string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(http.MethodPost, "/webhooks/kirimdev", bytes.NewReader(body))
	if event != "" {
		r.Header.Set("X-Kirim-Event", event)
	}
	if sigHeader != "" {
		r.Header.Set("X-Kirim-Signature", sigHeader)
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}

func signed(body []byte) string {
	return fmt.Sprintf("t=%d,v1=%s", hookNow.Unix(), sign("sec", hookNow.Unix(), body))
}

func newHandler(s InboundStore) http.Handler {
	return WebhookHandler(s, []string{"sec"}, func() time.Time { return hookNow })
}

func TestWebhook_EnqueuesTextAndImage(t *testing.T) {
	st := &memInbound{}
	h := newHandler(st)
	for _, f := range []string{"text_message.json", "image_message.json"} {
		b := fixture(t, f)
		if w := post(h, b, "message.received", signed(b)); w.Code != 200 {
			t.Fatalf("%s: %d", f, w.Code)
		}
	}
	if len(st.rows) != 2 {
		t.Fatalf("rows=%d", len(st.rows))
	}
	tx, img := st.rows[0], st.rows[1]
	if tx.WAMID != "wamid.TEXT1" || tx.Kind != KindText || tx.Body != "beli es 2000" || tx.FromPhone != "6281200000000" || tx.ReceivedAt.Unix() != 1733300000 {
		t.Errorf("text: %+v", tx)
	}
	if img.Kind != KindImage || img.MediaRef != "MEDIA_ID_1" || img.Caption != "struk indomaret" || img.MediaURL != "https://media.example.test/m/abc" {
		t.Errorf("image: %+v", img)
	}
}

func TestWebhook_MultiMessageAndOtherKindAndBadTimestamp(t *testing.T) {
	st := &memInbound{}
	b := fixture(t, "multi_message.json")
	if w := post(newHandler(st), b, "message.received", signed(b)); w.Code != 200 {
		t.Fatal(w.Code)
	}
	if len(st.rows) != 2 || st.rows[1].Kind != KindOther || !st.rows[1].ReceivedAt.Equal(hookNow) {
		t.Fatalf("%+v", st.rows)
	}
}

func TestWebhook_DuplicateIsOK(t *testing.T) {
	st := &memInbound{}
	h := newHandler(st)
	b := fixture(t, "text_message.json")
	for i := 0; i < 2; i++ {
		if w := post(h, b, "message.received", signed(b)); w.Code != 200 {
			t.Fatal(w.Code)
		}
	}
	if len(st.rows) != 1 {
		t.Fatalf("rows=%d", len(st.rows))
	}
}

func TestWebhook_IgnoresOtherAndMissingEvents(t *testing.T) {
	st := &memInbound{}
	h := newHandler(st)
	b := fixture(t, "text_message.json")
	for _, ev := range []string{"message.status", ""} {
		if w := post(h, b, ev, signed(b)); w.Code != 200 {
			t.Fatalf("event %q: %d", ev, w.Code)
		}
	}
	if len(st.rows) != 0 {
		t.Fatal("enqueued")
	}
	// Missing event + bad signature must still be 401.
	if w := post(h, b, "", "t=1,v1=00"); w.Code != 401 {
		t.Fatal(w.Code)
	}
}

func TestWebhook_BadSignature401(t *testing.T) {
	st := &memInbound{}
	b := fixture(t, "text_message.json")
	for _, sig := range []string{"", "garbage", "t=1,v1=00"} {
		w := post(newHandler(st), b, "message.received", sig)
		if w.Code != 401 || strings.TrimSpace(w.Body.String()) != "unauthorized" {
			t.Fatalf("%q: %d %q", sig, w.Code, w.Body.String())
		}
	}
	if len(st.rows) != 0 {
		t.Fatal("enqueued")
	}
}

func TestWebhook_OversizeBody413(t *testing.T) {
	b := bytes.Repeat([]byte("a"), (1<<20)+1)
	if w := post(newHandler(&memInbound{}), b, "message.received", signed(b)); w.Code != 413 {
		t.Fatal(w.Code)
	}
}

func TestWebhook_MalformedJSONWithValidSignature400(t *testing.T) {
	st := &memInbound{}
	b := []byte(`{not json`)
	if w := post(newHandler(st), b, "message.received", signed(b)); w.Code != 400 {
		t.Fatal(w.Code)
	}
	if len(st.rows) != 0 {
		t.Fatal("enqueued")
	}
}

func TestWebhook_EnqueueErrorIs500(t *testing.T) {
	st := &memInbound{err: errors.New("db down")}
	b := fixture(t, "text_message.json")
	w := post(newHandler(st), b, "message.received", signed(b))
	if w.Code != 500 || strings.Contains(w.Body.String(), "db down") {
		t.Fatalf("%d %q", w.Code, w.Body.String())
	}
}
