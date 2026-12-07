package notifications

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"catetin-backend/internal/webpush"
)

// fakeStore keeps broadcasts visible to user "u1" only.
type fakeStore struct {
	mu       sync.Mutex
	items    []Notification
	read     map[string]bool
	subs     map[string]webpush.Subscription // endpoint -> sub
	owner    map[string]string               // endpoint -> user
	deleted  []string
	listErr  error
	imageFor map[string][]byte
}

func newFakeStore() *fakeStore {
	return &fakeStore{read: map[string]bool{}, subs: map[string]webpush.Subscription{}, owner: map[string]string{}, imageFor: map[string][]byte{}}
}

func (f *fakeStore) List(_ context.Context, userID string, limit int) ([]Notification, int, error) {
	if f.listErr != nil {
		return nil, 0, f.listErr
	}
	if userID != "u1" {
		return nil, 0, nil
	}
	var out []Notification
	unread := 0
	for _, n := range f.items {
		n.Read = f.read[n.ID]
		if !n.Read {
			unread++
		}
		out = append(out, n)
	}
	return out, unread, nil
}

func (f *fakeStore) Popup(_ context.Context, userID string) (Notification, error) {
	if userID == "u1" {
		for _, n := range f.items {
			if !f.read[n.ID] {
				return n, nil
			}
		}
	}
	return Notification{}, ErrNotFound
}

func (f *fakeStore) MarkRead(_ context.Context, userID, id string) error {
	for _, n := range f.items {
		if n.ID == id && userID == "u1" {
			f.read[id] = true
			return nil
		}
	}
	return ErrNotFound
}

func (f *fakeStore) MarkAllRead(_ context.Context, userID string) error {
	for _, n := range f.items {
		f.read[n.ID] = true
	}
	return nil
}

func (f *fakeStore) Image(_ context.Context, id string) ([]byte, string, error) {
	if b, ok := f.imageFor[id]; ok {
		return b, "image/png", nil
	}
	return nil, "", ErrNotFound
}

func (f *fakeStore) SaveSubscription(_ context.Context, userID string, sub webpush.Subscription) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.subs[sub.Endpoint], f.owner[sub.Endpoint] = sub, userID
	return nil
}

func (f *fakeStore) DeleteSubscription(_ context.Context, userID, endpoint string) error {
	if f.owner[endpoint] == userID {
		delete(f.subs, endpoint)
	}
	return nil
}

func (f *fakeStore) Subscriptions(context.Context, string) ([]webpush.Subscription, error) {
	var out []webpush.Subscription
	for _, s := range f.subs {
		out = append(out, s)
	}
	return out, nil
}

func (f *fakeStore) DeleteEndpoint(_ context.Context, endpoint string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.deleted = append(f.deleted, endpoint)
	return nil
}

func (f *fakeStore) PushContent(context.Context, string) (string, string, bool, error) {
	return "Fitur baru", strings.Repeat("a", 400), true, nil
}

const (
	id1 = "11111111-1111-1111-1111-111111111111"
	id2 = "22222222-2222-2222-2222-222222222222"
)

// asUser runs h with the auth middleware's context value set, the same way
// RequireAuth would.
func asUser(h http.Handler, userID string, req *http.Request) *httptest.ResponseRecorder {
	rec := httptest.NewRecorder()
	mux := http.NewServeMux()
	mux.Handle(req.Method+" "+patternFor(req.URL.Path), h)
	mux.ServeHTTP(rec, req.WithContext(withUser(req.Context(), userID)))
	return rec
}

func patternFor(path string) string {
	if strings.HasSuffix(path, "/read") && strings.Count(path, "/") == 3 {
		return "/notifications/{id}/read"
	}
	if strings.HasPrefix(path, "/broadcast-images/") {
		return "/broadcast-images/{id}"
	}
	return path
}

