# WhatsApp + AI ledger entry — design

Date: 2026-12-04. Status: draft, awaiting owner approval.

## 1. Intent

Cashflow today has one way in: the Flutter app. Recording an expense means
opening the app, tapping +, and filling a form (or scanning a receipt, which
pre-fills that form). The owner wants a second way in that is faster than
opening an app: **WhatsApp**. A registered user chats the Cashflow number the
way they would tell a friend — "hari senin kemaren saya beli es 2000", or a
photo of a receipt — and the transaction lands in the same ledger the app
shows. The AI must handle Indonesian casual language, relative dates, and
missing details by asking back, and the conversation must feel natural: a
reply to "berapa harganya?" is understood as the answer to that question.

The Go backend stays the single API for both channels. Cloudflare Workers AI
is the primary AI (free daily allocation); receipt photos are kept in
Cloudflare R2 so the user can view the original receipt later in the app.

## 2. Goals

1. A WhatsApp number registered by an admin can create income/expense
   transactions in its linked workspace by text or by receipt photo.
2. Posting policy **"C"** (owner decision):
   - Clear, complete **text** → recorded immediately; reply confirms with an
     undo hint ("ketik *batal*").
   - **Receipt photo**, or any extraction the AI is unsure about → reply with
     a summary and record only after the user answers "ya".
   - Missing details → the AI asks for exactly what is missing; the user's
     next message continues the same draft.
