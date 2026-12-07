# Catetin — backend (Go)

## Layout

```
cmd/api/            entrypoint: loads config, connects Postgres, migrates, serves
internal/config/    env-based configuration + validation
internal/server/    router, middleware (recovery/logging/request-id), health/ready
internal/platform/db/  Postgres pool + dependency-free migration runner
internal/users/     User record + Postgres store (email normalization; no auth logic)
internal/auth/       Registration/login/refresh/logout, bcrypt hashing, JWT access
                      tokens, hashed+rotated opaque refresh tokens, RequireAuth middleware
internal/ledger/     Accounts, categories, transactions: CRUD + ownership rules,
                      running balance, category-kind/direction matching, soft-delete
internal/receipts/   AI receipt scanning: chat-completions call -> draft (never
                      saves a transaction itself), per-user daily rate limit
internal/ai/         Provider chain (Workers AI text/vision, Gemini fallback)
internal/whatsapp/   KirimDev webhook, inbound queue, conversation engine, worker,
                      limits, number links (feature off without KIRIMDEV_API_KEY)
internal/receiptstore/ Receipt photos in private Cloudflare R2 + sweep
internal/reports/    Read-only aggregates over the ledger: monthly summary,
                      category breakdown, month-over-month trend
migrations/          *.up.sql applied in filename order; *.down.sql kept for a
                      human to run manually if a rollback is ever needed — the
                      runner does not execute them automatically
```

## Auth (Phase 2; phone signup since migration 0008)

```
POST /auth/signup/start    {phone, displayName, password, email?}
                           -> 201 {signupId, secret, code, waLink, expiresAt}
POST /auth/signup/complete {signupId, secret}
                           -> 202 {status:"pending"} until the number is verified
                           -> 200 {user, accessToken, accessTokenExpiresAt, refreshToken}, exactly once
                           -> 410 expired, 404 unknown signup or wrong secret
POST /auth/login      {identifier, password}          -> 200 same shape (identifier = phone or email;
                                                          legacy {email, password} still accepted)
POST /auth/refresh    {refreshToken}                  -> 200 same shape; rotates the token (the old one stops working)
POST /auth/logout     {refreshToken}, needs Authorization: Bearer <accessToken> -> 204
GET  /auth/me         Authorization: Bearer <accessToken>                      -> 200 {id, phone, email, displayName}
DELETE /auth/me       Authorization: Bearer <accessToken>                      -> 204 (Phase 8: permanently deletes the
                                                                                        account and everything it owns)
POST /auth/password   {currentPassword, newPassword}, needs Bearer             -> 200 same shape as login (a new session)
                                                                                  403 wrong current password
POST /auth/password-reset/start    {phone, newPassword}
                           -> 201 {resetId, secret, code, waLink, expiresAt}
POST /auth/password-reset/complete {resetId, secret}
                           -> 202 pending, 200 new session once, 410 expired, 404 unknown/wrong secret
```

- Access tokens are JWT (HS256, 15 min TTL). Refresh tokens are random opaque
  strings (30 day TTL); only their sha256 hash is stored, and each refresh
  revokes the old one and issues a new one (rotation) — reusing an
  already-rotated token is rejected.
- **Browser app (cookie mode).** A request with the header
  `X-Catetin-Client: web` gets the refresh token in a `__Host-catetin_rt`
  cookie (HttpOnly, Secure, SameSite=Strict, Path=/, 30 days) and **not** in
  the JSON body; this applies to login, signup complete, passkey login and
  refresh. `/auth/refresh` and `/auth/logout` then read the token from that
  cookie and ignore any `refreshToken` in the body, and they read the cookie
  only when the header is present (a second CSRF guard besides SameSite).
  A web refresh without the cookie answers 401; logout clears the cookie.
  Mobile clients send no header and are unaffected (`internal/auth/webcookie.go`).
