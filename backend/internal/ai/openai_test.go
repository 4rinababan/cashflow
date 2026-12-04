package ai

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestOpenAICompatible_SendsTextAndImageParts(t *testing.T) {
	var gotAuth, gotPath string
	var body map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth = r.Header.Get("Authorization")
		gotPath = r.URL.Path
		raw, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(raw, &body)
		_, _ = w.Write([]byte(`{"choices":[{"message":{"content":"hi"},"finish_reason":"stop"}]}`))
	}))
	defer srv.Close()

	c := NewOpenAICompatible("p", srv.URL+"/", "k", "m1", nil)
	resp, err := c.Complete(context.Background(), Request{Messages: []Message{
		{Role: "system", Text: "sys"},
		{Role: "user", Text: "look", ImageDataURL: "data:image/jpeg;base64,AAA"},
	}, MaxTokens: 10, Temperature: 0.1})
	if err != nil {
		t.Fatal(err)
	}
	if resp.Content != "hi" || resp.Provider != "p" {
		t.Fatalf("resp %+v", resp)
	}
	if gotAuth != "Bearer k" || gotPath != "/chat/completions" {
		t.Fatalf("auth=%q path=%q", gotAuth, gotPath)
	}
	if body["model"] != "m1" {
		t.Fatalf("model %v", body["model"])
	}
	msgs := body["messages"].([]any)
	if s, ok := msgs[0].(map[string]any)["content"].(string); !ok || s != "sys" {
		t.Fatalf("system content %v", msgs[0])
	}
	parts := msgs[1].(map[string]any)["content"].([]any)
	img := parts[1].(map[string]any)
	if img["type"] != "image_url" || img["image_url"].(map[string]any)["url"] != "data:image/jpeg;base64,AAA" {
		t.Fatalf("image part %v", img)
	}
}

func TestOpenAICompatible_EmptyKeyIsNotConfigured(t *testing.T) {
	called := false
	srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { called = true }))
	defer srv.Close()
	_, err := NewOpenAICompatible("p", srv.URL, "", "m", nil).Complete(context.Background(), Request{})
	if !errors.Is(err, ErrNotConfigured) || called {
		t.Fatalf("err=%v called=%v", err, called)
	}
	if !Retryable(err) {
		t.Fatal("ErrNotConfigured must be retryable")
	}
}

func TestOpenAICompatible_StatusErrorHidesBody(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(429)
		_, _ = w.Write([]byte("secret-detail"))
	}))
	defer srv.Close()
	_, err := NewOpenAICompatible("p", srv.URL, "k", "m", nil).Complete(context.Background(), Request{})
	var se *StatusError
	if !errors.As(err, &se) || se.Code != 429 {
		t.Fatalf("err=%v", err)
	}
	if strings.Contains(err.Error(), "secret-detail") {
		t.Fatal("body leaked")
	}
	if !Retryable(err) {
		t.Fatal("429 retryable")
	}
}

func TestOpenAICompatible_EmptyContentAndLengthAreRetryable(t *testing.T) {
	for _, fr := range []string{"stop", "length"} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			_, _ = w.Write([]byte(`{"choices":[{"message":{"content":"  "},"finish_reason":"` + fr + `"}]}`))
		}))
		_, err := NewOpenAICompatible("p", srv.URL, "k", "m", nil).Complete(context.Background(), Request{})
		srv.Close()
		if err == nil || !Retryable(err) {
			t.Fatalf("finish_reason %s: err=%v", fr, err)
		}
	}
}

func TestRetryable(t *testing.T) {
	cases := map[int]bool{400: false, 401: false, 404: false, 403: true, 429: true, 500: true, 503: true}
	for code, want := range cases {
		if got := Retryable(&StatusError{Code: code}); got != want {
			t.Errorf("code %d: got %v want %v", code, got, want)
		}
	}
	if Retryable(nil) {
		t.Error("nil not retryable")
	}
}

func TestOpenAICompatible_NoChoicesIsRetryable(t *testing.T) {
	for _, reply := range []string{`{"choices":[]}`, `not json`} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			_, _ = w.Write([]byte(reply))
		}))
		_, err := NewOpenAICompatible("p", srv.URL, "k", "m", nil).Complete(context.Background(), Request{})
		srv.Close()
		if err == nil || !Retryable(err) {
			t.Fatalf("reply %q: err=%v", reply, err)
		}
	}
}

func TestOpenAICompatible_OversizedBodyIsRetryableBadResponse(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"choices":[{"message":{"content":"`))
		_, _ = w.Write([]byte(strings.Repeat("a", maxResponseBytes+10)))
	}))
	defer srv.Close()
	_, err := NewOpenAICompatible("p", srv.URL, "k", "m", nil).Complete(context.Background(), Request{})
	if !errors.Is(err, errBadResponse) || !Retryable(err) {
		t.Fatalf("err=%v", err)
	}
}