3. Replies address the user by their account `display_name`.
4. Conversation context per number, so follow-ups ("ya", "50rb", "eh salah,
   kemarin") resolve against the pending draft and recent messages.
5. Relative dates resolved in **Asia/Jakarta (WIB)**: on Friday 2026-12-04,
   "senin kemarin" = 2026-11-30, "hari ini" = 2026-12-04.
6. AI provider chain: Workers AI first; on quota/availability failure fall
   through to the existing Gemini config; if everything fails, reply asking
   the user to try later or use the app.
7. Every receipt photo — from WhatsApp **and** from the app's existing
   `/receipts/scan` — is stored in R2 and viewable from the transaction in
   the app.

## 3. Non-goals (v1)

- Editing an existing transaction over WhatsApp (only *batal* of the one
  just created).
- Voice notes, video, documents, stickers, group chats — reply with a short
  "kirim teks atau foto struk ya" and do nothing else.
- Self-service linking of a WhatsApp number from the app (admin does it).
- Per-user timezones (WIB for everyone).
- Image generation (clarified: "text to image" meant reading receipts).
- WhatsApp templates / outbound messages outside the 24h window: the bot
  only ever replies to an inbound message.

## 4. Anti-goals (would be a failure even if it "works")

- A webhook retry or duplicate delivery records the same transaction twice.
- A message is ever recorded into a ledger the sender is not linked to.
- The AI invents an amount, date or direction the user never gave and it is
  posted without confirmation.
- A receipt photo is reachable by anyone other than members of the
  workspace that owns the transaction.
- Unregistered numbers burn AI quota.

## 5. Constraints and facts found

- **Ownership is per workspace** (`migrations/0005_workspaces.up.sql`): every
  account/category/transaction has `workspace_id`; a user may belong to
  several workspaces. Writes go through
  `ledger.Service.CreateTransaction(ctx, workspaceID, createdByUserID, in)`,
  which already validates direction, amount, currency and postability.
- **Idempotency already exists**: `transactions.idempotency_key` with a
  unique index per workspace (`0006`). The WhatsApp message id (`wamid`) is a
  natural idempotency key.
- **ADR 0002** states AI must never auto-post and receipt photos are never
  persisted. Both are deliberately changed by this design (policy C, R2
  storage) and the ADR must be amended; `docs/privacy-policy.md` (§ "Foto
  struk itu sendiri tidak kami simpan") and the Play Store data-safety form
  must be updated before release.
- **Existing AI path**: `internal/receipts.OpenAIScanner` talks to any
  OpenAI-compatible `/chat/completions` with prompted JSON (no tool calling)
  and defensive JSON extraction. ADR 0002 lessons apply: verify vision
  actually sees the image; budget tokens generously for reasoning models;
  IDR amounts must be in minor units (×100) with a worked example in the
  prompt.
- **Workers AI**: free allocation is 10,000 neurons/day **per account**, not
  per model, so switching between Workers AI models does not extend the free
  quota. Heavier models return 403 (code 5035) on the free plan. Vision via
  `@cf/meta/llama-3.2-11b-vision-instruct` is documented for the native
  binding; image input through the OpenAI-compatible REST endpoint
  (`https://api.cloudflare.com/client/v4/accounts/{account_id}/ai/v1/chat/completions`)
  is **unverified** — see §7 step 0.
- **KirimDev** (WhatsApp Cloud API wrapper):
  - Send: `POST https://api.kirimdev.com/v1/{phone_number_id}/messages`,
    `Authorization: Bearer kdv_live_…`, Meta-compatible body.
  - Receive: webhook subscription for `message.received`; payload is Meta's
    envelope (`entry[0].changes[0].value.messages[0]`: `from`, `id`, `type`,
    `text.body`, `image.{id,mime_type,caption}`), plus `kirim.media_url`
    (may arrive 1–3 s later). Media download:
    `GET /v1/{phone_number_id}/messages/{wamid}/media` → 302.
  - Signature: `X-Kirim-Signature: t=…,v1=…`, HMAC-SHA256 over
    `"{t}.{raw_body}"`, reject if |now−t| > 300 s, multiple `v1` during
    rotation. Retries with backoff for ~24 h on non-2xx/timeout.
  - Free-form replies only within 24 h of the user's last message (always
    true here, since we only reply).
- Backend style (ADR 0001): stdlib `net/http`, `pgx`, hand-written SQL,
  `golang-migrate`, small vertical packages, no ORM, no framework.

## 6. Approaches considered

| | Approach | Trade-off |
|---|---|---|
| **A** ✅ chosen | Everything in the Go backend: webhook, queue, AI chain, R2, replies | One language, one deploy, one DB; ledger + ownership rules written once. Risk: Workers AI vision over REST unverified. |
| B | Cloudflare Worker in front (native `env.AI` + R2 bindings), calls Go to insert | Vision guaranteed, no AI/R2 keys on VPS; but two codebases, conversation state split between Cloudflare and Postgres, app scan logic duplicated. |
| C ↩ fallback | A, plus a tiny Worker that only proxies AI calls to `env.AI` | Used **only if** step 0 proves REST vision does not work. Go code is unchanged except the endpoint URL. |

Owner picked **A with C as fallback**: business rules stay in one place,
and B's split context works against the "natural conversation" requirement.

## 7. Design

### Step 0 — spike (throwaway, before any feature code)

Send a real receipt photo through the Workers AI REST OpenAI-compatible
endpoint with an `image_url` content part (vision model above), and the same
via plain text to the text model. Pass = merchant/total/date read correctly
and `prompt_tokens` large enough to prove the image arrived (ADR 0002 lesson
2). The owner's KirimDev number is already active, so step 0 also
subscribes a temporary webhook and captures one real text and one real
image delivery (headers + body, stored only in the spike, not committed if
it contains personal data) to fix the payload structs and confirm whether
`kirim.media_url` arrives on the same delivery. Fail on vision → build the C proxy Worker (one route, bearer-token protected,
forwards to `env.AI.run`). Record the result in the new ADR.

### 7.1 Components (new/changed packages)

```
internal/ai          NEW  provider chain for chat + vision (OpenAI-compatible)
internal/whatsapp    NEW  webhook, signature check, inbound queue, worker,
                          conversation engine, KirimDev client, links store
internal/receiptstore NEW R2 photo storage + presigned URLs
internal/receipts    CHG  Scanner uses internal/ai; scan stores photo, returns photo id
internal/ledger      CHG  transactions gain source + receipt_photo_id; delete removes photo
internal/admin       CHG  page + API to register/deactivate WhatsApp links
internal/config      CHG  new env keys (§7.9)
internal/server      CHG  routes
mobile/              CHG  "Lihat struk" on a transaction; scan attaches photo id
docs/                CHG  ADR 0002 amendment, new ADR 0003, privacy policy
```

### 7.2 Data model (migration `0007_whatsapp.up.sql` + down)

Note: `0006_transaction_idempotency` exists in the working tree but is not
committed yet; it must land first, and this migration numbers after it.

- `whatsapp_links` — admin-managed registration.
  `id, phone_e164 UNIQUE, user_id → users ON DELETE CASCADE,
  workspace_id → workspaces ON DELETE CASCADE, default_account_id → accounts,
  status (pending|active|deactivated), verify_code_hash, verify_expires_at,
  verify_attempts, created_at, activated_at, deactivated_at`.
  Invariant (checked on create): `user_id` is a member of `workspace_id`;
  `default_account_id` belongs to that workspace and is not archived.
- `whatsapp_inbound` — durable queue + dedupe.
  `id, wamid UNIQUE, from_phone, kind (text|image|other), body,
  media_ref, status (pending|processing|done|failed), attempts, last_error,
  received_at, processed_at`. Raw payload is **not** stored (privacy);
  only the fields above. `body` and `media_ref` are cleared when the row
  reaches `done`/`failed`; the row itself (metadata only) is purged after
  30 days by the sweep job.
- `whatsapp_sessions` — conversation context, one row per linked number.
  `link_id PK, history JSONB` (last 10 turns, role+text, truncated),
  `pending JSONB` (draft awaiting completion/confirmation, or null),
  `last_tx_id` (for *batal*), `last_tx_at`, `updated_at`, `expires_at`
  (now + 30 min on every message; expired → history and pending cleared).
  Chat text therefore lives at most ~30 minutes after the last message;
  the privacy policy states this.
- `receipt_photos` — `id, workspace_id → workspaces ON DELETE CASCADE,
  transaction_id → transactions ON DELETE SET NULL, object_key, content_type,
  size_bytes, source (app|whatsapp), created_by_user_id, created_at`.
- `transactions` add `source TEXT NOT NULL DEFAULT 'app'
  CHECK (source IN ('app','whatsapp'))`, `receipt_photo_id UUID NULL`.
- `whatsapp_ai_usage` or reuse of `receipt_scans`-style audit row per AI
  call (`user_id, channel, kind, provider, status, created_at`) — metadata
  only, for per-user daily limits and admin stats.

### 7.3 Inbound flow

1. `POST /webhooks/kirimdev` (public, no JWT):
   read raw body (cap 1 MiB) → verify `X-Kirim-Signature` (constant-time,
   any `v1` matches, 300 s window) → 401 on failure.
   Ignore events other than `message.received` (200).
   Parse to a typed struct; for each message insert into `whatsapp_inbound`
   with `ON CONFLICT (wamid) DO NOTHING` → **200 immediately**. No AI work
   in the request.
2. Worker goroutine(s) started in `cmd/` main: poll `whatsapp_inbound`
   with `SELECT … FOR UPDATE SKIP LOCKED` (pending, attempts < 3), process,
   mark done/failed. Crash-safe: a `processing` row older than 5 min is
   re-queued. Messages from the same phone are processed in `received_at`
   order (one in-flight per phone).
3. Processing a message:
   1. Normalize `from` to E.164; look up `whatsapp_links`.
      - Not found or deactivated → reply at most once per 24 h per number
        with "Nomor ini belum terdaftar di Cashflow. Hubungi admin." and
        stop (no AI call).
      - **pending** → only `DAFTAR <6 digit>` is accepted (parsed by the
        backend, no AI). Correct, unexpired code (constant-time compare of
        hashes) → status `active`, reply "Halo {display_name}, nomor ini
        sudah terhubung ke Cashflow …". Wrong code → attempts+1; after 5
        wrong attempts the code is invalidated and the admin must resend.
        Any other message → "Selesaikan verifikasi: kirim DAFTAR <kode>
        dari email Anda."
   2. Per-user daily AI limit (config, default 50 messages/day text,
      10 photos/day). Over → friendly reply, stop.
   3. Load/refresh session (expire if stale).
   4. Route by kind: text → §7.4; image → §7.5; other → short help reply.
   5. Send reply via KirimDev (`context.message_id` = inbound wamid so the
      reply quotes the message). Send failure → retry with backoff inside
      the attempt budget; never re-run the AI for a send retry.

### 7.4 Text understanding (conversation engine)

One AI call per message, text model, prompted JSON (no tool calling — same
reason as ADR 0002). Prompt includes: today's date and weekday in WIB, the
user's display name, the workspace's active categories (name + kind) and
accounts (name), the pending draft (if any), and the session history.
Model returns:

```json
{
  "intent": "create | answer | confirm | reject | cancel_last | smalltalk | unsupported",
  "items": [{
    "direction": "expense|income|null",
    "amount_minor": 200000,
    "occurred_on": "2026-11-30",
    "category": "Food & Drinks",
    "account": null,
    "note": "es"
  }],
  "missing": ["amount"],
  "confidence": 0.93,
  "reply": "text to send, Indonesian, addressing the user by name"
}
```

The backend — not the model — decides what happens:

- Validate every field as untrusted input: direction enum; `amount_minor`
  integer > 0 and ≤ a sanity cap (config, e.g. Rp 1 miliar); `occurred_on`
  valid date, not in the future, not older than 366 days; category must
  match an existing active category of the right kind (case-insensitive),
  else the seeded fallback of that kind ("Other Expense" / "Other Income");
  if that has been renamed or archived, the item needs "ya" with the
  category asked; account
  must match an active account by name, else the link's default account.
- Merge with `pending` (an `answer` fills only the fields in `missing`).
- **Post immediately** only if: intent is `create`/`answer`, every required
  field present after merge, `confidence ≥ WA_AUTOPOST_MIN_CONFIDENCE`
  (default 0.8), and the item came from text. Otherwise store as `pending`
  and ask (missing fields) or ask for "ya/tidak" (low confidence).
- Required fields and defaults (from the owner's examples: "tambahkan
  pengeluaran hari ini", "saya beli mie tadi" → the bot asks only the
  price):
  - **amount** — must be stated by the user. Guard: before auto-posting,
    the backend checks the amount actually appears in the user's text
    (normalizing "2000", "2.000", "2rb", "2k", "50 ribu", "1,5jt"); if it
    cannot find it, the draft needs "ya" instead of auto-posting.
  - **direction** — inferred from wording ("beli", "bayar" → expense;
    "gaji", "dapat", "terima" → income) counts as given.
  - **date** — defaults to today (WIB) when not mentioned.
  - **category** — always a best guess; fixable later in the app.
  - **account** — named account if mentioned, else the link's default.
- Post = `ledger.Service.CreateTransaction` with `IdempotencyKey =
  hex(sha256("wa:" + wamid + ":" + itemIndex))[:64]` (the existing key rule
  is `^[A-Za-z0-9_-]{8,64}$`, so the raw wamid cannot be used directly),
  `source = 'whatsapp'`,
  `createdByUserID = link.user_id`. Up to 5 items per message.
- `confirm` with a pending complete draft → post it. `reject` → clear it.
- `cancel_last` ("batal") → delete `last_tx_id` **only if** it was created
  by this link via WhatsApp and `last_tx_at` is within 15 minutes; else
  explain it must be changed in the app.
- The reply text sent to the user is built by the backend from templates
  for anything that states a recorded fact (amount, date, category), so the
  confirmation always reflects what was actually stored. The model's
  `reply` is used only for questions/smalltalk.
- Amount display uses the existing `Money` formatting rules (IDR, no
  decimals).

### 7.5 Receipt photo over WhatsApp

1. Download media through the media endpoint
   (`GET /v1/{phone_number_id}/messages/{wamid}/media`, follow the 302),
   retrying for up to ~10 s if not ready. `kirim.media_url` is used only
   when already present on the delivery we stored; we do not rely on a
   later enrichment delivery, since a second delivery with the same wamid
   is dropped by the dedupe. Cap 5 MiB, accept `image/jpeg|png|webp` only (sniff bytes, not
   just the header).
2. Store in R2 (§7.6) as an unattached `receipt_photos` row.
3. Vision call via `internal/ai` (same prompt/extraction as
   `receipts.OpenAIScanner`, which moves onto the chain).
4. Build a pending draft (direction expense unless the model says income,
   category from `category_guess` matched as in §7.4, default account,
   `receipt_photo_id`). Caption text, if any, is passed to the text engine
   as extra context (e.g. "pakai BCA").
5. **Always** ask for confirmation (policy C): "Struk *Kopi Kenangan*
   Rp54.500, 17 Nov, Food & Drinks, akun Cash. Simpan? (ya/tidak)".
   `ya` → post with `receipt_photo_id` attached; `tidak`/expiry → draft
   dropped, photo deleted by the orphan sweep.
6. Extraction failure → "Struknya kurang terbaca. Ketik saja, misal: *beli
   kopi 54500 kemarin*." Photo deleted.

### 7.6 Receipt photo storage (R2)

- Private bucket; S3-compatible API via `aws-sdk-go-v2/service/s3`
  (new dependency — justification: SigV4 signing and presigning are
  non-trivial and security-relevant; hand-rolling is worse).
- Object key: `receipts/{workspace_id}/{photo_uuid}` (no user data in key).
- `GET /workspaces/{workspaceId}/transactions/{id}/receipt` (JWT +
  workspace membership via existing `inWorkspace`) → `200 {"url": …,
  "expires_at": …}` with a presigned GET valid 5 minutes; 404 if none.
- App scan: `POST /receipts/scan` now also stores the photo and returns
  `receiptPhotoId` in the draft; `POST …/transactions` accepts an optional
  `receiptPhotoId` (must belong to the same workspace and be unattached).
  `/receipts/scan` currently has no workspace in its path — it gains a
  required `workspaceId` (query or body) so the photo has an owner; old
  app versions without it keep working but their photo is not stored.
- Deleting a transaction deletes its photo (DB row + object; object-delete
  failure is logged and retried by the sweep). Workspace/account deletion
  cascades rows; the sweep deletes the orphaned objects.
- Sweep job (hourly): delete photos unattached for > 24 h and objects whose
  row is gone.

### 7.7 AI provider chain (`internal/ai`)

- `type Chat interface { Complete(ctx, Request) (Response, error) }` with
  an OpenAI-compatible HTTP implementation (generalized from
  `receipts.OpenAIScanner`), and `Chain{providers []Chat}` that tries in
  order, moving on for 429, 403, 5xx, timeout, or empty/unparseable output;
  4xx validation errors stop the chain.
- Two chains from config: **text** (Workers AI text model → Gemini) and
  **vision** (Workers AI vision model → Gemini). Provider + outcome logged
  to the usage table; no message content logged.
- Rationale for falling back to Gemini rather than another Workers AI
  model: the Workers AI free quota is account-wide.

### 7.8 Admin

Existing `/admin` (basic auth) gains a "WhatsApp" page:
register number → pick user (search by email) → pick workspace (only those
the user belongs to) → pick default account; list, deactivate. Phone input
normalized to E.164 (`08…` → `+628…`). Stats: messages/day, AI provider
mix, failures.

**Ownership verification (owner decision):** a new link starts `pending`.
The backend generates a random 6-digit code, stores only its hash with a
24 h expiry, and emails it to the **user's account email** through the
existing `internal/mail` (not to the admin, and never shown in the admin
UI). The user activates by sending `DAFTAR <kode>` from that WhatsApp
number (§7.3). The admin can "resend code" (new code, old one invalidated,
attempts reset). Registering a number that already has a pending/active
link is rejected. No mobile app change is needed.

### 7.9 Configuration (env; secrets never committed, placeholders in `env.example`)

`KIRIMDEV_API_KEY`, `KIRIMDEV_PHONE_NUMBER_ID`, `KIRIMDEV_WEBHOOK_SECRET`,
`WORKERS_AI_ACCOUNT_ID`, `WORKERS_AI_API_TOKEN`, `WORKERS_AI_TEXT_MODEL`,
`WORKERS_AI_VISION_MODEL`, existing `AI_ENDPOINT/AI_API_KEY/AI_MODEL`
(fallback), `R2_ACCOUNT_ID`, `R2_ACCESS_KEY_ID`, `R2_SECRET_ACCESS_KEY`,
`R2_BUCKET`, `WA_AUTOPOST_MIN_CONFIDENCE`, `WA_DAILY_TEXT_LIMIT`,
`WA_DAILY_PHOTO_LIMIT`. WhatsApp feature is disabled (webhook returns 404)
when KirimDev keys are absent, so local dev works without them.

### 7.10 Mobile

The working tree currently has files under `mobile/android/app/src/main/`
deleted (`MainActivity.kt`, styles, launcher icons). The owner confirmed
this is intentional (Android project restructure in progress). The mobile
work below is planned after that restructure lands, on whatever package
layout it produces.

- Transaction row tap → detail sheet with "Lihat struk" when the
  transaction has a photo (fetch URL, show full-screen, pinch zoom).
- Small "via WhatsApp" label on WhatsApp-sourced transactions.
- Scan flow passes `workspaceId` and sends `receiptPhotoId` on save.

### 7.11 Failure modes

| Situation | Behaviour |
|---|---|
| Bad/missing signature | 401, nothing stored |
| Duplicate delivery | `ON CONFLICT (wamid)` → no-op; idempotency key prevents double post |
| AI chain exhausted | Reply "AI sedang sibuk, coba lagi sebentar atau catat di app"; message marked failed |
| KirimDev send fails | Retry within attempt budget; transaction (if posted) stays posted |
| R2 down | Photo flow replies "coba lagi nanti"; text flow unaffected; app scan still returns a draft without photo |
| Link deactivated mid-conversation | Next message treated as unregistered |

### 7.12 Testing

- Signature verification: valid, wrong secret, stale `t`, rotation (two `v1`).
- Dedupe: same wamid twice → one inbound row, one transaction.
- Engine table tests with a fake `ai.Chat`: complete text → posted;
  missing amount → question then `answer` → posted; photo → never posted
  without `confirm`; `batal` inside/outside 15 min and on someone else's
  transaction; date validation (future, > 366 days); unknown category →
  fallback; amount cap.
- Date resolution examples in WIB around midnight UTC.
- Verification: pending number cannot post; right code activates; wrong
  code ×5 locks; expired code rejected; code never appears in logs or admin
  responses.
- Ownership: link → workspace the user isn't a member of is rejected;
  receipt URL endpoint denies non-members (existing per-table "user A
  cannot read user B" bar).
- Chain: 429 → next provider; 400 → stops.
- Step 0 spike result recorded in ADR 0003.

### 7.13 Docs

- ADR 0002: amend (policy C for WhatsApp; photos now stored in R2).
- ADR 0003: WhatsApp channel, provider chain, spike result.
- `docs/privacy-policy.md`: photo storage + deletion, WhatsApp/KirimDev
  as processor, Cloudflare as AI/storage processor.
- `env.example`, backend README, ops docs.

## 8. Decided by the owner

- Posting policy C.
- Workers AI as primary AI; fall back when the limit is reached.
- Vision only ("text to image" = reading receipts).
- R2 stores receipt photos so users can view the original in the app.
- Admin registers WhatsApp numbers; bot greets by name.
- Conversation context must be kept so the chat feels natural.
- Approach A, with C as fallback.
- WhatsApp numbers must be verified (emailed code sent back as
  `DAFTAR <kode>`) before they become active.
- KirimDev number is already live: test end to end from the start.
- The Android file deletions in the working tree are intentional.

## 9. Builder's calls (proposed in conversation, not explicitly decided)

Session expiry 30 min; *batal* window 15 min; up to 5 items per message;
auto-post confidence 0.8; daily limits 50 text / 10 photos; unregistered
reply once per 24 h; presigned URL 5 min; photo/size limits; WIB for
everyone; Gemini as the fallback provider; templated confirmations;
amount-must-appear-in-text guard; hashed idempotency key; media via the
download endpoint rather than the enrichment URL; chat text retention
(~30 min sessions, inbound body cleared on processing, metadata purged
after 30 days).
