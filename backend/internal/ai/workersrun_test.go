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

func TestWorkersAIRun_PostsToRunPathAndReadsResultResponse(t *testing.T) {
	for name, reply := range map[string]string{
		"string": `{"result":{"response":"{\"a\":1}"},"success":true}`,
		"object": `{"result":{"response":{"a":1}},"success":true}`,
	} {
		t.Run(name, func(t *testing.T) {
			var gotPath, gotAuth string
			var body map[string]any
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				gotPath, gotAuth = r.RequestURI, r.Header.Get("Authorization")
				raw, _ := io.ReadAll(r.Body)
				_ = json.Unmarshal(raw, &body)
				_, _ = w.Write([]byte(reply))
			}))
			defer srv.Close()

			c := NewWorkersAIRun("wai", srv.URL+"/acc/ai/", "tok", "@cf/meta/llama-3.2-11b-vision-instruct", nil)
			resp, err := c.Complete(context.Background(), Request{Messages: []Message{
				{Role: "user", Text: "read", ImageDataURL: "data:image/png;base64,AAA"},
			}, MaxTokens: 5})
			if err != nil {
				t.Fatal(err)
			}
			if resp.Content != `{"a":1}` || resp.Provider != "wai" {
				t.Fatalf("resp %+v", resp)
			}
			if !strings.HasSuffix(gotPath, "/run/@cf/meta/llama-3.2-11b-vision-instruct") || gotAuth != "Bearer tok" {
				t.Fatalf("path=%q auth=%q", gotPath, gotAuth)
			}
			if body["response_format"].(map[string]any)["type"] != "json_object" {
				t.Fatalf("response_format %v", body["response_format"])
			}
			parts := body["messages"].([]any)[0].(map[string]any)["content"].([]any)
			if parts[1].(map[string]any)["type"] != "image_url" {
				t.Fatalf("parts %v", parts)
			}
		})
	}
}

func TestWorkersAIRun_StatusErrorHidesBody(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(403)
		_, _ = w.Write([]byte("secret-detail"))
	}))
	defer srv.Close()
	_, err := NewWorkersAIRun("w", srv.URL, "t", "m", nil).Complete(context.Background(), Request{})
	var se *StatusError
	if !errors.As(err, &se) || se.Code != 403 || strings.Contains(err.Error(), "secret-detail") {
		t.Fatalf("err=%v", err)
	}
}

func TestWorkersAIRun_EmptyTokenAndEmptyContent(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"result":{"response":""},"success":true}`))
	}))
	defer srv.Close()
	if _, err := NewWorkersAIRun("w", srv.URL, "", "m", nil).Complete(context.Background(), Request{}); !errors.Is(err, ErrNotConfigured) {
		t.Fatalf("err=%v", err)
	}
	_, err := NewWorkersAIRun("w", srv.URL, "t", "m", nil).Complete(context.Background(), Request{})
	if err == nil || !Retryable(err) {
		t.Fatalf("err=%v", err)
	}
}

func TestWorkersAIRun_MalformedEnvelopeIsRetryable(t *testing.T) {
	for _, reply := range []string{`not json`, `{"success":false,"errors":[{"code":1}]}`, `{"success":true}`} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			_, _ = w.Write([]byte(reply))
		}))
		_, err := NewWorkersAIRun("w", srv.URL, "t", "m", nil).Complete(context.Background(), Request{})
		srv.Close()
		if err == nil || !Retryable(err) {
			t.Fatalf("reply %q: err=%v", reply, err)
		}
	}
}