func TestListAndPopupAndRead(t *testing.T) {
	store := newFakeStore()
	sent := time.Date(2026, 12, 7, 3, 0, 0, 0, time.UTC)
	store.items = []Notification{
		{ID: id2, Title: "Promo", Body: "Diskon", HasImage: true, CTALabel: "Lihat", CTAURL: "/app/laporan", SentAt: sent},
		{ID: id1, Title: "Fitur", Body: "Baru", SentAt: sent},
	}

	rec := asUser(ListHandler(store), "u1", httptest.NewRequest(http.MethodGet, "/notifications", nil))
	var list struct {
		Notifications []notificationResponse `json:"notifications"`
		Unread        int                    `json:"unread"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &list)
	if rec.Code != 200 || list.Unread != 2 || len(list.Notifications) != 2 {
		t.Fatalf("list = %d %s", rec.Code, rec.Body)
	}
	first := list.Notifications[0]
	if first.ImageURL == nil || *first.ImageURL != "/broadcast-images/"+id2 || first.CTAURL == nil || first.SentAt != "2026-12-07T03:00:00Z" {
		t.Errorf("first = %+v", first)
	}
	if list.Notifications[1].ImageURL != nil || list.Notifications[1].CTALabel != nil {
		t.Errorf("second should have no image or CTA: %+v", list.Notifications[1])
	}

	rec = asUser(PopupHandler(store), "u1", httptest.NewRequest(http.MethodGet, "/notifications/popup", nil))
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), id2) {
		t.Fatalf("popup = %d %s", rec.Code, rec.Body)
	}
	rec = asUser(ReadHandler(store), "u1", httptest.NewRequest(http.MethodPost, "/notifications/"+id2+"/read", nil))
	if rec.Code != http.StatusNoContent {
		t.Fatalf("read = %d", rec.Code)
	}
	rec = asUser(ReadAllHandler(store), "u1", httptest.NewRequest(http.MethodPost, "/notifications/read-all", nil))
	if rec.Code != http.StatusNoContent {
		t.Fatalf("read-all = %d", rec.Code)
	}
	rec = asUser(PopupHandler(store), "u1", httptest.NewRequest(http.MethodGet, "/notifications/popup", nil))
	if rec.Code != http.StatusNoContent {
		t.Errorf("popup after reading all = %d, want 204", rec.Code)
	}
}

func TestReadRejectsOtherUsersAndBadIDs(t *testing.T) {
	store := newFakeStore()
	store.items = []Notification{{ID: id1, Title: "x", Body: "y"}}
	if rec := asUser(ReadHandler(store), "u2", httptest.NewRequest(http.MethodPost, "/notifications/"+id1+"/read", nil)); rec.Code != http.StatusNotFound {
		t.Errorf("other user = %d, want 404", rec.Code)
	}
	if rec := asUser(ReadHandler(store), "u1", httptest.NewRequest(http.MethodPost, "/notifications/nope/read", nil)); rec.Code != http.StatusNotFound {
		t.Errorf("bad id = %d, want 404", rec.Code)
	}
}

func TestListStoreErrorIsGeneric500(t *testing.T) {
	store := newFakeStore()
	store.listErr = errors.New("pq: secret detail")
	rec := asUser(ListHandler(store), "u1", httptest.NewRequest(http.MethodGet, "/notifications", nil))
	if rec.Code != 500 || strings.Contains(rec.Body.String(), "secret") {
		t.Errorf("got %d %s", rec.Code, rec.Body)
	}
}

func TestImageHandler(t *testing.T) {
	store := newFakeStore()
	store.imageFor[id1] = []byte("\x89PNG")
	mux := http.NewServeMux()
	mux.Handle("GET /broadcast-images/{id}", ImageHandler(store))
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/broadcast-images/"+id1, nil))
	if rec.Code != 200 || rec.Header().Get("Content-Type") != "image/png" || rec.Header().Get("X-Content-Type-Options") != "nosniff" {
		t.Errorf("image = %d %v", rec.Code, rec.Header())
	}
	for _, p := range []string{"/broadcast-images/" + id2, "/broadcast-images/x"} {
		rec = httptest.NewRecorder()
		mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, p, nil))
		if rec.Code != http.StatusNotFound {
			t.Errorf("%s = %d, want 404", p, rec.Code)
		}
	}
}

const (
	goodP256dh = "BCVxsr7N_eNgVRqvHtD0zTZsEc6-VV-JvLexhqUzORcxaOzi6-AYWXvTBHm4bjyPjs7Vd8pZGH6SRpkNtoIAiw4"
	goodAuth   = "BTBZMqHH6r4Tts7J_aSIgg"
)

func TestSubscribeValidatesAndUnsubscribeIsOwnOnly(t *testing.T) {
	store := newFakeStore()
	post := func(user, body string) int {
		return asUser(SubscribeHandler(store), user, httptest.NewRequest(http.MethodPost, "/push/web/subscriptions", strings.NewReader(body))).Code
	}
	good := `{"endpoint":"https://fcm.googleapis.com/fcm/send/abc","keys":{"p256dh":"` + goodP256dh + `","auth":"` + goodAuth + `"}}`
	if c := post("u1", good); c != http.StatusNoContent {
		t.Fatalf("good subscribe = %d", c)
	}
	bad := []string{
		`{"endpoint":"https://169.254.169.254/x","keys":{"p256dh":"` + goodP256dh + `","auth":"` + goodAuth + `"}}`,
		`{"endpoint":"https://fcm.googleapis.com/x","keys":{"p256dh":"AAAA","auth":"` + goodAuth + `"}}`,
		`not json`,
		`{"endpoint":"https://fcm.googleapis.com/x","keys":{"p256dh":"` + goodP256dh + `","auth":"` + strings.Repeat("A", 5000) + `"}}`,
	}
	for _, b := range bad {
		if c := post("u1", b); c != http.StatusBadRequest {
			t.Errorf("bad subscribe %q = %d, want 400", b[:min(len(b), 40)], c)
		}
	}
	del := `{"endpoint":"https://fcm.googleapis.com/fcm/send/abc"}`
	asUser(UnsubscribeHandler(store), "u2", httptest.NewRequest(http.MethodDelete, "/push/web/subscriptions", strings.NewReader(del)))
	if len(store.subs) != 1 {
		t.Error("another user's unsubscribe removed the subscription")
	}
	asUser(UnsubscribeHandler(store), "u1", httptest.NewRequest(http.MethodDelete, "/push/web/subscriptions", strings.NewReader(del)))
	if len(store.subs) != 0 {
		t.Error("own unsubscribe did not remove the subscription")
	}
}

func TestPushKeyHandler(t *testing.T) {
	rec := httptest.NewRecorder()
	PushKeyHandler("")(rec, httptest.NewRequest(http.MethodGet, "/push/web/key", nil))
	if rec.Code != http.StatusServiceUnavailable {
		t.Errorf("unconfigured = %d", rec.Code)
	}
	rec = httptest.NewRecorder()
	PushKeyHandler("BKEY")(rec, httptest.NewRequest(http.MethodGet, "/push/web/key", nil))
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), "BKEY") {
		t.Errorf("configured = %d %s", rec.Code, rec.Body)
	}
}

type fakePusher struct {
	mu      sync.Mutex
	payload []byte
	results map[string]error
	calls   int
}

func (p *fakePusher) Send(_ context.Context, sub webpush.Subscription, payload []byte) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.calls++
	p.payload = payload
	return p.results[sub.Endpoint]
}

func TestDispatcherSendsTruncatesAndDropsGoneSubscriptions(t *testing.T) {
	store := newFakeStore()
	for _, e := range []string{"https://fcm.googleapis.com/a", "https://fcm.googleapis.com/gone", "https://fcm.googleapis.com/err"} {
		store.subs[e] = webpush.Subscription{Endpoint: e}
	}
	pusher := &fakePusher{results: map[string]error{
		"https://fcm.googleapis.com/gone": webpush.ErrGone,
		"https://fcm.googleapis.com/err":  errors.New("HTTP 500"),
	}}
	d := NewDispatcher(store, pusher)
	d.Dispatch(id1)
	d.Wait()

	if pusher.calls != 3 {
		t.Errorf("calls = %d, want 3", pusher.calls)
	}
	if len(store.deleted) != 1 || store.deleted[0] != "https://fcm.googleapis.com/gone" {
		t.Errorf("deleted = %v, want only the gone endpoint", store.deleted)
	}
	var p pushPayload
	_ = json.Unmarshal(pusher.payload, &p)
	if p.ID != id1 || p.Image != "/broadcast-images/"+id1 || len([]rune(p.Body)) != maxPushBody {
		t.Errorf("payload = %+v", p)
	}
}
