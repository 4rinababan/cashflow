# WhatsApp + AI Ledger Entry Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Let a verified WhatsApp number create income/expense transactions by text or receipt photo through the Go backend, with Workers AI (Gemini fallback) and receipt photos stored in R2 and viewable in the app.

**Architecture:** Everything lives in the existing Go backend (approach A). KirimDev webhooks land in a Postgres-backed queue and are answered `200` at once; a worker goroutine runs the conversation engine (AI intent → backend validation → policy C → ledger) and replies through KirimDev. AI calls go through a provider chain in a new `internal/ai`; photos go to R2 through a new `internal/receiptstore`.

**Tech Stack:** Go 1.22 stdlib `net/http`, `pgx/v5`, hand-written SQL migrations, `aws-sdk-go-v2` (S3 client for R2, the only new dependency), Flutter/Riverpod for the app changes.

**Spec:** `docs/superpowers/specs/2026-12-04-whatsapp-ai-ledger-design.md` (read it first; section numbers below refer to it).

## Prerequisite (owner)

The working tree has uncommitted work on transaction idempotency (`backend/migrations/0006_transaction_idempotency.*`, `backend/internal/ledger/*`, `docs/business-rules.md`). Commit or merge it before Task 4. This plan builds on `CreateTransactionInput.IdempotencyKey` and numbers its migration `0007`. Do not modify or commit those files as part of this plan.

## Global Constraints

- Backend style per ADR 0001: stdlib `net/http`, `pgx`, hand-written SQL, small vertical packages, interfaces defined where they are used, no ORM, no framework.
- Only new Go dependency: `github.com/aws/aws-sdk-go-v2` (`config`, `credentials`, `service/s3`).
- All amounts are int64 minor units; IDR `Rp 54.500` = `5450000`.
- Dates are resolved in `Asia/Jakarta`; load it with `time.LoadLocation("Asia/Jakarta")` and fall back to `time.FixedZone("WIB", 7*3600)` if tzdata is missing in the container.
- AI output is untrusted input: validated by the backend before any write.
- Never log message text, chat history, receipt content, verification codes or secrets. Log ids, phone suffix (last 4 digits), status and provider only.
- Secrets only from env; placeholders in `env.example`; nothing in compose/Dockerfile.
- WhatsApp features are off when `KIRIMDEV_API_KEY` is empty: the webhook route is not registered (404) and the worker does not start.
- Limits and windows (spec §9): session 30 min; *batal* window 15 min; ≤ 5 items per message; auto-post confidence ≥ 0.8; 50 text + 10 photo messages per user per day; unregistered reply once per 24 h; presigned URL 5 min; photo ≤ 5 MiB, `image/jpeg|png|webp`; unattached photo kept 24 h; verification code 6 digits, 24 h, 5 wrong attempts; inbound `body` cleared on done/failed, inbound rows purged after 30 days; amount sanity cap Rp 1.000.000.000 (`100000000000` minor); date not in future and not older than 366 days.
- Tests: `cd backend && go test ./...` and `go vet ./...` must pass after every task. Postgres stores have no unit tests in this repo; each task that adds SQL verifies it against the local compose database (`docker compose up -d db`, then run the API once so migrations apply).

## Review Focus

1. **Amount written as Indonesians write it** — "2000", "2.000", "Rp2.000", "2rb", "2 ribu", "2k", "1,5jt", "1.5 juta", "54.500,00". Each must parse to the same minor units the user meant; "dua ribu" (words) is not found and must lead to a "ya" confirmation, never an auto-post or a rejection. Pinned in Task 10.
2. **Two quick messages** — "beli mie" then "10rb" sent a second apart. The second must be processed after the first so it answers the question. Pinned in Task 13.
3. **"ya" with nothing pending, or after the session expired** — must reply that nothing is waiting, never post anything. Pinned in Task 11.
4. **Phone written many ways** — "+62 812-3456-7890", "0812 3456 7890", "6281234567890" (WhatsApp `from`) are the same number. Pinned in Task 9.
5. **Around midnight** — a message at 2026-12-03T17:30Z is 2026-12-04 00:30 WIB; "hari ini" is 4 Dec, "kemarin" is 3 Dec. Pinned in Task 10.

---

### Task 0: Spike — Workers AI and real KirimDev payloads (throwaway)

No feature code. Output is a short findings note that becomes part of ADR 0003 (Task 15).

**Files:**
- Create (not committed): `scratch/spike/` with a throwaway Go `main` or `curl` script.

- [ ] **Step 1: Vision over REST.** POST to `https://api.cloudflare.com/client/v4/accounts/$WORKERS_AI_ACCOUNT_ID/ai/v1/chat/completions` (Bearer `$WORKERS_AI_API_TOKEN`) with model `@cf/meta/llama-3.2-11b-vision-instruct` and the same message shape `receipts.OpenAIScanner` sends (system prompt + `image_url` data URL), using a real receipt photo. If the model asks for license acceptance, first send one request with user message `agree`. Pass = merchant/total/date correct and `usage.prompt_tokens` well above the text-only count.
- [ ] **Step 2: Text model quality.** Send the 10 sentences below through the text prompt from Task 11 Step 3 against `@cf/meta/llama-3.1-8b-instruct-fast` and `@cf/meta/llama-3.3-70b-instruct-fp8-fast`. Record which returns valid JSON with correct fields for ≥ 9/10, and neurons per call from the Cloudflare dashboard. That model becomes the `WORKERS_AI_TEXT_MODEL` default.
  `tambahkan pengeluaran hari ini beli bensin 50rb` · `hari senin kemaren saya beli es 2000` · `saya beli mie tadi` · `gaji masuk 8,5jt` · `bayar listrik 250.000 pakai BCA` · `kemarin makan siang 35rb dan parkir 5000` · `ya` · `batal` · `dapat transferan dari Budi 1.5 juta` · `beli kopi dua puluh ribu`
- [ ] **Step 3: Real webhook deliveries.** Subscribe a temporary URL (e.g. a request bin you control) to `message.received`; send one text and one photo from a phone to the KirimDev number. Record headers (`X-Kirim-*`) and body shape, whether `kirim.media_url` is on the same delivery, and the media endpoint behavior. Remove the temporary subscription afterwards. Do not commit captured payloads (they contain a phone number).
- [ ] **Step 4: Decide.** Vision passed → continue with Task 1. Vision failed → add Task 2b (proxy Worker, below) and point `WORKERS_AI_VISION_ENDPOINT` at it.

**Task 2b (only if Step 4 failed):** a Cloudflare Worker with one route `POST /v1/chat/completions`, checking `Authorization: Bearer <PROXY_TOKEN>`, mapping the OpenAI request to `env.AI.run(model, { messages, image })` and returning an OpenAI-shaped response. Lives in `infra/ai-proxy/` with its own `wrangler.toml`. The Go side changes only the endpoint URL and key.

---

### Task 1: Configuration

**Files:**
- Modify: `backend/internal/config/config.go`, `backend/internal/config/config_test.go`, `env.example`

**Interfaces:**
- Produces fields on `config.Config`:
  `KirimdevAPIKey, KirimdevPhoneNumberID, KirimdevWebhookSecrets []string` (env `KIRIMDEV_WEBHOOK_SECRET`, comma-separated to allow rotation overlap),
  `WorkersAIAccountID, WorkersAIAPIToken, WorkersAITextModel, WorkersAIVisionModel, WorkersAIVisionEndpoint` (default empty = derived from account id),
  `R2AccountID, R2AccessKeyID, R2SecretAccessKey, R2Bucket`,
  `WAAutopostMinConfidence float64` (default `0.8`), `WADailyTextLimit int` (default `50`), `WADailyPhotoLimit int` (default `10`),
  method `func (c Config) WhatsAppEnabled() bool` (true iff `KirimdevAPIKey != "" && KirimdevPhoneNumberID != "" && len(KirimdevWebhookSecrets) > 0`),
  method `func (c Config) R2Enabled() bool`.
  Defaults: `WORKERS_AI_TEXT_MODEL` = `@cf/meta/llama-3.3-70b-instruct-fp8-fast` (Task 0: 10/10 with whole-rupiah amounts); `WORKERS_AI_VISION_MODEL` = `@cf/meta/llama-3.2-11b-vision-instruct`.

