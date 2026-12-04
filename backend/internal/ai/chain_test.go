package ai

import (
	"context"
	"testing"
)

type fakeChat struct {
	resp  Response
	err   error
	calls int
}

func (f *fakeChat) Complete(context.Context, Request) (Response, error) {
	f.calls++
	return f.resp, f.err
}

func TestChain_FallsThroughOnRetryable(t *testing.T) {
	a := &fakeChat{err: &StatusError{Provider: "a", Code: 429}}
	b := &fakeChat{resp: Response{Content: "ok", Provider: "b"}}
	got, err := NewChain(a, b).Complete(context.Background(), Request{})
	if err != nil {
		t.Fatal(err)
	}
	if got.Content != "ok" || got.Provider != "b" {
		t.Fatalf("got %+v", got)
	}
}

func TestChain_StopsOnNonRetryable(t *testing.T) {
	a := &fakeChat{err: &StatusError{Provider: "a", Code: 400}}
	b := &fakeChat{resp: Response{Content: "ok"}}
	_, err := NewChain(a, b).Complete(context.Background(), Request{})
	if err == nil {
		t.Fatal("want error")
	}
	if b.calls != 0 {
		t.Fatalf("second provider called %d times", b.calls)
	}
}

func TestChain_ReturnsLastErrorWhenAllFail(t *testing.T) {
	a := &fakeChat{err: &StatusError{Provider: "a", Code: 429}}
	b := &fakeChat{err: &StatusError{Provider: "b", Code: 503}}
	_, err := NewChain(a, b).Complete(context.Background(), Request{})
	se, ok := err.(*StatusError)
	if !ok || se.Code != 503 {
		t.Fatalf("got %v", err)
	}
}

func TestChain_EmptyIsNotConfigured(t *testing.T) {
	_, err := NewChain().Complete(context.Background(), Request{})
	if err == nil {
		t.Fatal("want error")
	}
}
