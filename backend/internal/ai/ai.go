// Package ai is a provider-neutral chat client layer: an OpenAI-compatible
// client, a Cloudflare Workers AI native "run" client (used for vision), and
// a fallback chain over any of them.
package ai

import (
	"context"
	"errors"
	"fmt"
	"net"
)

// Message is one chat turn. ImageDataURL is empty for text-only messages.
type Message struct {
	Role         string
	Text         string
	ImageDataURL string
}

// Request is a provider-neutral chat request.
type Request struct {
	Messages    []Message
	MaxTokens   int
	Temperature float64
}

// Response is the model's text reply and the provider that produced it.
type Response struct {
	Content  string
	Provider string
}

// Chat is implemented by every provider and by Chain.
type Chat interface {
	Complete(ctx context.Context, req Request) (Response, error)
}

// ErrNotConfigured means the provider has no credentials; no call was made.
var ErrNotConfigured = errors.New("ai provider not configured")

// errNoContent marks a reply with no usable text (empty, or cut off by the
// token limit). Another provider may do better, so it is retryable.
var errNoContent = errors.New("ai provider returned no content")

// errBadResponse marks a 2xx reply whose envelope is unusable (unparseable,
// no choices, success false). That is a provider fault, so it is retryable.
var errBadResponse = errors.New("ai provider returned a malformed response")

// StatusError is a non-2xx reply. Error() deliberately omits the response
// body, which may echo request data or account details.
type StatusError struct {
	Provider string
	Code     int
}

func (e *StatusError) Error() string {
	return fmt.Sprintf("ai provider %q returned HTTP %d", e.Provider, e.Code)
}

// Retryable reports whether trying the next provider could help: 429, 403,
// 5xx, network errors and timeouts, empty or truncated content, and an
// unconfigured provider. Other 4xx errors mean the request itself is bad.
func Retryable(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, ErrNotConfigured) || errors.Is(err, errNoContent) || errors.Is(err, errBadResponse) {
		return true
	}
	var se *StatusError
	if errors.As(err, &se) {
		return se.Code == 429 || se.Code == 403 || se.Code >= 500
	}
	if errors.Is(err, context.Canceled) {
		return false
	}
	var ne net.Error
	return errors.As(err, &ne) || errors.Is(err, context.DeadlineExceeded)
}
