package receipts

import (
	"bytes"
	"catetin-backend/internal/auth"
	"context"
	"errors"
	"log/slog"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

const validJPEG = "image/jpeg"

func someBytes() []byte { return []byte{0xFF, 0xD8, 0xFF, 0xE0} }

func TestService_Scan_RejectsAnUnsupportedMimeTypeBeforeCallingTheScanner(t *testing.T) {
	scanner := &fakeScanner{}
	svc := NewService(scanner, &memoryScanStore{}, 10)

	_, err := svc.Scan(context.Background(), "user-1", "", someBytes(), "application/pdf")
	if !errors.Is(err, ErrUnsupportedImage) {
		t.Errorf("error = %v, want ErrUnsupportedImage", err)
	}
	if scanner.called {
		t.Error("scanner was called for an unsupported image type — it must be rejected first")
	}
}

func TestService_Scan_RejectsAnEmptyImage(t *testing.T) {
	svc := NewService(&fakeScanner{}, &memoryScanStore{}, 10)
	if _, err := svc.Scan(context.Background(), "user-1", "", []byte{}, validJPEG); !errors.Is(err, ErrUnsupportedImage) {
		t.Errorf("error = %v, want ErrUnsupportedImage", err)
	}
}

func TestService_Scan_RejectsAnImageOverTheSizeCap(t *testing.T) {
	scanner := &fakeScanner{}
	svc := NewService(scanner, &memoryScanStore{}, 10)

	oversized := make([]byte, maxImageBytes+1)
	_, err := svc.Scan(context.Background(), "user-1", "", oversized, validJPEG)
	if !errors.Is(err, ErrImageTooLarge) {
		t.Errorf("error = %v, want ErrImageTooLarge", err)
	}
	if scanner.called {
		t.Error("scanner was called for an oversized image — it must be rejected first")
	}
}

func TestService_Scan_EnforcesTheDailyLimitBeforeCallingTheScanner(t *testing.T) {
	scanner := &fakeScanner{draft: Draft{Merchant: "Warung"}}
	store := &memoryScanStore{}
	svc := NewService(scanner, store, 1)
	ctx := context.Background()

	if _, err := svc.Scan(ctx, "user-1", "", someBytes(), validJPEG); err != nil {
		t.Fatalf("first scan (within limit) error = %v", err)
	}
	if !scanner.called {
		t.Fatal("scanner was not called for the first (allowed) scan")
	}

	scanner.called = false
	_, err := svc.Scan(ctx, "user-1", "", someBytes(), validJPEG)
	if !errors.Is(err, ErrRateLimited) {
		t.Errorf("second scan error = %v, want ErrRateLimited", err)
	}
	if scanner.called {
		t.Error("scanner was called after the daily limit was already reached")
	}
}

func TestService_Scan_DailyLimitIsPerUser(t *testing.T) {
	scanner := &fakeScanner{draft: Draft{Merchant: "Warung"}}
	store := &memoryScanStore{}
	svc := NewService(scanner, store, 1)
	ctx := context.Background()

	if _, err := svc.Scan(ctx, "user-a", "", someBytes(), validJPEG); err != nil {
		t.Fatalf("user-a scan error = %v", err)
	}
	if _, err := svc.Scan(ctx, "user-b", "", someBytes(), validJPEG); err != nil {
		t.Errorf("user-b scan error = %v, want nil (limit is per-user, not global)", err)
	}
}

func TestService_Scan_RecordsAFailureAndReturnsTheGenericErrorOnScannerFailure(t *testing.T) {
	scanner := &fakeScanner{err: errors.New("AI endpoint returned status 500")}
	store := &memoryScanStore{}
	svc := NewService(scanner, store, 10)

	_, err := svc.Scan(context.Background(), "user-1", "", someBytes(), validJPEG)
	if !errors.Is(err, ErrScanFailed) {
		t.Errorf("error = %v, want the generic ErrScanFailed (never leak the provider error to the caller)", err)
	}
	if len(store.records) != 1 || store.records[0].Status != ScanStatusFailed || store.records[0].Provider != providerNone {
		t.Errorf("records = %+v, want exactly one failed record with provider %q", store.records, providerNone)
	}
}

func TestService_Scan_NotConfiguredIsReturnedAsIs(t *testing.T) {
	scanner := &fakeScanner{err: ErrNotConfigured}
	svc := NewService(scanner, &memoryScanStore{}, 10)

	_, err := svc.Scan(context.Background(), "user-1", "", someBytes(), validJPEG)
	if !errors.Is(err, ErrNotConfigured) {
		t.Errorf("error = %v, want ErrNotConfigured (distinct from a scan failure, so the handler can 503 instead of 422)", err)
	}
}

func TestService_Scan_RecordsSuccessAndReturnsTheDraft(t *testing.T) {
	want := Draft{Merchant: "Warung Bu Tini", TotalMinor: 5000000, Currency: "IDR", Confidence: 0.9, Provider: "workers-ai/llama-vision"}
	scanner := &fakeScanner{draft: want}
	store := &memoryScanStore{}
	svc := NewService(scanner, store, 10)

	got, err := svc.Scan(context.Background(), "user-1", "", someBytes(), validJPEG)
	if err != nil {
		t.Fatalf("Scan() error = %v", err)
	}
	if got.Merchant != want.Merchant || got.TotalMinor != want.TotalMinor {
		t.Errorf("draft = %+v, want %+v", got, want)
	}
	if len(store.records) != 1 || store.records[0].Status != ScanStatusOK || store.records[0].Provider != want.Provider {
		t.Errorf("records = %+v, want exactly one ok record naming the provider", store.records)
	}
}

type fakePhotoSaver struct {
	id     string
	err    error
	calls  int
	gotWS  string
	gotSrc string
}

func (f *fakePhotoSaver) Save(_ context.Context, workspaceID, _ string, source string, _ []byte) (string, error) {
	f.calls++
	f.gotWS, f.gotSrc = workspaceID, source
	return f.id, f.err
}

type fakeMembers struct{ err error }

func (f fakeMembers) RequireMembership(context.Context, string, string) error { return f.err }

const wsID = "11111111-1111-1111-1111-111111111111"

func TestScan_StoresPhotoWhenWorkspaceGiven(t *testing.T) {
	saver := &fakePhotoSaver{id: "photo-1"}
	svc := NewService(&fakeScanner{draft: Draft{Merchant: "Warung"}}, &memoryScanStore{}, 10, WithPhotos(saver, fakeMembers{}))

	got, err := svc.Scan(context.Background(), "user-1", wsID, someBytes(), validJPEG)
	if err != nil {
		t.Fatalf("Scan() error = %v", err)
	}
	if got.ReceiptPhotoID != "photo-1" {
		t.Errorf("ReceiptPhotoID = %q, want photo-1", got.ReceiptPhotoID)
	}
	if saver.gotWS != wsID || saver.gotSrc != "app" {
		t.Errorf("saved with workspace %q source %q, want %q / app", saver.gotWS, saver.gotSrc, wsID)
	}
}

func TestScan_NoWorkspaceNoPhoto(t *testing.T) {
	saver := &fakePhotoSaver{id: "photo-1"}
	svc := NewService(&fakeScanner{}, &memoryScanStore{}, 10, WithPhotos(saver, fakeMembers{}))

	got, err := svc.Scan(context.Background(), "user-1", "", someBytes(), validJPEG)
	if err != nil {
		t.Fatalf("Scan() error = %v", err)
	}
	if got.ReceiptPhotoID != "" || saver.calls != 0 {
		t.Errorf("photo id %q, save calls %d; want none", got.ReceiptPhotoID, saver.calls)
	}
}

func TestScan_NilSaverBehaviorUnchanged(t *testing.T) {
	svc := NewService(&fakeScanner{}, &memoryScanStore{}, 10)
	got, err := svc.Scan(context.Background(), "user-1", wsID, someBytes(), validJPEG)
	if err != nil || got.ReceiptPhotoID != "" {
		t.Errorf("got %+v, %v; want empty photo id and no error", got, err)
	}
}

func TestScan_NonMemberWorkspaceIs403(t *testing.T) {
	scanner := &fakeScanner{}
	store := &memoryScanStore{}
	saver := &fakePhotoSaver{id: "photo-1"}
	svc := NewService(scanner, store, 10, WithPhotos(saver, fakeMembers{err: ErrNotWorkspaceMember}))

	_, err := svc.Scan(context.Background(), "user-1", wsID, someBytes(), validJPEG)
	if !errors.Is(err, ErrNotWorkspaceMember) {
		t.Fatalf("error = %v, want ErrNotWorkspaceMember", err)
	}
	if scanner.called || saver.calls != 0 || len(store.records) != 0 {
		t.Error("forbidden request must not call the scanner, save a photo or use a daily-limit slot")
	}
	rec := httptest.NewRecorder()
	writeServiceError(rec, err)
	if rec.Code != http.StatusForbidden {
		t.Errorf("status = %d, want 403", rec.Code)
	}
}

func TestScan_MembershipInfraErrorFailsClosed(t *testing.T) {
	scanner := &fakeScanner{}
	svc := NewService(scanner, &memoryScanStore{}, 10, WithPhotos(&fakePhotoSaver{}, fakeMembers{err: errors.New("db down")}))
	if _, err := svc.Scan(context.Background(), "user-1", wsID, someBytes(), validJPEG); err == nil || scanner.called {
		t.Errorf("err = %v, scanner called = %v; want error and no scan", err, scanner.called)
	}
}

func TestScan_StorageFailureStillReturnsDraft(t *testing.T) {
	saver := &fakePhotoSaver{err: errors.New("r2 down")}
	svc := NewService(&fakeScanner{draft: Draft{Merchant: "Warung"}}, &memoryScanStore{}, 10, WithPhotos(saver, fakeMembers{}))

	got, err := svc.Scan(context.Background(), "user-1", wsID, someBytes(), validJPEG)
	if err != nil {
		t.Fatalf("Scan() error = %v, want nil (storage is best-effort)", err)
	}
	if got.Merchant != "Warung" || got.ReceiptPhotoID != "" {
		t.Errorf("draft = %+v, want merchant kept and no photo id", got)
	}
}

func TestScan_NoPhotoSavedWhenScanFails(t *testing.T) {
	saver := &fakePhotoSaver{id: "photo-1"}
	svc := NewService(&fakeScanner{err: errors.New("boom")}, &memoryScanStore{}, 10, WithPhotos(saver, fakeMembers{}))
	_, _ = svc.Scan(context.Background(), "user-1", wsID, someBytes(), validJPEG)
	if saver.calls != 0 {
		t.Error("photo saved even though the scan failed")
	}
}

func TestScanHandler_RejectsMalformedWorkspaceID(t *testing.T) {
	body := &bytes.Buffer{}
	mw := multipart.NewWriter(body)
	_ = mw.WriteField("workspaceId", "not-a-uuid")
	_ = mw.Close()
	req := httptest.NewRequest(http.MethodPost, "/receipts/scan", body)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	issuer := auth.NewTokenIssuer("test-signing-key-test-signing-key-123")
	token, _, _ := issuer.IssueAccessToken("user-1")
	req.Header.Set("Authorization", "Bearer "+token)
	rec := httptest.NewRecorder()

	auth.RequireAuth(issuer)(ScanHandler(NewService(&fakeScanner{}, &memoryScanStore{}, 10))).ServeHTTP(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Errorf("status = %d, want 400", rec.Code)
	}
}

func TestWriteServiceError_UnexpectedErrorIsLoggedAndGeneric500(t *testing.T) {
	var logs strings.Builder
	prev := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logs, nil)))
	defer slog.SetDefault(prev)

	svc := NewService(&fakeScanner{}, &memoryScanStore{}, 10, WithPhotos(&fakePhotoSaver{}, fakeMembers{err: errors.New("db down")}))
	_, err := svc.Scan(context.Background(), "user-1", wsID, someBytes(), validJPEG)

	rec := httptest.NewRecorder()
	writeServiceError(rec, err)
	if rec.Code != http.StatusInternalServerError {
		t.Errorf("status = %d, want 500", rec.Code)
	}
	if !strings.Contains(rec.Body.String(), "internal error") || strings.Contains(rec.Body.String(), "db down") {
		t.Errorf("body = %q, want generic internal error without the cause", rec.Body.String())
	}
	if !strings.Contains(logs.String(), "db down") {
		t.Errorf("log = %q, want the underlying error logged", logs.String())
	}
}
