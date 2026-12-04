package ai

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

const defaultTimeout = 45 * time.Second

// maxResponseBytes bounds how much of a success reply is read.
const maxResponseBytes = 4 << 20

// ----- wire shapes shared by OpenAICompatible and WorkersAIRun -----

// wireMessage.Content is `any`: a plain string for text-only messages, an
// array of content parts when an image is attached.
type wireMessage struct {
	Role    string `json:"role"`
	Content any    `json:"content"`
}

type wireContentPart struct {
	Type     string        `json:"type"`
	Text     string        `json:"text,omitempty"`
	ImageURL *wireImageURL `json:"image_url,omitempty"`
}

type wireImageURL struct {
	URL string `json:"url"`
}

func toWireMessages(msgs []Message) []wireMessage {
	out := make([]wireMessage, 0, len(msgs))
	for _, m := range msgs {
		if m.ImageDataURL == "" {
			out = append(out, wireMessage{Role: m.Role, Content: m.Text})
			continue
		}
		out = append(out, wireMessage{Role: m.Role, Content: []wireContentPart{
			{Type: "text", Text: m.Text},
			{Type: "image_url", ImageURL: &wireImageURL{URL: m.ImageDataURL}},
		}})
	}
	return out
}

// postJSON sends payload as JSON with a Bearer token and returns the body of
// a 200 reply. Any other status becomes a *StatusError without the body.
func postJSON(ctx context.Context, hc *http.Client, provider, url, token string, payload any) ([]byte, error) {
	raw, err := json.Marshal(payload)
	if err != nil {
		return nil, fmt.Errorf("ai provider %q: marshal request: %w", provider, err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(raw))
	if err != nil {
		return nil, fmt.Errorf("ai provider %q: build request: %w", provider, err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+token)

	resp, err := hc.Do(req)
	if err != nil {
		// url.Error text includes the URL but never headers or body.
		return nil, fmt.Errorf("ai provider %q: call failed: %w", provider, err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		// Never keep or read the error body: it may echo request data.
		return nil, &StatusError{Provider: provider, Code: resp.StatusCode}
	}

	body, err := io.ReadAll(io.LimitReader(resp.Body, maxResponseBytes+1))
	if err != nil {
		return nil, fmt.Errorf("ai provider %q: read response: %w", provider, err)
	}
	if len(body) > maxResponseBytes {
		return nil, fmt.Errorf("ai provider %q: response exceeds %d bytes: %w", provider, maxResponseBytes, errBadResponse)
	}
	return body, nil
}

// ----- OpenAICompatible -----

type chatCompletionsRequest struct {
	Model       string        `json:"model"`
	Messages    []wireMessage `json:"messages"`
	MaxTokens   int           `json:"max_tokens"`
	Temperature float64       `json:"temperature"`
}

type chatCompletionsResponse struct {
	Choices []struct {
		Message struct {
			Content string `json:"content"`
		} `json:"message"`
		FinishReason string `json:"finish_reason"`
	} `json:"choices"`
}

// OpenAICompatible calls an OpenAI-compatible /chat/completions API.
type OpenAICompatible struct {
	name     string
	endpoint string
	apiKey   string
	model    string
	hc       *http.Client
}

// NewOpenAICompatible builds a client. endpoint is the base URL without
// "/chat/completions". hc nil uses a client with a 45s timeout. An empty
// apiKey makes Complete return ErrNotConfigured without a network call.
func NewOpenAICompatible(name, endpoint, apiKey, model string, hc *http.Client) *OpenAICompatible {
	if hc == nil {
		hc = &http.Client{Timeout: defaultTimeout}
	}
	return &OpenAICompatible{
		name:     name,
		endpoint: strings.TrimSuffix(endpoint, "/"),
		apiKey:   apiKey,
		model:    model,
		hc:       hc,
	}
}

// Complete implements Chat.
func (c *OpenAICompatible) Complete(ctx context.Context, req Request) (Response, error) {
	if c.apiKey == "" {
		return Response{}, fmt.Errorf("%s: %w", c.name, ErrNotConfigured)
	}
	body, err := postJSON(ctx, c.hc, c.name, c.endpoint+"/chat/completions", c.apiKey, chatCompletionsRequest{
		Model:       c.model,
		Messages:    toWireMessages(req.Messages),
		MaxTokens:   req.MaxTokens,
		Temperature: req.Temperature,
	})
	if err != nil {
		return Response{}, err
	}

	var parsed chatCompletionsResponse
	if err := json.Unmarshal(body, &parsed); err != nil {
		return Response{}, fmt.Errorf("ai provider %q: parse response: %w: %w", c.name, errBadResponse, err)
	}
	if len(parsed.Choices) == 0 {
		return Response{}, fmt.Errorf("ai provider %q: response had no choices: %w", c.name, errBadResponse)
	}
	choice := parsed.Choices[0]
	if strings.TrimSpace(choice.Message.Content) == "" {
		// A reasoning model can spend its whole token budget thinking and
		// leave nothing for the answer; report it specifically.
		if choice.FinishReason == "length" {
			return Response{}, fmt.Errorf("ai provider %q: out of tokens before answering (finish_reason length): %w", c.name, errNoContent)
		}
		return Response{}, fmt.Errorf("ai provider %q: empty content (finish_reason %q): %w", c.name, choice.FinishReason, errNoContent)
	}
	return Response{Content: choice.Message.Content, Provider: c.name}, nil
}