- [ ] **Step 1: Write failing tests** in `config_test.go`: `TestLoad_WhatsAppDisabledWithoutKeys` (`WhatsAppEnabled() == false`), `TestLoad_WebhookSecretsSplitAndTrimmed` (`"a, b"` → `[]string{"a","b"}`), `TestLoad_AutopostConfidenceOutOfRange` (`"1.5"` → error), `TestLoad_WADefaults` (`0.8`, `50`, `10`).
- [ ] **Step 2: Run** `go test ./internal/config/ -run 'WhatsApp|Webhook|Autopost|WADefaults' -v` → FAIL.
- [ ] **Step 3: Implement** in `config.go` following the existing `getEnv` + validation style (`RECEIPT_SCAN_DAILY_LIMIT_PER_USER` is the pattern). Confidence must be in `[0,1]`; limits must be positive.
- [ ] **Step 4: Add placeholders** to `env.example` for every new key, with a one-line comment each (no real values).
- [ ] **Step 5: Run** `go test ./internal/config/ -v` → PASS.
- [ ] **Step 6: Commit** `feat(config): add WhatsApp, Workers AI and R2 settings`.

---

### Task 2: `internal/ai` — OpenAI-compatible client and provider chain

**Files:**
- Create: `backend/internal/ai/ai.go` (types, errors), `backend/internal/ai/openai.go` (HTTP client), `backend/internal/ai/chain.go`, `backend/internal/ai/jsonextract.go`
- Test: `backend/internal/ai/openai_test.go`, `backend/internal/ai/chain_test.go`, `backend/internal/ai/jsonextract_test.go`

**Interfaces:**
- Produces:
  ```go
  type Message struct { Role string; Text string; ImageDataURL string } // ImageDataURL empty for text-only
  type Request struct { Messages []Message; MaxTokens int; Temperature float64 }
  type Response struct { Content string; Provider string }
  type Chat interface { Complete(ctx context.Context, req Request) (Response, error) }

  var ErrNotConfigured = errors.New("ai provider not configured")
  type StatusError struct { Provider string; Code int } // Error() never includes the response body
  func Retryable(err error) bool // true: 429, 403, 5xx, timeouts/net errors, empty content, finish_reason "length", ErrNotConfigured; false: other 4xx

  func NewOpenAICompatible(name, endpoint, apiKey, model string, hc *http.Client) *OpenAICompatible // endpoint without "/chat/completions"; hc nil → 45s timeout
  func NewChain(providers ...Chat) *Chain // Chain implements Chat; tries in order while Retryable(err); returns last error
  func ExtractJSON(content string) string // moved from receipts.extractJSON, same behavior

  // Task 0 finding: Workers AI's OpenAI-compatible endpoint rejects images (400, code 3030).
  // Vision goes through the native run endpoint instead.
  func NewWorkersAIRun(name, baseURL, apiToken, model string, hc *http.Client) *WorkersAIRun // implements Chat; baseURL without "/run"; hc nil → 45s timeout
  ```
- Workers AI endpoint for `NewOpenAICompatible` (text): `https://api.cloudflare.com/client/v4/accounts/{WorkersAIAccountID}/ai/v1`.
- Workers AI base for `NewWorkersAIRun` (vision): `cfg.WorkersAIVisionEndpoint` when set, else `https://api.cloudflare.com/client/v4/accounts/{WorkersAIAccountID}/ai`. Request: `POST {baseURL}/run/{model}` (model path not escaped, e.g. `/run/@cf/meta/llama-3.2-11b-vision-instruct`), Bearer token, body `{"messages":[...same message/content-array shape as OpenAICompatible...],"max_tokens":N,"temperature":T,"response_format":{"type":"json_object"}}`. Response: `{"result":{"response":"..."},"success":true,"errors":[...]}`; content = `result.response` (if `response` is a JSON object rather than a string, re-marshal it to a string). Empty content → retryable error; same `StatusError`/`ErrNotConfigured` rules as `OpenAICompatible`.

- [ ] **Step 1: Write failing tests** with `httptest.Server`:
  - `TestOpenAICompatible_SendsTextAndImageParts` — request body has `model`, a system message, and a user message whose content array contains `{"type":"image_url","image_url":{"url":"data:image/jpeg;base64,..."}}` when `ImageDataURL` is set, plain string content when not; header `Authorization: Bearer k`.
  - `TestOpenAICompatible_EmptyKeyIsNotConfigured` — no HTTP call made, `errors.Is(err, ErrNotConfigured)`.
  - `TestOpenAICompatible_StatusErrorHidesBody` — 429 response with body `secret-detail` → `*StatusError{Code:429}`, `err.Error()` does not contain `secret-detail`.
  - `TestWorkersAIRun_PostsToRunPathAndReadsResultResponse` — request path ends `/run/@cf/meta/llama-3.2-11b-vision-instruct`, body has `response_format.type == "json_object"` and the image content part; server returns `{"result":{"response":"{\"a\":1}"},"success":true}` → `Content == "{\"a\":1}"`; a server returning `{"result":{"response":{"a":1}},"success":true}` yields the same content.
  - `TestWorkersAIRun_StatusErrorHidesBody` — 403 with body `secret-detail` → `*StatusError{Code:403}`, message without `secret-detail`.
  - `TestChain_FallsThroughOnRetryable` — first fake returns `StatusError{Code:429}`, second returns `Response{Content:"ok"}` → `"ok"`, `Provider` of the second.
  - `TestChain_StopsOnNonRetryable` — first returns `StatusError{Code:400}` → second never called.
  - `TestExtractJSON` — move the existing cases from `receipts/scanner_test.go`.
- [ ] **Step 2: Run** `go test ./internal/ai/ -v` → FAIL (package missing).
- [ ] **Step 3: Implement** the four files plus `backend/internal/ai/workersrun.go` (test `workersrun_test.go`). Port request/response structs and the empty-content/`finish_reason: length` handling from `receipts/scanner.go`; share the message-to-JSON conversion between the two clients.
- [ ] **Step 4: Run** `go test ./internal/ai/ -v` → PASS.
- [ ] **Step 5: Commit** `feat(ai): add OpenAI-compatible and Workers AI run clients and provider chain`.

---

### Task 3: Receipt scanner on the AI chain

**Files:**
- Modify: `backend/internal/receipts/scanner.go`, `backend/internal/receipts/scanner_test.go`, `backend/cmd/api/main.go`

