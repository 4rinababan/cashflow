// Package receiptstore keeps receipt photos in object storage (Cloudflare R2)
// with bookkeeping rows in Postgres.
package receiptstore

import (
	"errors"
	"net/http"
	"time"
)

// MaxImageBytes is the largest accepted receipt image.
const MaxImageBytes = 5 << 20

var (
	ErrNotFound        = errors.New("receipt photo not found")
	ErrInvalidImage    = errors.New("invalid receipt image")
	ErrAlreadyAttached = errors.New("receipt photo already attached")
)

// Photo is one stored receipt image. TransactionID is nil until attached.
type Photo struct {
	ID              string
	WorkspaceID     string
	TransactionID   *string
	ObjectKey       string
	ContentType     string
	SizeBytes       int
	Source          string
	CreatedByUserID string
	CreatedAt       time.Time
}

// DetectImageType sniffs the content type from the bytes (never from a
// client-supplied header) and accepts only JPEG, PNG and WebP up to MaxImageBytes.
func DetectImageType(b []byte) (string, error) {
	if len(b) == 0 || len(b) > MaxImageBytes {
		return "", ErrInvalidImage
	}
	ct := http.DetectContentType(b)
	switch ct {
	case "image/jpeg", "image/png", "image/webp":
		return ct, nil
	}
	return "", ErrInvalidImage
}
