package receipts

import (
	"context"
	"errors"
	"log/slog"
	"time"
)

// maxImageBytes caps the uploaded photo — receipts are small, and this also
// bounds the size of the base64 payload sent to the AI endpoint.
const maxImageBytes = 8 * 1024 * 1024

var supportedMimeTypes = map[string]bool{
	"image/jpeg": true,
	"image/png":  true,
	"image/webp": true,
}

// Service enforces the daily rate limit, calls the Scanner, and records
// every attempt (success or failure) to ScanStore for that limit and for
// abuse visibility — never anything extracted from the receipt itself.
type Service struct {
	scanner    Scanner
	store      ScanStore
	dailyLimit int
	now        func() time.Time
	photos     PhotoSaver
	members    MembershipChecker
}

// Option configures optional Service collaborators.
type Option func(*Service)

// WithPhotos enables keeping the scanned photo for the app. Without it (R2
// not configured) Scan behaves exactly as before.
func WithPhotos(photos PhotoSaver, members MembershipChecker) Option {
	return func(s *Service) { s.photos, s.members = photos, members }
}

func NewService(scanner Scanner, store ScanStore, dailyLimit int, opts ...Option) *Service {
	s := &Service{scanner: scanner, store: store, dailyLimit: dailyLimit, now: time.Now}
	for _, opt := range opts {
		opt(s)
	}
	return s
}

// Scan validates the upload, enforces the per-user daily limit, and — only
// if both pass — calls the model. It never touches the transactions ledger;
// the caller decides whether/how to save the draft (via the existing
// POST /transactions endpoint), per docs/adr/0002-ai-receipt-scanning.md.
func (s *Service) Scan(ctx context.Context, userID, workspaceID string, image []byte, mimeType string) (Draft, error) {
	if len(image) == 0 || !supportedMimeTypes[mimeType] {
		return Draft{}, ErrUnsupportedImage
	}
	if len(image) > maxImageBytes {
		return Draft{}, ErrImageTooLarge
	}

	// Membership is checked before the limit and the model call so a forbidden
	// request costs neither an AI call nor a daily-limit slot.
	if workspaceID != "" && s.members != nil {
		if err := s.members.RequireMembership(ctx, workspaceID, userID); err != nil {
			return Draft{}, err
		}
	}

	since := s.now().Add(-24 * time.Hour)
	count, err := s.store.CountSince(ctx, userID, since)
	if err != nil {
		return Draft{}, err
	}
	if count >= s.dailyLimit {
		return Draft{}, ErrRateLimited
	}

	draft, scanErr := s.scanner.Scan(ctx, image, mimeType)
	if scanErr != nil {
		if !errors.Is(scanErr, ErrNotConfigured) {
			slog.Error("receipt scan failed", "user_id", userID, "error", scanErr)
		}
		_ = s.store.Record(ctx, ScanRecord{UserID: userID, Status: ScanStatusFailed, ErrorCode: classifyError(scanErr), Provider: providerNone})
		if errors.Is(scanErr, ErrNotConfigured) {
			return Draft{}, ErrNotConfigured
		}
		return Draft{}, ErrScanFailed
	}

	if err := s.store.Record(ctx, ScanRecord{UserID: userID, Status: ScanStatusOK, Provider: draft.Provider}); err != nil {
		return Draft{}, err
	}

	// Best-effort: a storage failure never fails a scan that already succeeded.
	if workspaceID != "" && s.photos != nil {
		id, saveErr := s.photos.Save(ctx, workspaceID, userID, photoSource, image)
		if saveErr != nil {
			slog.Error("receipt photo store failed", "user_id", userID, "workspace_id", workspaceID, "error", saveErr)
		} else {
			draft.ReceiptPhotoID = id
		}
	}

	return draft, nil
}

// classifyError reduces a scanner error to a short, non-sensitive code safe
// to store — the real error (which may include provider response bodies) is
// logged server-side by the caller, never persisted.
func classifyError(err error) string {
	if errors.Is(err, ErrNotConfigured) {
		return "not_configured"
	}
	return "provider_error"
}