**Interfaces:**
- Consumes: `ai.Chat`, `ai.ExtractJSON` (Task 2).
- Produces: `func NewAIScanner(chat ai.Chat) *AIScanner` implementing the existing `receipts.Scanner`. `OpenAIScanner` is removed. `maxCompletionTokens` (6000) and `extractionTemperature` stay unchanged.
- **Amended after Task 0 Step 1** (vision models never applied the ×100 rule: 0/3; whole rupiah 2/2): `receiptSystemPrompt` asks for `total_idr` and line items' `amount_idr` as whole rupiah exactly as printed (Indonesian `.` is a thousands separator), and drops the "always times 100" wording. `toDraft` multiplies by 100 into `TotalMinor`/line `AmountMinor` (the `Draft` type and API response are unchanged). `toDraft` also normalizes: `occurred_at` = first 10 chars, kept only if it parses as `2006-01-02`, else empty; merchant trimmed of a leading `Toko :`/`Toko:` label (case-insensitive) and surrounding spaces.
- Produces in `main.go`: `workersVision := ai.NewWorkersAIRun("workers-ai", visionBase, cfg.WorkersAIAPIToken, cfg.WorkersAIVisionModel, nil)`, `workersText := ai.NewOpenAICompatible("workers-ai", "https://api.cloudflare.com/client/v4/accounts/"+cfg.WorkersAIAccountID+"/ai/v1", cfg.WorkersAIAPIToken, cfg.WorkersAITextModel, nil)`, `visionChain := ai.NewChain(workersVision, gemini)` and `textChain := ai.NewChain(workersText, gemini)`; `gemini` is `ai.NewOpenAICompatible("gemini", cfg.AIEndpoint, cfg.AIAPIKey, cfg.AIModel, nil)`. When `cfg.WorkersAIAccountID` is empty, skip the Workers providers (chain = gemini only).

- [ ] **Step 1: Update tests** in `scanner_test.go` to drive `NewAIScanner` through a fake `ai.Chat` returning canned content. Keep every existing extraction assertion; update canned JSON to the `total_idr`/`amount_idr` fields. Keep `TestScan_IDRTotalIsMinorUnits` under its current name (canned `"total_idr": 35000` → `TotalMinor 3500000`). Add `TestAIScanner_SendsImageAsDataURL` (fake records `ImageDataURL` prefix `data:image/jpeg;base64,`), `TestToDraft_DateTruncatedAndValidated` (`"2026-10-13 14:05"` → `2026-10-13`; `"13/10/2026"` → empty) and `TestToDraft_StripsTokoLabel` (`"Toko : Warung Sari"` → `Warung Sari`).
- [ ] **Step 2: Run** `go test ./internal/receipts/ -v` → FAIL.
- [ ] **Step 3: Implement** `AIScanner.Scan` with one `Request{Messages: system + user(text, image), MaxTokens: maxCompletionTokens, Temperature: extractionTemperature}`.
- [ ] **Step 4: Wire** both chains in `main.go`; the existing `receipts.NewService` gets `receipts.NewAIScanner(visionChain)`.
- [ ] **Step 5: Run** `go test ./... && go vet ./...` → PASS.
- [ ] **Step 6: Live check** with real keys: `POST /receipts/scan` with the Task 0 receipt returns the same draft as before.
- [ ] **Step 7: Commit** `refactor(receipts): scan through the AI provider chain`.

---

### Task 4: Migration 0007

**Files:**
- Create: `backend/migrations/0007_whatsapp.up.sql`, `backend/migrations/0007_whatsapp.down.sql`

