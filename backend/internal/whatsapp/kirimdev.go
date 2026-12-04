package whatsapp

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
)

const kirimdevBaseURL = "https://api.kirimdev.com/v1"

// KirimdevClient sends WhatsApp messages and downloads media through KirimDev.
// The API key only ever goes in the Authorization header; errors carry the
// HTTP status code but never the key or a response body.
type KirimdevClient struct {
	apiKey, phoneNumberID string
	hc                    *http.Client
}

func NewKirimdevClient(apiKey, phoneNumberID string, hc *http.Client) *KirimdevClient {
	if hc == nil {
		hc = http.DefaultClient
	}
	return &KirimdevClient{apiKey: apiKey, phoneNumberID: phoneNumberID, hc: hc}
}

// StatusError is a non-2xx KirimDev reply.
type StatusError struct{ Code int }

func (e *StatusError) Error() string { return fmt.Sprintf("kirimdev returned HTTP %d", e.Code) }

// sanitize drops the URL (which could embed ids) from transport errors.
func sanitize(err error) error {
	if ue, ok := err.(*url.Error); ok {
		return fmt.Errorf("kirimdev request failed: %w", ue.Err)
	}
	return err
}

func (c *KirimdevClient) SendText(ctx context.Context, toPhone, body, replyToWAMID string) error {
	payload := map[string]any{
		"messaging_product": "whatsapp",
		"to":                toPhone,
		"type":              "text",
		"text":              map[string]string{"body": body},
	}
	if replyToWAMID != "" {
		payload["context"] = map[string]string{"message_id": replyToWAMID}
	}
	b, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost,
		kirimdevBaseURL+"/"+url.PathEscape(c.phoneNumberID)+"/messages", bytes.NewReader(b))
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+c.apiKey)
	req.Header.Set("Content-Type", "application/json")
	resp, err := c.hc.Do(req)
	if err != nil {
		return sanitize(err)
	}
	defer resp.Body.Close()
	io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return &StatusError{Code: resp.StatusCode}
	}
	return nil
}

// DownloadMedia fetches the media of an inbound message. The endpoint answers
// 302 to the file; the stdlib client follows it and drops Authorization when
// the target is another host. More than maxBytes of content is an error.
func (c *KirimdevClient) DownloadMedia(ctx context.Context, wamid string, maxBytes int64) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet,
		kirimdevBaseURL+"/"+url.PathEscape(c.phoneNumberID)+"/messages/"+url.PathEscape(wamid)+"/media", nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+c.apiKey)
	resp, err := c.hc.Do(req)
	if err != nil {
		return nil, sanitize(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return nil, &StatusError{Code: resp.StatusCode}
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxBytes+1))
	if err != nil {
		return nil, sanitize(err)
	}
	if int64(len(data)) > maxBytes {
		return nil, fmt.Errorf("media exceeds %d bytes", maxBytes)
	}
	return data, nil
}