- `JWT_SIGNING_KEY` may be blank in `ENV=development` (an ephemeral key is
  generated at startup — logged as a warning, tokens won't survive a restart);
  it is **required** otherwise (`config.Load` fails fast if missing).
- The phone number (E.164) is the account's identity. Signup proves it over
  WhatsApp: the app shows `waLink` (`https://wa.me/<SIGNUP_WHATSAPP_NUMBER>?text=DAFTAR+<code>`),
  the user sends that message, and the WhatsApp worker matches the signed
  webhook's sender and code (`internal/signup`). The app polls `complete`
  with the `secret` it alone received. Code valid 10 min, completion window
  30 min, 5 wrong codes lock the request, 3 starts per phone per hour.
  Without `SIGNUP_WHATSAPP_NUMBER`, `start` answers 503. Email is optional
  and unverified; the password stays required.
- Login failures return the same generic error (`invalid phone/email or
  password`), and an unknown identifier still costs one bcrypt comparison,
  so the API can't be used to enumerate registered numbers or emails.
- **Changing the password** (`POST /auth/password`) checks the current one
  and is rate limited like login. A wrong current password answers 403, not
  401, because the clients treat 401 as an expired session and sign out.
  The new hash is stored and every refresh token of the user is revoked in
  one transaction (`users.Store.SetPassword`); the caller gets a fresh
  session, so the device that changed it stays signed in and every other
  device is signed out within one access-token lifetime (15 min).
- **Forgotten password** (migration 0010, `internal/passwordreset`) works
  like signup: `start` takes the number and the new password (hashed at
  once), the user sends `RESET <code>` from that number, and the app's poll
  of `complete` stores the password, revokes every session and signs in.
  Same limits as signup (10 min code, 30 min completion window, 5 wrong
  codes, 3 starts per number per hour, plus the per-IP auth limiter). A row
  is created for any valid number, registered or not, so `start` answers
  the same way and cannot be used to find accounts. The WhatsApp worker
  checks `RESET <code>` for every sender, linked or not, before anything
  else; `DAFTAR <code>` is still only checked for unlinked numbers.
- When the account is created, `internal/auth.Service.afterRegister` (set in
  `cmd/api/main.go`) creates the personal workspace, seeds the 6 default
  categories, creates an IDR account "Kas" and links the signup phone to it
  as an active WhatsApp number — auth never imports ledger directly, keeping
  the dependency one-way.

## Passkeys

```
POST   /auth/passkeys/register/begin    signed in -> 200 {ceremonyId, publicKey}
POST   /auth/passkeys/register/finish   signed in, {ceremonyId, name?, credential} -> 201 {id, name, createdAt}
GET    /auth/passkeys                   signed in -> 200 {passkeys: [{id, name, createdAt, lastUsedAt?}]}
DELETE /auth/passkeys/{id}              signed in, own only -> 204
POST   /auth/passkeys/login/begin       public -> 200 {ceremonyId, publicKey}
POST   /auth/passkeys/login/finish      public, {ceremonyId, credential} -> 200 {user, accessToken, ...}
GET    /.well-known/assetlinks.json     public, only when ANDROID_CERT_SHA256 is set
```

`publicKey` goes to the platform authenticator unchanged (Android Credential
Manager's request JSON, or `navigator.credentials` on the web); `credential`
is its JSON reply. Passkeys are discoverable (resident key and user
verification required), so login names no account: the passkey's user handle
is the account id. A ceremony is single use and lasts 5 minutes; at most 10
passkeys per account; a sign counter that goes backwards is rejected as a
possible clone. Library: `github.com/go-webauthn/webauthn` (needs Go 1.26).
Config: `WEBAUTHN_RP_ID`, `WEBAUTHN_ORIGINS`, `ANDROID_CERT_SHA256` (see
`../env.example`); unset RP ID means every passkey route answers 503.

## Workspace invites (by phone)

```
POST /workspaces/{id}/invites          {phone}  owner only -> 201 {id, workspaceId, phone, expiresAt, createdAt}
GET  /workspaces/invites                         -> 200 {invites: [{id, workspaceId, workspaceName, phone, ...}]}
POST /workspaces/invites/{inviteId}/accept       -> 200 workspace (400 if invalid, expired, used,
                                                    or not addressed to the caller's phone)
```

An invite is addressed to a phone number and waits up to 7 days for whoever
signs in with that number; nothing is sent to the invitee, the app lists it.
Re-inviting the same number extends the open invite instead of adding one.
- `DELETE /auth/me` (Phase 8) deletes the `users` row; every other table
  (`accounts`, `categories`, `transactions`, `refresh_tokens`,
  `receipt_scans`) has an `ON DELETE CASCADE` FK back to it, so one delete
  removes everything the user owns — live-verified via `psql` (see
  `docs/roadmap.md` Phase 8). Irreversible; the client is expected to
  confirm with the user first (the Flutter app's More screen requires
  typing "DELETE").

## Core ledger (Phase 3)

```
POST   /accounts              {name, currency}                       -> 201 account
GET    /accounts                                                       -> 200 [account] (each with balanceMinor)
GET    /accounts/{id}                                                  -> 200 account
PATCH  /accounts/{id}         {name?, archived?}                      -> 200 account
DELETE /accounts/{id}                                                  -> 204, or 409 if any transaction still references it

POST   /categories            {name, kind: "income"|"expense"}        -> 201 category
GET    /categories                                                     -> 200 [category]
PATCH  /categories/{id}       {name?, archived?}                      -> 200 category
DELETE /categories/{id}                                                -> 204, or 409 if any transaction still references it

POST   /transactions          {accountId, categoryId, direction,
                                amountMinor, currency, occurredAt (YYYY-MM-DD), note?} -> 201 transaction
GET    /transactions          ?accountId=&categoryId=&direction=&from=&to=&limit=&offset= -> 200 {items, total, limit, offset}
                              (direction: income | expense, anything else is 400)
GET    /transactions/{id}                                              -> 200 transaction
PATCH  /transactions/{id}     any of the create fields, partial        -> 200 transaction
DELETE /transactions/{id}                                              -> 204 (soft delete; excluded from balance/lists after)
```

All ten routes require `Authorization: Bearer <accessToken>`. Every row is
scoped by the caller's user ID at the query level — asking for another user's
account/category/transaction ID returns 404, never 403 (`docs/business-rules.md`).
Amounts are `amountMinor`, a fixed-point integer in the currency's minor units
(never a float). A transaction's `direction` must match its category's `kind`;
an account or category must not be archived to post a new transaction against
it. Archiving (`{"archived": true}` via PATCH) is how you retire an
account/category that still has history — a hard `DELETE` only succeeds when
nothing references it.

## AI receipt scanning (Phase 4)

```
POST /receipts/scan   multipart/form-data, one "image" file field (JPEG/PNG/WebP, max 8MB)
                       -> 200 {merchant, occurredAt, currency, totalMinor, categoryGuess, lineItems[], confidence}
                       -> 429 daily scan limit reached (RECEIPT_SCAN_DAILY_LIMIT_PER_USER, default 10/user/day)
                       -> 422 the model couldn't read it — fall back to the manual entry form
                       -> 503 AI_API_KEY is not configured on this server
```

This endpoint **never saves a transaction**. It calls an OpenAI-compatible
chat-completions gateway (`internal/receipts.OpenAIScanner`; `AI_ENDPOINT`,
`AI_API_KEY`, `AI_MODEL` — currently **Google Gemini**, model
`gemini-flash-latest`, via Gemini's OpenAI-compatibility layer), asking for a
plain JSON reply (not the API's tool-calling feature — see the ADR for why:
mirrors `TaskManagement.Infrastructure.Ai.ChatAiAssistant` elsewhere in this
workspace, which found prompted JSON more reliable across OpenAI-compatible
providers), and returns a draft for the app to pre-fill into the existing
`POST /transactions` flow (Phase 3) — the user still reviews and presses
Save, exactly like manual entry. The original photo is never persisted on the
server: it is held in memory for one API call and discarded. Only a
metadata-only audit row (user, ok/failed, an error code — never the
extracted content) is kept in `receipt_scans`, solely to enforce the daily
limit and see failure patterns; see `docs/adr/0002-ai-receipt-scanning.md`.

**✅ Live-verified working, 2026-09-13**: registered a real user, posted a
real receipt photo to `/receipts/scan` against the real Gemini API, and got
back the correct merchant, date, currency, total, category guess, and every
line item (confidence 0.98). This is the second provider tried — the
first, Biznet Gio's `openai/gpt-oss-20b`, was live-tested and confirmed to
never process images at all (see the ADR for that transcript). Getting
Gemini working also surfaced two real bugs, both fixed: `max_tokens` was too
low for a reasoning model's hidden "thinking" tokens (1500 → 6000,
`internal/receipts.maxCompletionTokens`), and the server's `WriteTimeout`
(15s) was too short for a real AI round trip and silently killed the
connection (60s now, `internal/server.New`). Full details, including the
exact failed/working request-response pairs, are in
`docs/adr/0002-ai-receipt-scanning.md`.

## WhatsApp channel and receipt photos

Design and decisions: `docs/adr/0003-whatsapp-channel.md`; ops steps:
`docs/ops/production-deployment.md` ("WhatsApp channel").

- `POST /webhooks/kirimdev` (public; HMAC-signed, `X-Kirim-Signature`,
  300 s window; only `message.received`). Queues the message and returns
  2xx; a background worker does the AI and ledger work. Route is not
  registered (404) when `KIRIMDEV_API_KEY` is empty; a partial KirimDev
  config fails startup.
- A number used to sign up is linked automatically (active). For other
  numbers the admin registers them at `/admin/whatsapp` (Basic Auth, user
  found by phone or email); the user activates it by sending `DAFTAR` from
  that number within 24 h.
- A number with no link that sends `DAFTAR <6 digits>` is checked against
  pending app signups before the "not registered" reply.
- `GET /workspaces/{id}/transactions/{id}/receipt` returns a 5-minute
  presigned URL for the stored photo (404 when R2 is not configured or the
  transaction has no photo). `POST /receipts/scan` also stores the photo when
  given a `workspaceId`.
- Config: `KIRIMDEV_*`, `SIGNUP_WHATSAPP_NUMBER`, `WORKERS_AI_*`, `R2_*`, `WA_AUTOPOST_MIN_CONFIDENCE`
  (0.8), `WA_DAILY_TEXT_LIMIT` (50), `WA_DAILY_PHOTO_LIMIT` (10); see
  `../env.example`. All secrets come from env only.
- Photo sweep: in-process, every 10 minutes (`cmd/api/main.go`).
- Clean shutdown needs about 64 s; compose sets `stop_grace_period: 70s`.

## Reports (Phase 5)

```
GET /reports/summary?from=&to=          -> {from, to, incomeMinor, expenseMinor, netMinor, transactionCount}
GET /reports/by-category?from=&to=      -> {categories: [{categoryId, categoryName, kind, totalMinor, transactionCount}]}
GET /reports/monthly-trend?months=N     -> [{month: "YYYY-MM", incomeMinor, expenseMinor, netMinor}, ...]
```

All three require `Authorization: Bearer <accessToken>` and are scoped to the
caller. `from`/`to` are `YYYY-MM-DD`; when both are omitted, `summary` and
`by-category` default to "this month so far" — `to` before `from` is a 400.
`monthly-trend` defaults to the last 6 months (max 24) ending with the
current month and always returns exactly that many points, oldest first,
**including months with no activity** (zeroed, not omitted) so a chart's
x-axis stays continuous. This package reads `internal/ledger`'s tables
directly (`transactions`, `categories`) — it owns no tables and no migration
of its own.

## Broadcasts and Web Push (migration 0009)

Admins write announcements at `/admin/broadcasts` (see the ops doc). Users
read them through these routes:

```
GET  /notifications               -> {notifications: [{id, title, body, imageUrl, ctaLabel, ctaUrl, sentAt, read}], unread}
GET  /notifications/popup         -> the newest unread one, or 204
POST /notifications/{id}/read     -> 204 (404 if the caller cannot see it)
POST /notifications/read-all      -> 204
GET  /broadcast-images/{id}       -> the image of a sent broadcast (public, no token)
GET  /push/web/key                -> {publicKey} (VAPID), or 503 when Web Push is off
POST /push/web/subscriptions      -> 204; body is the browser's PushSubscription JSON
DELETE /push/web/subscriptions    -> 204; body {endpoint}, removes only the caller's own
```

All but the image and the key need `Authorization: Bearer <accessToken>`.

A user sees a broadcast when it is sent, not expired, and either it went
to everyone and was sent after the user signed up, or the user is one of its
recipients. A draft is invisible. The list holds the 50 newest.

Images are re-encoded on upload (JPEG or PNG only, at most 2 MB and 4096 px
a side) and stored in Postgres. The image URL is public on purpose: the
phone's notification shade and `<img>` tags fetch it without a token. Only
images of sent broadcasts are served, under a random UUID.

Web Push (`internal/webpush`) uses only the standard library: RFC 8291
`aes128gcm` encryption and a VAPID (RFC 8292) ES256 token. Push endpoints are
limited to known push services (FCM, Mozilla, Apple, Windows), https on port
443, and redirects are not followed. A subscription the push service reports
as gone (404/410) is deleted. Sending runs in the background with 8 workers;
shutdown waits for it.

Web Push is on only when all three of `VAPID_PUBLIC_KEY`,
`VAPID_PRIVATE_KEY` and `VAPID_SUBJECT` are set; setting only some is a
startup error. Make a key pair with `go run ./cmd/vapidkeys`. The private key
is a secret. Without the keys, broadcasts still appear in the apps; only the
push to closed browsers is skipped.

Android push (FCM) is not built yet: the mobile app shows broadcasts as a
popup and an inbox when it opens.

## Ops & hardening (Phase 7)

```
GET /metrics   -> Prometheus text format: catetin_http_requests_total{method,route,status},
                  catetin_http_request_duration_seconds{method,route}. Not behind auth
                  (standard for infra-scraped endpoints) — exposes only request counts/
                  timings, never user data. "route" collapses UUID path segments to "{id}"
                  so cardinality stays bounded no matter how many rows exist.
```

- **Rate limiting** (`internal/server/ratelimit.go`): a strict per-IP limiter
  (2/min sustained, burst 5) on `POST /auth/signup/start` and `POST /auth/login`
  specifically — the two endpoints credential-stuffing/signup-spam bots
  target — plus a much looser one (10/s, burst 20) across every route as a
  general backstop. In-memory, per-instance; if this ever runs behind more
  than one instance, that state needs to move somewhere shared. Exceeding a
  limit returns 429.
- **Request body size cap**: every request body is capped at 9 MiB
  (`internal/server.maxRequestBodyBytes`) server-wide — comfortably above
  `/receipts/scan`'s own tighter 8 MB image-specific limit, so it never
  interferes with a real upload; it exists purely to bound the JSON
  endpoints, which had no cap at all before this.
- **Backup/restore**: `docs/ops/backup-restore.md` plus `scripts/backup.sh`
  (`pg_dump`, custom format, prunes backups older than 30 days) and
  `scripts/restore.sh` (`pg_restore --clean`, requires typing the target
  database name to confirm). Both have actually been run against the local
  Postgres — see that doc for what was verified, not just written.
- **CI** (`.github/workflows/ci.yml`): on every push/PR, a `backend` job runs
  `go build`/`go vet`/`gofmt -l`/`go test`, and a `mobile` job runs
  `flutter create` (checking it doesn't modify committed source, matching
  `mobile/README.md`'s own manual instruction), `flutter analyze`, and
  `flutter test` on GitHub's runners — the first real compiler check any of
  the Flutter code gets, since none exists in the environment that wrote it.

## Run locally

```bash
cp ../env.example ../.env   # from the repo root; fill in local values
docker compose up --build   # from the repo root: Postgres + this API
```

Or without Docker (needs a Postgres reachable at `DATABASE_URL`):

```bash
go run ./cmd/api
```

## Verify

```bash
go build ./...
go vet ./...
go test ./...
```

All three run clean against Go 1.22 (**101 tests** as of Phase 7) and the
whole stack has been verified end-to-end via `docker compose up --build`
against a real Postgres container: migrations (including `0003_ledger` and
`0004_receipt_scans`), register (seeds 6 default categories) → login →
refresh rotation → logout, then create account → post income + expense
transactions → running balance correct → category-kind mismatch rejected
(400) → archived-account posting rejected (409) → deleting an
account/category still in use rejected (409) → soft-deleting a transaction
removes it from the balance and list → a second user can neither read the
first user's account by ID (404) nor see their categories → `/receipts/scan`
without a token (401), without `AI_API_KEY` configured (503), with an
unsupported content type or missing file (400), **and, with a real
`AI_API_KEY`, a real receipt photo through the real Gemini API returning a
fully correct draft** — a direct `psql` check separately confirmed the audit
table stores only status/error_code, never anything extracted from a receipt
→ posting real income/expense transactions across two months and confirming
`/reports/summary` (both the "this month" default and an explicit range),
`/reports/by-category`, and `/reports/monthly-trend` (including a correctly
zero-filled month with no activity) all match by hand, plus the
invalid-range 400 → hammering `/auth/register` past its burst limit and
confirming both the 429s and the underlying successes show up correctly in
`/metrics` → registering, creating owned rows, calling `DELETE /auth/me`,
and confirming via direct `psql` counts that the user, account, all 6
categories, and the refresh token all went from 1 to 0, with the now-stale
access token getting a clean 404 from `/auth/me` afterward. See "AI receipt
scanning" above for the full story of what it took to get that live AI call
actually working.
`go build ./...` needs network access once (`go mod download`) to fetch
`github.com/jackc/pgx/v5`, `github.com/golang-jwt/jwt/v5`,
`golang.org/x/crypto` (bcrypt), `golang.org/x/time` (rate limiting), and
`github.com/prometheus/client_golang` (`/metrics`).

## Adding a migration

Add `NNNN_description.up.sql` (and, for documentation / manual rollback,
`NNNN_description.down.sql`) to `migrations/`, using the next sequential
4-digit prefix so it sorts and applies after the existing ones. The runner
(`internal/platform/db/migrate.go`) applies any `.up.sql` not yet recorded in
`schema_migrations`, each in its own transaction, on every server startup.
