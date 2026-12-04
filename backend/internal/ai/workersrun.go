package ai

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
)

// WorkersAIRun calls Cloudflare Workers AI's native run endpoint. Its
// OpenAI-compatible endpoint rejects images, so vision goes through here.
type WorkersAIRun struct {
	name     string
	baseURL  string
	apiToken string
	model    string
	hc       *http.Client
}

type workersRunRequest struct {
	Messages       []wireMessage `json:"messages"`
	MaxTokens      int           `json:"max_tokens"`
	Temperature    float64       `json:"temperature"`
	ResponseFormat struct {
		Type string `json:"type"`
	} `json:"response_format"`
}

type workersRunResponse struct {
	Result struct {
		Response json.RawMessage `json:"response"`
	} `json:"result"`
	Success bool `json:"success"`
}

// NewWorkersAIRun builds a client. baseURL is without "/run" (for example
// https://api.cloudflare.com/client/v4/accounts/{id}/ai). hc nil uses a
// client with a 45s timeout. An empty apiToken makes Complete return
// ErrNotConfigured without a network call.
func NewWorkersAIRun(name, baseURL, apiToken, model string, hc *http.Client) *WorkersAIRun {
	if hc == nil {
		hc = &http.Client{Timeout: defaultTimeout}
	}
	return &WorkersAIRun{
		name:     name,
		baseURL:  strings.TrimSuffix(baseURL, "/"),
		apiToken: apiToken,
		model:    model,
		hc:       hc,
	}
}

// Complete implements Chat.
func (c *WorkersAIRun) Complete(ctx context.Context, req Request) (Response, error) {
	if c.apiToken == "" {
		return Response{}, fmt.Errorf("%s: %w", c.name, ErrNotConfigured)
	}
	payload := workersRunRequest{
		Messages:    toWireMessages(req.Messages),
		MaxTokens:   req.MaxTokens,
		Temperature: req.Temperature,
	}
	payload.ResponseFormat.Type = "json_object"

	// The model path is not escaped: "@cf/meta/..." is part of the route.
	body, err := postJSON(ctx, c.hc, c.name, c.baseURL+"/run/"+c.model, c.apiToken, payload)
	if err != nil {
		return Response{}, err
	}

	var parsed workersRunResponse
	if err := json.Unmarshal(body, &parsed); err != nil {
		return Response{}, fmt.Errorf("ai provider %q: parse response: %w: %w", c.name, errBadResponse, err)
	}
	if !parsed.Success {
		return Response{}, fmt.Errorf("ai provider %q: success false: %w", c.name, errBadResponse)
	}
	content := responseText(parsed.Result.Response)
	if strings.TrimSpace(content) == "" {
		return Response{}, fmt.Errorf("ai provider %q: empty content: %w", c.name, errNoContent)
	}
	return Response{Content: content, Provider: c.name}, nil
}

// responseText returns the model reply: a JSON string is unquoted, a JSON
// object (json_object mode can return one) is passed on as its JSON text.
func responseText(raw json.RawMessage) string {
	if len(raw) == 0 || string(raw) == "null" {
		return ""
	}
	var s string
	if err := json.Unmarshal(raw, &s); err == nil {
		return s
	}
	return string(raw)
}