Tables exactly as spec §7.2, with these resolutions:
- `whatsapp_links`: `status TEXT NOT NULL CHECK (status IN ('pending','active','deactivated'))`; unique partial index on `phone_e164 WHERE status IN ('pending','active')`; `verify_code_hash TEXT`, `verify_expires_at TIMESTAMPTZ`, `verify_attempts INT NOT NULL DEFAULT 0`; `default_account_id UUID NOT NULL REFERENCES accounts(id) ON DELETE CASCADE`.
- `whatsapp_inbound`: index `(status, received_at)` and `(from_phone, status)`; `media_ref TEXT` holds the Meta media id; add `media_url TEXT` and `caption TEXT`.
- `whatsapp_sessions`: `link_id UUID PRIMARY KEY REFERENCES whatsapp_links(id) ON DELETE CASCADE`, `history JSONB NOT NULL DEFAULT '[]'`, `pending JSONB`, `last_tx_ids JSONB NOT NULL DEFAULT '[]'` (one message may post up to 5; replaces the spec's single `last_tx_id`), `last_tx_at TIMESTAMPTZ`, `updated_at`, `expires_at`.
- `whatsapp_unregistered_replies(phone_e164 TEXT PRIMARY KEY, last_replied_at TIMESTAMPTZ NOT NULL)` for the once-per-24 h rule.
- `ai_usage(id, user_id UUID REFERENCES users ON DELETE CASCADE, channel TEXT CHECK (channel IN ('app','whatsapp')), kind TEXT CHECK (kind IN ('text','photo')), provider TEXT, status TEXT CHECK (status IN ('ok','failed')), created_at)`, index `(user_id, channel, kind, created_at)`.
- `receipt_photos`: as spec, but `transaction_id UUID UNIQUE REFERENCES transactions(id) ON DELETE CASCADE` (deleting a transaction deletes its photo row).
- `receipt_object_tombstones(object_key TEXT PRIMARY KEY, created_at)` plus an `AFTER DELETE ON receipt_photos FOR EACH ROW` trigger inserting `OLD.object_key` (`ON CONFLICT DO NOTHING`). Any path that removes a photo row — transaction delete, workspace/account cascade, orphan sweep — leaves a tombstone for the sweep to delete the R2 object.
- `transactions`: `ADD COLUMN source TEXT NOT NULL DEFAULT 'app' CHECK (source IN ('app','whatsapp'))`. No `receipt_photo_id` column; the link is `receipt_photos.transaction_id`.
- Down migration drops all of the above in reverse order, plus the column and trigger function.

- [ ] **Step 1: Write both files.**
- [ ] **Step 2: Verify up** against the compose DB: start the API, check `\d whatsapp_links`, `\d receipt_photos`, the trigger, and `transactions.source`.
- [ ] **Step 3: Verify down then up again** (apply the down SQL with `psql`, re-run the API) → no errors, existing transactions keep `source = 'app'`.
- [ ] **Step 4: Run** `go test ./internal/platform/db/ -v` → PASS (migration discovery).
- [ ] **Step 5: Commit** `feat(db): add WhatsApp, AI usage and receipt photo tables`.

---

### Task 5: `internal/receiptstore` — photos in R2

**Files:**
- Create: `backend/internal/receiptstore/photo.go` (types, errors, `DetectImageType`), `service.go`, `postgres_store.go`, `r2.go`
- Test: `backend/internal/receiptstore/service_test.go`, `photo_test.go`, `memory_store_test.go`

**Interfaces:**
- Produces:
  ```go
  const MaxImageBytes = 5 << 20
  var ErrNotFound, ErrInvalidImage, ErrAlreadyAttached = errors.New(...)...
  type Photo struct { ID, WorkspaceID string; TransactionID *string; ObjectKey, ContentType string; SizeBytes int; Source string; CreatedByUserID string; CreatedAt time.Time }
  type ObjectStore interface {
      Put(ctx context.Context, key string, body []byte, contentType string) error
      Delete(ctx context.Context, key string) error
      PresignGet(ctx context.Context, key string, ttl time.Duration) (string, error)
  }
  type Store interface {
      Create(ctx context.Context, p Photo) (Photo, error)
      Get(ctx context.Context, workspaceID, id string) (Photo, error)          // ErrNotFound if other workspace
      GetByTransaction(ctx context.Context, workspaceID, txID string) (Photo, error)
      Attach(ctx context.Context, workspaceID, photoID, txID string) error   // UPDATE ... WHERE transaction_id IS NULL; 0 rows → ErrAlreadyAttached/ErrNotFound
      DeleteUnattachedBefore(ctx context.Context, before time.Time) (int, error)
      TakeTombstones(ctx context.Context, limit int) ([]string, error)
      DeleteTombstone(ctx context.Context, key string) error
  }
  func DetectImageType(b []byte) (string, error) // http.DetectContentType; only image/jpeg, image/png, image/webp; len > MaxImageBytes → ErrInvalidImage
  func NewService(objects ObjectStore, store Store, now func() time.Time) *Service
  func (s *Service) Save(ctx context.Context, workspaceID, userID, source string, image []byte) (Photo, error) // key "receipts/{workspaceID}/{uuid}"
  func (s *Service) CheckAttachable(ctx context.Context, workspaceID, photoID string) error
  func (s *Service) Attach(ctx context.Context, workspaceID, photoID, txID string) error
  func (s *Service) URLForTransaction(ctx context.Context, workspaceID, txID string) (url string, expiresAt time.Time, err error) // ttl 5 min
  func (s *Service) Sweep(ctx context.Context) (objectsDeleted int, err error) // unattached older than 24h → rows deleted (trigger tombstones) → delete objects for tombstones, then tombstones
  func NewR2ObjectStore(ctx context.Context, accountID, accessKeyID, secretAccessKey, bucket string) (*R2ObjectStore, error) // endpoint https://{accountID}.r2.cloudflarestorage.com, region "auto", path-style
  ```

- [ ] **Step 1: Write failing tests** with an in-memory `Store` and fake `ObjectStore` (the memory store mimics the tombstone trigger on delete):
  `TestDetectImageType` (jpeg/png/webp accepted; gif, text, 5 MiB + 1 rejected) · `TestSave_PutsObjectUnderWorkspacePrefix` · `TestAttach_OtherWorkspaceIsNotFound` · `TestAttach_TwiceIsAlreadyAttached` · `TestURLForTransaction_FiveMinuteTTL` (fake records ttl `5*time.Minute`; no photo → `ErrNotFound`) · `TestSweep_DeletesOldUnattachedAndTombstonedObjects` (photo created 25 h ago and unattached → object deleted; 23 h ago → kept; attached → kept) · `TestSweep_ObjectDeleteFailureKeepsTombstone`.
- [ ] **Step 2: Run** `go test ./internal/receiptstore/ -v` → FAIL.
- [ ] **Step 3: Implement** `photo.go`, `service.go`, `postgres_store.go` (`TakeTombstones` = `SELECT object_key ... ORDER BY created_at LIMIT $1`).
- [ ] **Step 4: Implement** `r2.go`: `go get github.com/aws/aws-sdk-go-v2/config github.com/aws/aws-sdk-go-v2/credentials github.com/aws/aws-sdk-go-v2/service/s3`; `s3.NewPresignClient` for `PresignGet`.
- [ ] **Step 5: Run** `go test ./internal/receiptstore/ -v && go vet ./...` → PASS.
- [ ] **Step 6: Live check** with a test bucket: save → presigned URL downloads the same bytes; after 5 min the URL returns 403.
- [ ] **Step 7: Commit** `feat(receiptstore): store receipt photos in R2`.

---

### Task 6: Ledger — source, attached photo, receipt URL endpoint

**Files:**
- Modify: `backend/internal/ledger/transactions.go`, `service.go`, `postgres_transactions.go`, `handlers.go`, `memory_stores_test.go`, `service_test.go`
- Modify: `backend/internal/server/routes.go`, `routes_test.go`, `backend/cmd/api/main.go`

**Interfaces:**
- Consumes: `receiptstore.Service` (Task 5) through a ledger-side interface.
- Produces:
  ```go
  type Source string // "app" | "whatsapp"; const SourceApp, SourceWhatsApp
  // Transaction gains: Source Source; HasReceipt bool (EXISTS on receipt_photos in list/get queries)
  // CreateTransactionInput gains: Source Source (zero value → SourceApp); ReceiptPhotoID string
  type PhotoAttacher interface {
      CheckAttachable(ctx context.Context, workspaceID, photoID string) error
      Attach(ctx context.Context, workspaceID, photoID, txID string) error
  }
  func NewService(accounts AccountStore, categories CategoryStore, transactions TransactionStore, photos PhotoAttacher) *Service // photos may be nil → ReceiptPhotoID rejected with ErrInvalidReceiptPhoto
  var ErrInvalidReceiptPhoto = errors.New("invalid receipt photo")
  ```
- HTTP: `POST /workspaces/{workspaceId}/transactions` accepts optional `"receiptPhotoId"`; JSON responses gain `"source"` and `"hasReceipt"`.
- New route: `GET /workspaces/{workspaceId}/transactions/{id}/receipt` → `200 {"url": "...", "expiresAt": "RFC3339"}`, `404` if the transaction or its photo is missing. Uses `inWorkspace`.

- [ ] **Step 1: Write failing tests:**
  `TestCreateTransaction_DefaultsSourceToApp` · `TestCreateTransaction_AttachesReceiptPhoto` (fake attacher records `(ws, photo, txID)`) · `TestCreateTransaction_UnattachablePhotoCreatesNothing` (CheckAttachable error → `ErrInvalidReceiptPhoto`, no row) · `TestCreateTransaction_IdempotentReplayDoesNotReattach` (same idempotency key twice → `Attach` called once) · in `routes_test.go`: `TestReceiptURL_NonMemberGets404`, `TestReceiptURL_ReturnsURL`.
- [ ] **Step 2: Run** `go test ./internal/ledger/ ./internal/server/ -v` → FAIL.
- [ ] **Step 3: Implement.** Order in `CreateTransaction`: validate → `CheckAttachable` → create → `Attach` (only when the create was not an idempotent replay).
- [ ] **Step 4: Add** the receipt route handler (in `ledger/handlers.go`, taking a `ReceiptURLs interface{ URLForTransaction(...) }`) and wire `receiptstore.Service` in `main.go` when `cfg.R2Enabled()`; when disabled the route returns 404.
- [ ] **Step 5: Run** `go test ./... && go vet ./...` → PASS; verify `source`/`hasReceipt` SQL against the compose DB.
- [ ] **Step 6: Commit** `feat(ledger): track transaction source and attached receipt photo`.

---

### Task 7: App scan stores the photo

**Files:**
- Modify: `backend/internal/receipts/service.go`, `handlers.go`, `service_test.go`, `backend/cmd/api/main.go`

**Interfaces:**
- Consumes: `receiptstore.Service.Save` (Task 5), workspace membership check `workspaces.Service.RequireMembership`.
- Produces: `POST /receipts/scan` accepts optional form field `workspaceId`. When present and the caller is a member and R2 is enabled, the photo is saved with source `app` and the draft JSON gains `"receiptPhotoId"`. When absent (old app versions) or R2 is disabled, behavior is unchanged and the field is omitted. Storage failure never fails the scan: draft is returned without `receiptPhotoId` and the error is logged.
- `Service.Scan(ctx, userID, workspaceID string, image []byte, mimeType string) (Draft, error)`; `Draft` gains `ReceiptPhotoID string`.

- [ ] **Step 1: Write failing tests:** `TestScan_StoresPhotoWhenWorkspaceGiven` · `TestScan_NoWorkspaceNoPhoto` · `TestScan_NonMemberWorkspaceIs403` · `TestScan_StorageFailureStillReturnsDraft` · usage rows: every scan records an `ai_usage` row `(channel app, kind photo)`; the existing daily limit keeps counting `receipt_scans`.
- [ ] **Step 2: Run** → FAIL. **Step 3: Implement.** **Step 4: Run** `go test ./... && go vet ./...` → PASS.
- [ ] **Step 5: Commit** `feat(receipts): keep scanned receipt photos for the app`.

---

### Task 8: KirimDev client and webhook intake

**Files:**
- Create: `backend/internal/whatsapp/signature.go`, `webhook.go`, `inbound.go` (types + store interface), `postgres_inbound.go`, `kirimdev.go`
- Test: `signature_test.go`, `webhook_test.go`, `kirimdev_test.go`
- Modify: `backend/internal/server/routes.go` (route only when enabled)

**Interfaces:**
- Produces:
  ```go
  func VerifySignature(header string, body []byte, secrets []string, now time.Time) error // "t=..,v1=..[,v1=..]"; HMAC-SHA256 over "{t}.{body}", hex; any secret × any v1 matches (hmac.Equal); |now-t| > 300s → error
  type Kind string // "text" | "image" | "other"
  type InboundMessage struct { ID, WAMID, FromPhone string; Kind Kind; Body, MediaRef, MediaURL, Caption string; ReceivedAt time.Time }
  type InboundStore interface {
      Enqueue(ctx context.Context, m InboundMessage) (inserted bool, err error) // ON CONFLICT (wamid) DO NOTHING
      ClaimNext(ctx context.Context) (InboundMessage, bool, error) // oldest pending whose from_phone has no 'processing' row; FOR UPDATE SKIP LOCKED; sets processing, attempts+1
      MarkDone(ctx context.Context, id string) error               // clears body, media_ref, media_url, caption
      MarkFailed(ctx context.Context, id, reason string, retry bool) error // retry && attempts<3 → pending, else failed + clear content
      RequeueStale(ctx context.Context, olderThan time.Time) (int, error)
      PurgeBefore(ctx context.Context, before time.Time) (int, error)
  }
  func WebhookHandler(store InboundStore, secrets []string, now func() time.Time) http.HandlerFunc
  type KirimdevClient struct{...}
  func NewKirimdevClient(apiKey, phoneNumberID string, hc *http.Client) *KirimdevClient // base https://api.kirimdev.com/v1
  func (c *KirimdevClient) SendText(ctx context.Context, toPhone, body, replyToWAMID string) error // POST /{id}/messages {messaging_product:"whatsapp", to, type:"text", text:{body}, context:{message_id}}
  func (c *KirimdevClient) DownloadMedia(ctx context.Context, wamid string, maxBytes int64) ([]byte, error) // GET /{id}/messages/{wamid}/media, follow 302, stop at maxBytes+1 → error
  ```
- Route: `POST /webhooks/kirimdev` (no JWT, default rate limiter). Body read with `http.MaxBytesReader` 1 MiB, verified before JSON parsing. Non-`message.received` events (header `X-Kirim-Event`) → 200 without enqueue. Bad signature → 401. Enqueue error → 500 (KirimDev retries).
- Payload struct fields per spec §5 and the Task 0 capture: `entry[].changes[].value.messages[]` with `from`, `id`, `type`, `timestamp`, `text.body`, `image.{id,mime_type,caption}`, top-level `kirim.media_url`.

- [ ] **Step 1: Write failing tests:**
  `TestVerifySignature_Valid` · `_WrongSecret` · `_Stale` (t = now−301s) · `_RotationSecondSecretMatches` · `_MalformedHeader` · `TestWebhook_EnqueuesTextAndImage` (fixture JSON from Task 0, phone replaced by `6281200000000`) · `TestWebhook_DuplicateIsOK` (same body twice → 200 both, one row) · `TestWebhook_IgnoresStatusEvents` · `TestWebhook_BadSignature401` · `TestWebhook_OversizeBody413` · `TestKirimdev_SendTextBody` (asserts JSON and `Authorization: Bearer`) · `TestKirimdev_DownloadMediaFollowsRedirectAndCapsSize`.
- [ ] **Step 2: Run** `go test ./internal/whatsapp/ -v` → FAIL.
- [ ] **Step 3: Implement**; `postgres_inbound.go` SQL for `ClaimNext`:
  ```sql
  UPDATE whatsapp_inbound SET status='processing', attempts=attempts+1, processed_at=now()
  WHERE id = (
    SELECT i.id FROM whatsapp_inbound i
    WHERE i.status='pending'
      AND NOT EXISTS (SELECT 1 FROM whatsapp_inbound p WHERE p.from_phone=i.from_phone AND p.status='processing')
    ORDER BY i.received_at FOR UPDATE SKIP LOCKED LIMIT 1)
  RETURNING id, wamid, from_phone, kind, body, media_ref, media_url, caption, received_at
  ```
- [ ] **Step 4: Run** `go test ./... && go vet ./...` → PASS; check `ClaimNext` against the compose DB with two pending rows from one phone (second not claimable while first is processing).
- [ ] **Step 5: Commit** `feat(whatsapp): verify and queue KirimDev webhooks`.

---

### Task 9: Number links, verification and admin page

**Files:**
- Create: `backend/internal/whatsapp/phone.go`, `links.go`, `postgres_links.go`
- Create: `backend/internal/admin/whatsapp.go` (handlers + template)
- Test: `phone_test.go`, `links_test.go`, `backend/internal/admin/whatsapp_test.go`
- Modify: `backend/internal/server/routes.go`, `backend/cmd/api/main.go`

**Interfaces:**
- Produces:
  ```go
  func NormalizePhone(raw string) (string, error) // strips spaces/dashes/parens; "08…"→"+628…", "628…"→"+628…", "+62…" kept; result must match ^\+[1-9]\d{7,14}$
  type LinkStatus string // pending | active | deactivated
  type Link struct { ID, PhoneE164, UserID, WorkspaceID, DefaultAccountID string; Status LinkStatus; VerifyCodeHash string; VerifyExpiresAt *time.Time; VerifyAttempts int; CreatedAt time.Time }
  type LinkStore interface {
      Create(ctx context.Context, l Link) (Link, error) // unique violation → ErrPhoneTaken
      FindOpenByPhone(ctx context.Context, phone string) (Link, error) // pending|active, else ErrNotFound
      Get(ctx context.Context, id string) (Link, error)
      List(ctx context.Context) ([]Link, error)
      Update(ctx context.Context, l Link) error
  }
  type LinkService struct{...}
  func NewLinkService(links LinkStore, users UserLookup, members MembershipChecker, accounts AccountLookup, mailer mail.Mailer, now func() time.Time) *LinkService
  func (s *LinkService) Register(ctx context.Context, rawPhone, userEmail, workspaceID, defaultAccountID string) (Link, error) // validates membership + account in workspace and not archived; status pending; emails code
  func (s *LinkService) ResendCode(ctx context.Context, linkID string) error
  func (s *LinkService) Deactivate(ctx context.Context, linkID string) error
  func (s *LinkService) Verify(ctx context.Context, phone, code string) (Link, error) // ErrCodeInvalid, ErrCodeExpired, ErrCodeLocked
  ```
  Small interfaces (`UserLookup{GetByEmail, GetByID}`, `MembershipChecker{RequireMembership}`, `AccountLookup{GetAccount}`) are declared in `links.go` and satisfied by the existing `users.Store`, `workspaces.Service` and `ledger.Service`.
- Code: 6 digits from `crypto/rand` (uniform 000000–999999), stored as hex SHA-256, compared with `subtle.ConstantTimeCompare`, expiry 24 h, attempts ≥ 5 → locked until `ResendCode`.
- Email (exact copy): subject `Kode verifikasi WhatsApp Cashflow`; body `Halo {DisplayName}, nomor {PhoneE164} akan dihubungkan ke akun Cashflow Anda. Kirim pesan berikut dari WhatsApp nomor tersebut ke nomor Cashflow: DAFTAR {code}. Kode berlaku 24 jam. Abaikan email ini jika Anda tidak memintanya.`
- Admin routes (behind existing `requireAdmin`): `GET /admin/whatsapp` (HTML list + form), `POST /admin/whatsapp/links`, `POST /admin/whatsapp/links/{id}/resend`, `POST /admin/whatsapp/links/{id}/deactivate`. The admin form loads workspaces for an email through `workspaces.Service.ListWorkspacesForUser` and accounts through `ledger.Service.ListAccounts`. The page also shows stats from `ai_usage` for the last 14 days: WhatsApp messages per day, provider mix (`workers-ai-text`, `workers-ai-vision`, `gemini`) and failure count (the table fills from Task 13 on; empty until then). Responses never include the code or its hash. HTML forms carry a CSRF token (double-submit cookie) because basic-auth credentials are sent automatically by the browser.

- [ ] **Step 1: Write failing tests:**
  `TestNormalizePhone` table: `"+62 812-3456-7890"`, `"0812 3456 7890"`, `"6281234567890"` → `"+6281234567890"`; `"12345"`, `""`, `"+0812"` → error ·
  `TestRegister_RejectsNonMemberWorkspace` · `_RejectsAccountFromOtherWorkspace` · `_RejectsArchivedAccount` · `_RejectsTakenPhone` · `_EmailsCodeToAccountEmail` (fake mailer: `To` is the user's email, body contains `DAFTAR ` + 6 digits; returned `Link` has no plaintext code) ·
  `TestVerify_CorrectCodeActivates` · `_WrongCodeIncrementsAttempts` · `_FifthWrongLocks` · `_ExpiredRejected` · `_ResendResetsAttemptsAndInvalidatesOldCode` ·
  `TestAdminWhatsApp_RequiresCSRFToken` · `TestAdminWhatsApp_ResponseNeverContainsCode`.
- [ ] **Step 2: Run** → FAIL. **Step 3: Implement.** **Step 4: Run** `go test ./... && go vet ./...` → PASS.
- [ ] **Step 5: Commit** `feat(whatsapp): admin-registered number links with emailed verification`.

---

### Task 10: Parsing and validation helpers (pure functions)

**Files:**
- Create: `backend/internal/whatsapp/amount.go`, `dates.go`, `match.go`
- Test: `amount_test.go`, `dates_test.go`, `match_test.go`

**Interfaces:**
- Produces:
  ```go
  func AmountsInText(text string) []int64 // every IDR amount written in the text, in minor units
  func AmountStated(text string, amountMinor int64) bool // amountMinor ∈ AmountsInText(text)
  var Jakarta *time.Location
  func Today(now time.Time) time.Time // midnight of now in Jakarta
  func ValidateOccurredOn(isoDate string, now time.Time) (time.Time, error) // "" → Today(now); future → ErrDateInFuture; older than 366 days → ErrDateTooOld; bad format → ErrDateInvalid; result is the date at 12:00 Jakarta
  func MatchCategory(name string, kind ledger.Direction, cats []ledger.Category) (ledger.Category, bool) // case-insensitive, trimmed, active only, kind must match; fallback seeded "Other Expense"/"Other Income" (active) when name unknown; false if no fallback
  func MatchAccount(name string, accounts []ledger.AccountBalance, defaultID string) (ledger.AccountBalance, bool) // case-insensitive exact or unique prefix; "" → default; archived skipped
  const MaxAmountMinor int64 = 100_000_000_000
  ```
- Amount grammar (`AmountsInText`): optional `rp`/`idr` prefix; number with `.`/`,` grouping or one decimal separator; optional suffix `rb|ribu|k` (×1.000), `jt|juta` (×1.000.000). Rules: `2.000`/`2,000` = 2000; `54.500,00` = 54500; `1,5jt`/`1.5 juta` = 1500000; a bare number < 100 with no suffix is ignored (avoids "2 gelas"). Words ("dua ribu") are not parsed.

- [ ] **Step 1: Write failing tests:**
  `TestAmountsInText` table (minor units): `"beli es 2000"`→`[200000]`; `"2.000"`, `"Rp2.000"`, `"2rb"`, `"2 ribu"`, `"2k"` → `[200000]`; `"1,5jt"`, `"1.5 juta"` → `[150000000]`; `"54.500,00"` → `[5450000]`; `"makan 35rb dan parkir 5000"` → `[3500000, 500000]`; `"beli 2 gelas"` → `[]`; `"dua ribu"` → `[]` ·
  `TestValidateOccurredOn` with `now = 2026-12-03T17:30:00Z`: `""` → 2026-12-04; `"2026-12-03"` ok; `"2026-12-05"` → `ErrDateInFuture`; `"2025-12-02"` → `ErrDateTooOld`; `"30/11/2026"` → `ErrDateInvalid` · `TestToday_AroundMidnightUTC` (2026-12-03T17:30Z → 2026-12-04) ·
  `TestMatchCategory`: `"makanan"` unknown → `Other Expense`; `"food & drinks"` → `Food & Drinks`; income name asked as expense → fallback; fallback archived → `false` ·
  `TestMatchAccount`: `"bca"` → BCA; `""` → default; ambiguous prefix `"b"` with BCA + BRI → default; archived skipped.
- [ ] **Step 2: Run** → FAIL. **Step 3: Implement.** **Step 4: Run** `go test ./internal/whatsapp/ -run 'Amount|Occurred|Today|Match' -v` → PASS.
- [ ] **Step 5: Commit** `feat(whatsapp): amount, date and category/account resolution`.

---

### Task 11: Conversation engine (text)

**Files:**
- Create: `backend/internal/whatsapp/session.go`, `postgres_session.go`, `intent.go` (prompt + parsing), `engine.go`, `replies.go`
- Test: `engine_test.go`, `intent_test.go`, `memory_test.go` (in-memory session store + fakes)

**Interfaces:**
- Consumes: `ai.Chat` (Task 2), Task 10 helpers, `Link` (Task 9), `ledger` types.
- Produces:
  ```go
  type Turn struct { Role string `json:"role"`; Text string `json:"text"` } // role user|assistant; text truncated to 500 runes
  type DraftItem struct { Direction ledger.Direction; AmountMinor int64; OccurredOn string; Category, Account, Note string; ReceiptPhotoID string }
  type Pending struct { Items []DraftItem; Missing []string; NeedsConfirm bool; FromPhoto bool; SourceWAMID string }
  type Session struct { LinkID string; History []Turn; Pending *Pending; LastTxIDs []string; LastTxAt *time.Time; ExpiresAt time.Time }
  type SessionStore interface { Load(ctx, linkID string) (Session, error); Save(ctx, s Session) error } // Load of missing row → empty Session
  type Ledger interface {
      ListCategories(ctx, workspaceID string) ([]ledger.Category, error)
      ListAccounts(ctx, workspaceID string) ([]ledger.AccountBalance, error)
      CreateTransaction(ctx, workspaceID, createdByUserID string, in ledger.CreateTransactionInput) (ledger.Transaction, error)
      GetTransaction(ctx, workspaceID, id string) (ledger.Transaction, error)
      DeleteTransaction(ctx, workspaceID, id string) error
  }
  type Engine struct{...}
  func NewEngine(chat ai.Chat, sessions SessionStore, l Ledger, minConfidence float64, now func() time.Time) *Engine
  func (e *Engine) HandleText(ctx context.Context, link Link, displayName string, msg InboundMessage) (reply string, err error)
  func IdempotencyKey(wamid string, index int) string // hex(sha256("wa:"+wamid+":"+index))[:64]
  ```
  `Session.LastTxIDs` maps to `whatsapp_sessions.last_tx_ids` (Task 4).
- AI prompt (intent.go): system prompt states the JSON schema from spec §7.4 **with one change from Task 0: the model returns `amount_idr` (whole rupiah, e.g. "Rp 2.000" → `2000`) instead of `amount_minor`; the backend converts with `amount_idr * 100`** (both models mis-scaled when asked for minor units: 70b scored 3/10 vs 10/10 with whole rupiah). Prompt also carries today's date and weekday in Jakarta (`Jumat, 4 Desember 2026`), the user's display name, the category list (`name (expense|income)`), the account list, the pending draft as JSON (its amounts shown in whole rupiah). History turns go as chat messages. `MaxTokens` 2000, `Temperature` 0.1.
- Decision rules (backend, in this order):
  1. Session expired (`ExpiresAt < now`) → reset history, pending, last tx.
  2. Literal shortcuts before AI, case-insensitive trimmed: `ya|iya|y|ok|oke|simpan` → confirm; `tidak|gak|ga|nggak|jangan` → reject; `batal|undo` → cancel last.
  3. AI call; unparseable JSON or `ai` error → reply `ReplyAIBusy`, no session change except history.
  4. `items` > 5 → keep first 5, mention it.
  5. Per item: direction valid, amount 0 < x ≤ `MaxAmountMinor`, date via `ValidateOccurredOn`, category via `MatchCategory`, account via `MatchAccount`. A missing/invalid field goes to `Missing`.
  6. Auto-post iff not from photo, `Missing` empty, `confidence ≥ minConfidence`, every amount passes `AmountStated(text of this message or the message that answered the amount question)`, and every category resolved without the archived-fallback case. Otherwise `NeedsConfirm` (when complete) or ask for `Missing`.
  7. Posting uses `IdempotencyKey(wamid, i)`, `Source: ledger.SourceWhatsApp`, `Currency: "IDR"`, `CreatedBy: link.UserID`, account fallback `link.DefaultAccountID`.
  8. `confirm` with no pending → `ReplyNothingPending`. `reject` → clear pending, `ReplyDropped`.
  9. `cancel_last`: delete each `LastTxIDs` entry only if `LastTxAt` within 15 min and the transaction's `Source == whatsapp` and `CreatedByUserID == link.UserID`; else `ReplyCannotUndo`.
  10. History appends user text and the reply; keep last 10 turns; `ExpiresAt = now + 30 min`.
- Reply copy (`replies.go`, exact; `{n}` = display name, amounts via a `formatIDR(minor)` → `Rp54.500`, dates `2 Jan 2006` in Indonesian month names):
  - posted: `✅ Tercatat, {n}: {Pengeluaran|Pemasukan} {Category} {amount}, {date}, akun {Account}.` + `\nKetik *batal* dalam 15 menit untuk membatalkan.` (one line per item when several)
  - confirm question: `{n}, saya catat ini ya:\n{lines}\nSimpan? (ya/tidak)`
  - missing amount: model's `reply` if non-empty, else `Berapa totalnya, {n}?`; missing direction: `Ini pengeluaran atau pemasukan, {n}?`; invalid date: `Tanggalnya kapan, {n}? Contoh: kemarin, 30 Nov.`
  - `ReplyNothingPending`: `Tidak ada transaksi yang menunggu konfirmasi, {n}.`
  - `ReplyDropped`: `Oke, tidak jadi dicatat.`
  - `ReplyUndone`: `↩️ Dibatalkan: {lines}`
  - `ReplyCannotUndo`: `Transaksi itu sudah lewat 15 menit. Ubah atau hapus lewat aplikasi ya, {n}.`
  - `ReplyAIBusy`: `Maaf {n}, AI sedang sibuk. Coba lagi sebentar atau catat lewat aplikasi.`
  - smalltalk/unsupported: model's `reply` (trimmed to 1000 runes); empty → `Saya bisa bantu mencatat pengeluaran/pemasukan. Contoh: *beli kopi 25rb kemarin* atau kirim foto struk.`

- [ ] **Step 1: Write failing tests** (fake `ai.Chat` returns scripted JSON; fake ledger; fixed `now = 2026-12-04T03:00:00Z`):
  `TestHandleText_CompleteTextAutoPosts` ("beli es 2000 senin kemarin" → one create: expense, 200000, 2026-11-30, source whatsapp, key = `IdempotencyKey(wamid,0)`; reply starts `✅ Tercatat, Budi:`) ·
  `TestHandleText_MissingAmountAsksThenAnswerPosts` ("saya beli mie tadi" → no create, reply asks total; then "10rb" → create 1000000 for the mie draft) ·
  `TestHandleText_AmountNotInTextNeedsConfirm` (model says 2000000 but text says "dua puluh ribu" → no create, confirm question) ·
  `TestHandleText_LowConfidenceNeedsConfirm` (0.6) ·
  `TestHandleText_YaWithNothingPending` · `TestHandleText_YaAfterExpiryNothingPending` (pending saved 31 min ago) ·
  `TestHandleText_TidakDropsPending` ·
  `TestHandleText_BatalWithin15Min` / `_BatalAfter15Min` / `_BatalOnlyOwnWhatsAppTransactions` ·
  `TestHandleText_MultipleItems` ("makan 35rb dan parkir 5000" → 2 creates, keys index 0 and 1) · `TestHandleText_SixItemsKeepsFive` ·
  `TestHandleText_FutureDateAsksDate` · `TestHandleText_AmountOverCapRejected` ·
  `TestHandleText_AIErrorRepliesBusy` · `TestHandleText_HistoryKeepsLastTen` ·
  `TestHandleText_DuplicateWAMIDDoesNotDoublePost` (fake ledger enforces idempotency key; same message twice → one transaction) ·
  `TestIntentPrompt_ContainsJakartaDateAndCategories` (`Jumat, 4 Desember 2026`).
- [ ] **Step 2: Run** `go test ./internal/whatsapp/ -run 'HandleText|IntentPrompt' -v` → FAIL.
- [ ] **Step 3: Implement** `session.go`, `intent.go`, `replies.go`, `engine.go`, `postgres_session.go`.
- [ ] **Step 4: Run** `go test ./... && go vet ./...` → PASS.
- [ ] **Step 5: Live check:** run Task 0 Step 2's 10 sentences through `HandleText` against the real text chain in a throwaway test binary; all 10 produce the expected action.
- [ ] **Step 6: Commit** `feat(whatsapp): conversation engine for text messages`.

---

### Task 12: Receipt photo over WhatsApp

**Files:**
- Modify: `backend/internal/whatsapp/engine.go`, `replies.go`, `engine_test.go`

**Interfaces:**
- Consumes: `receipts.Scanner` (Task 3), `receiptstore.Service.Save`/`Attach` (Task 5), `KirimdevClient.DownloadMedia` (Task 8).
- Produces: `func (e *Engine) HandleImage(ctx context.Context, link Link, displayName string, msg InboundMessage) (reply string, err error)`. `NewEngine` gains `scanner receipts.Scanner, photos PhotoSaver, media MediaDownloader` (interfaces declared in `engine.go`).
- Flow per spec §7.5: download (`receiptstore.MaxImageBytes`, retry up to 3× with 3 s gaps on not-ready) → `DetectImageType` → `Save(source "whatsapp")` → `Scan` → pending draft with `FromPhoto = true`, `NeedsConfirm = true`, `ReceiptPhotoID` set, direction expense, category from `CategoryGuess` via `MatchCategory`, date from draft (or today), default account; non-empty caption is sent through the text intent as extra context (it may set account/category/direction, never amount).
- On confirm, posting passes `ReceiptPhotoID` in `CreateTransactionInput`.
- Copy: confirm question as Task 11 with first line `Struk *{Merchant}* terbaca:`; failure: `Struknya kurang terbaca, {n}. Ketik saja, misal: *beli kopi 54500 kemarin*.`; bad file: `Kirim foto struk (JPG/PNG) ya, {n}.`; storage down: `Maaf {n}, foto belum bisa diproses. Coba lagi sebentar.`
- Unconfirmed photos are removed by `receiptstore.Service.Sweep` after 24 h; no extra cleanup here.

- [ ] **Step 1: Write failing tests:** `TestHandleImage_AlwaysAsksConfirm` (confidence 0.99 still no create) · `TestHandleImage_YaPostsWithPhotoAttached` · `TestHandleImage_ScanFailureRepliesUnreadable` · `TestHandleImage_NotAnImage` · `TestHandleImage_CaptionSetsAccount` ("pakai BCA") · `TestHandleImage_CaptionCannotChangeAmount`.
- [ ] **Step 2: Run** → FAIL. **Step 3: Implement.** **Step 4: Run** `go test ./... && go vet ./...` → PASS.
- [ ] **Step 5: Commit** `feat(whatsapp): receipt photos with confirmation`.

---

### Task 13: Worker, limits and wiring

**Files:**
- Create: `backend/internal/whatsapp/worker.go`, `limits.go`, `postgres_limits.go`
- Test: `worker_test.go`
- Modify: `backend/cmd/api/main.go`, `backend/internal/server/routes.go`

**Interfaces:**
- Consumes: everything from Tasks 8–12.
- Produces:
  ```go
  type Sender interface { SendText(ctx context.Context, toPhone, body, replyToWAMID string) error }
  type UsageStore interface {
      Count(ctx context.Context, userID, channel, kind string, since time.Time) (int, error)
      Record(ctx context.Context, userID, channel, kind, provider, status string) error
      ShouldReplyUnregistered(ctx context.Context, phone string, now time.Time) (bool, error) // upsert; true at most once per 24h
  }
  type Worker struct{...}
  func NewWorker(inbound InboundStore, links *LinkService, users UserLookup, engine *Engine, sender Sender, usage UsageStore, textLimit, photoLimit int, now func() time.Time) *Worker
  func (w *Worker) Run(ctx context.Context) // loop: ClaimNext; idle → sleep 1s; every minute RequeueStale(now-5m); every hour PurgeBefore(now-30d); returns on ctx.Done
  func (w *Worker) ProcessOne(ctx context.Context, m InboundMessage) error
  ```
- `ProcessOne` order (spec §7.3): normalize phone → `FindOpenByPhone`: none/deactivated → `ShouldReplyUnregistered` ? send `Nomor ini belum terdaftar di Cashflow. Hubungi admin.` : nothing; pending → `DAFTAR <6 digits>` regex `^(?i)daftar\s+(\d{6})$` → `Verify` → `Halo {n}, nomor ini sudah terhubung ke Cashflow. Coba kirim: *beli kopi 25rb*`; wrong → `Kode salah. Sisa percobaan: {5-attempts}.`; expired/locked → `Kode tidak berlaku. Minta admin mengirim ulang kode.`; any other text → `Selesaikan verifikasi: kirim DAFTAR <kode> dari email Anda.`; active → daily limit (`whatsapp`/`text` or `photo` since `Today(now)`) → over: `Batas harian tercapai, {n}. Lanjut besok atau catat lewat aplikasi.` → route by kind (`other` → `Saat ini saya hanya bisa membaca teks dan foto struk.`) → record usage → send reply with `replyToWAMID = m.WAMID` → `MarkDone`.
- Send failure: retry up to 3× (1s, 2s, 4s) inside `ProcessOne`; still failing → `MarkFailed(retry=false)` (engine already ran; never re-run AI). Engine/AI error → `MarkFailed(retry=true)`.
- `main.go`: when `cfg.WhatsAppEnabled()`, build stores/services, register `POST /webhooks/kirimdev`, start one `Worker.Run(ctx)` goroutine and a ticker goroutine calling `receiptstore.Service.Sweep` every 10 minutes (when R2 enabled); both stop on the existing shutdown context before `srv.Shutdown`.

- [ ] **Step 1: Write failing tests** (fakes for every dependency):
  `TestProcessOne_UnregisteredRepliesOncePer24h` (two messages 1 h apart → one send; 25 h → second send; no AI call) ·
  `TestProcessOne_PendingOnlyAcceptsDaftar` · `TestProcessOne_DaftarActivates` · `TestProcessOne_WrongCodeShowsRemaining` ·
  `TestProcessOne_DailyTextLimit` (50 recorded → 51st gets limit reply, engine not called) ·
  `TestProcessOne_VoiceNoteGetsHelp` ·
  `TestProcessOne_SendFailureDoesNotRerunEngine` ·
  `TestWorker_SamePhoneProcessedInOrder` (fake inbound store implementing the ClaimNext rule: "beli mie" and "10rb" from one phone → engine sees them in order; the second is not claimed while the first is processing) ·
  `TestWorker_StopsOnContextCancel`.
- [ ] **Step 2: Run** → FAIL. **Step 3: Implement.** **Step 4: Run** `go test ./... && go vet ./...` → PASS.
- [ ] **Step 5: End-to-end on the live KirimDev number** (staging deploy or local tunnel): register your own number in `/admin/whatsapp`, receive the email, send `DAFTAR <kode>`, then run the 10 sentences from Task 0 and one receipt photo. Check each reply and the resulting rows (`source = 'whatsapp'`, photo attached after "ya"). Send the same message twice quickly and confirm one transaction.
- [ ] **Step 6: Commit** `feat(whatsapp): background worker, limits and wiring`.

---

### Task 14: Mobile — view receipt, WhatsApp label, scan attaches photo

Start after the owner's Android restructure (spec §7.10) is merged; use whatever package layout it produces.

**Files:**
- Modify: `mobile/lib/features/ledger/data/ledger_models.dart` (`source`, `hasReceipt`), `ledger_api.dart` (`getReceiptUrl(workspaceId, txId) → Future<ReceiptUrl>`; create sends `receiptPhotoId`), `mobile/lib/features/receipts/data/receipts_api.dart` (send `workspaceId`), `receipt_draft.dart` (`receiptPhotoId`), `mobile/lib/features/ledger/presentation/transactions_page.dart` (tap → detail sheet), `transaction_form_page.dart` (pass `receiptPhotoId` on save)
- Create: `mobile/lib/features/ledger/presentation/receipt_viewer_page.dart` (full-screen `InteractiveViewer` + `Image.network`, error view with retry that re-fetches a fresh URL)
- Test: `mobile/test/` widget tests for the detail sheet and model parsing

- [ ] **Step 1: Write failing tests:** `ledger_models` parses `source`/`hasReceipt` (missing fields → `app`/`false` for older servers); detail sheet shows "Lihat struk" only when `hasReceipt`; shows "via WhatsApp" when `source == whatsapp`.
- [ ] **Step 2: Run** `cd mobile && flutter test` → FAIL. **Step 3: Implement.** **Step 4: Run** `flutter test && flutter analyze` → PASS.
- [ ] **Step 5: Manual check** on a device: scan → save → open the transaction → "Lihat struk" shows the photo; a WhatsApp-created transaction shows the label and its photo.
- [ ] **Step 6: Commit** `feat(mobile): view receipt photos and WhatsApp-sourced transactions`.

---

### Task 15: Documentation

**Files:**
- Modify: `docs/adr/0002-ai-receipt-scanning.md` (status note + amended "Photo retention" and "never auto-post" for WhatsApp policy C, linking ADR 0003)
- Create: `docs/adr/0003-whatsapp-channel.md` (context, decision A/C, provider chain and the account-wide Workers AI quota, Task 0 findings, verification, retention numbers)
- Modify: `docs/privacy-policy.md` (receipt photos stored in Cloudflare R2 until the transaction/account is deleted, unconfirmed photos deleted within 24 h; WhatsApp messages processed via KirimDev/Meta; chat text kept ~30 minutes, message metadata 30 days; Cloudflare Workers AI and Google Gemini as AI processors)
- Modify: `backend/README.md`, `env.example` (already in Task 1), `docs/ops/*` (webhook URL, KirimDev subscription and secret rotation steps, R2 bucket creation as private, sweep job)
- Modify: `docs/store-listing.md` (Data safety: photos collected and stored, deletable)

- [ ] **Step 1: Write the docs.**
- [ ] **Step 2: Check** every number in the docs against Global Constraints.
- [ ] **Step 3: Commit** `docs: WhatsApp channel ADR, photo retention and privacy policy`.
