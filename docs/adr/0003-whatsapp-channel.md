# ADR 0003 — WhatsApp channel: AI ledger entry by chat, provider chain, photo retention

## Status

Implemented in the Go backend (`internal/whatsapp`, `internal/ai`,
`internal/receiptstore`, admin pages in `internal/admin/whatsapp.go`) on
branch `feature/whatsapp-ai-ledger`. **Not yet live-verified end to end** —
see "Verification and open items" below. The mobile part (view the stored
receipt, show a WhatsApp label on a transaction) is **not built yet**; only
the backend endpoint exists. Design source: `docs/superpowers/specs/2026-12-04-whatsapp-ai-ledger-design.md`.

This ADR amends ADR 0002 ("never auto-post" and "photo retention"); see the
notes there.

## Context

Recording an expense today means opening the app, tapping +, and filling a
form (or scanning a receipt). The goal: send a WhatsApp message such as
"kopi 54500 kemarin" or a photo of a receipt to a bot number and have it
recorded in the right workspace, with the same ownership and amount rules as
the app.

Constraints that shaped the decision: one VPS, one Go binary, one Postgres,
free-tier AI budget, and ADR 0002's rule that an AI misread must never
silently become a ledger entry.

## Decision

### A. Everything in the Go backend

Webhook, queue, conversation engine, AI chain, R2 access and replies all live
in the Go backend. The alternative (a Cloudflare Worker in front with native
AI and R2 bindings) was rejected: two codebases, conversation state split
between Cloudflare and Postgres, and the ledger and ownership rules would
have to be written twice. Cost of choosing A: Workers AI vision had to be
reached over REST, which was unverified at design time (see Task 0 findings).

### C. Posting policy

- A **clear text message** (all of amount, direction and date resolved, model
  confidence >= `WA_AUTOPOST_MIN_CONFIDENCE`, default 0.8) is posted
  immediately. The reply says what was recorded and that "batal" undoes it
  (valid for 15 minutes, only for the one transaction just created).
- A **receipt photo**, or any result the model is unsure about (confidence
  below the threshold), is **never posted directly**: the bot replies with a
  summary and records only after the user answers "ya". "tidak" or "batal"
  discards the draft.
- Missing details: the bot asks for exactly what is missing and the next
  message continues the same draft.
- A message is only ever recorded into the workspace of the number's link.
  AI output is untrusted input: amount, date, direction and category are
  validated by the backend before any write (amount must also appear in the
  user's text; sanity cap Rp 1.000.000.000; date not in the future and not
  older than 366 days). Up to 5 items per message.
- Duplicate or retried webhook deliveries never record twice (hashed
  idempotency key on the message id plus an idempotent transaction create).

This relaxes ADR 0002's "never auto-post" **only** for the WhatsApp text path
and only above the confidence threshold. The in-app receipt flow is
unchanged: a draft is never saved without the user pressing Save.

### Provider chain

`internal/ai.Chain` tries providers in order and falls through on
quota/availability failure:

| Order | Provider name | Used for | Endpoint |
| --- | --- | --- | --- |
| 1 | `workers-ai-text` | chat text | Workers AI OpenAI-compatible endpoint, model `@cf/meta/llama-3.3-70b-instruct-fp8-fast` |
| 1 | `workers-ai-vision` | receipt photos | native `POST {base}/run/@cf/meta/llama-3.2-11b-vision-instruct` |
| 2 | `gemini` | fallback for both | existing `AI_ENDPOINT` / `AI_MODEL` config |

If every provider fails the bot asks the user to try later or use the app.
Text amounts are requested from the model in **whole rupiah** and multiplied
by 100 in the backend (ledger convention: `Rp 54.500` = `5450000`); the
receipt prompt does the same, with a worked example, per the lesson in ADR
0002.

**Account-wide quota.** Workers AI's free allocation is 10,000 neurons per day
per Cloudflare account, not per model. Switching between Workers AI models
does not extend it, and heavier models return 403 (code 5035) on the free
plan. Heavy use therefore exhausts text and vision together, at which point
the chain falls through to Gemini. This is also why per-user daily limits
exist (below).

### Per-user daily limits

`WA_DAILY_TEXT_LIMIT` (default 50) and `WA_DAILY_PHOTO_LIMIT` (default 10),
counted per user per day. Only **successful AI calls** (usage status `ok`)
count: a failed call during an AI outage does not use up the allowance.
Literal shortcuts handled without AI (ya / tidak / batal family) and the
DAFTAR command do not count. An unregistered number gets one reply per 24 h.

### Webhook

`POST /webhooks/kirimdev` (public, no JWT; authenticated by signature).

- `X-Kirim-Signature: t=<unix>,v1=<hex>`: HMAC-SHA256 over `"{t}.{raw_body}"`
  with the webhook secret; rejected (401) if |now - t| > 300 s. Several
  `v1` values and several comma-separated secrets in `KIRIMDEV_WEBHOOK_SECRET`
  are accepted so a secret can be rotated without downtime.
- Only `X-Kirim-Event: message.received` is processed; other events are
  acknowledged and ignored.
- The handler verifies, validates and **queues** the inbound message in
  Postgres, then returns 2xx. A background worker does the AI and ledger
  work, so KirimDev's timeout is never in the AI path.
- WhatsApp is **off** when `KIRIMDEV_API_KEY` is empty: the route is not
  registered (404) and the worker does not start. A **partial** KirimDev
  config (key set but phone number id or webhook secret missing) fails
  startup instead of silently turning the feature off while KirimDev keeps
  retrying a 404.

### Linking a number

Self-service linking from the app is a non-goal for v1. An admin registers
`phone -> user -> workspace -> default account` at `/admin/whatsapp`
(`internal/admin/whatsapp.go`, same Basic Auth as the rest of `/admin`). The
link starts **pending**; the user activates it by sending `DAFTAR` from that
WhatsApp number within 24 h (an admin can extend the window). The sender of a
signed KirimDev webhook is the proof of the number; workspace membership is
re-checked at activation and on every later message.

Amended 2026-12-05: the first version emailed a 6-digit code
(`DAFTAR <code>`) to the user's account email, so an admin typo could not
point a stranger's number at someone's ledger. It was dropped to remove the
SMTP dependency from registration. Residual risk accepted: after a typo, the
stranger would also have to send `DAFTAR` to the bot within 24 h, and the
admin sees the link go active on `/admin/whatsapp`. A bot-initiated
activation message was rejected because WhatsApp only allows a template
approved by Meta outside the 24 h customer-service window.

### Receipt photos: R2, retention numbers

Every receipt photo, from WhatsApp **and** from the app's `/receipts/scan`
(when it is given a `workspaceId`), is stored in a **private** Cloudflare R2
bucket (path-style, region `auto`), object key `receipts/{workspace_id}/{photo_uuid}`
(no user data in the key).

| Rule | Value |
| --- | --- |
| Allowed type / size | `image/jpeg`, `image/png`, `image/webp`; up to 5 MiB |
| Viewing | `GET /workspaces/{id}/transactions/{id}/receipt` returns a presigned GET URL valid 5 minutes (JWT + workspace membership) |
| Photo not attached to a transaction | deleted after 24 h |
| Photo of a deleted transaction | deleted with it |
| Workspace or account deletion | rows cascade; objects are removed by the sweep |
| Failed object delete | a row in `receipt_object_tombstones` remembers the object so the sweep retries; no object is orphaned by a failed call |
| Sweep | in-process ticker in `cmd/api/main.go`, every 10 minutes; deletes tombstoned objects and unconfirmed photos older than 24 h |

The sweep interval is 10 minutes (the spec said hourly; the shorter interval
keeps the 24 h promise tight and the cost is one cheap query).

If R2 is down or not configured: the photo flow replies "coba lagi nanti",
text flow is unaffected, and the app scan still returns a draft without a
stored photo.

### Chat data retention

| Data | Kept |
| --- | --- |
| Conversation session (history and pending draft) | 30 minutes of inactivity |
| Inbound message `body` | cleared as soon as the message is done or failed |
| Inbound message metadata (ids, status, no text) | purged after 30 days |
| Pending registration (DAFTAR window) | 24 h, renewable by admin |
| AI usage audit rows | ids, channel, kind, provider, status only; no content |

Logs never contain message text, chat history, receipt content, codes or
secrets: ids, the last 4 digits of the phone, status and provider only.

### Shutdown

The worker finishes the message it is processing before exit. A clean stop
needs about **64 s**: worker `FinishBudget` 44 s, plus 10 s to wait for the
background goroutines, plus 10 s for `srv.Shutdown` (see the comment in
`cmd/api/main.go`). Docker's default `stop_grace_period` is 10 s, which would
SIGKILL the API mid-message, so the API service sets `stop_grace_period: 70s`
(`docker-compose.yml`, `docker-compose.prod.yml`). An interrupted message is
safe regardless: the inbound row stays claimed-but-unfinished and is retried
(stale after 5 minutes, at most 3 attempts), and ledger creates are
idempotent.

## Task 0 findings (what the live probes established)

- Workers AI **text** works through the OpenAI-compatible endpoint with the
  Llama 3.3 70B model.
- Workers AI **vision through the OpenAI-compatible endpoint does not work**:
  it rejects image content with HTTP 400, code 3030. Vision therefore uses
  the native `run` endpoint with `@cf/meta/llama-3.2-11b-vision-instruct`.
- That model's **Meta Llama 3.2 license must be accepted once per Cloudflare
  account** before first use: send the prompt `agree` to the model once.
  Without this the vision call fails and the chain falls back to Gemini.
- The free allocation is account-wide (see Provider chain).
- KirimDev wraps the Meta Cloud API: sends go to
  `POST https://api.kirimdev.com/v1/{phone_number_id}/messages`; inbound
  media is fetched through the download endpoint
  (`GET /v1/{phone_number_id}/messages/{wamid}/media`, a redirect) rather
  than the enrichment URL that may arrive 1-3 s late. Free-form replies are
  allowed within 24 h of the user's last message, which always holds because
  the bot only replies. KirimDev retries non-2xx/timeouts with backoff for
  about 24 h.

## Verification and open items

Unit and fake-based tests cover the engine, signature check, limits, worker
and stores. These are **pending** and must be done by a human with real
credentials:

1. Live smoke test of KirimDev end to end (register number, send text and
   photo, receive replies).
2. Live R2: private bucket, upload, presigned URL, sweep deletion.
3. Live `/receipts/scan` with `workspaceId`, photo stored and attachable.
4. **Retry signing.** Unknown whether KirimDev re-signs a retry with a fresh
   `t`. If it re-sends the original signature, a retry later than 300 s
   after the first attempt gets 401 and is dropped (acceptable for a missed
   message, but then the 300 s window cannot be widened safely without a
   replay guard). Check with a real captured retry.
5. Webhook test fixtures were written from the documented payload; re-check
   them against real captures.
6. Mobile (Task 14) not done: no "Lihat struk" and no WhatsApp label in the
   app yet.

## Consequences

- New secrets held server-side only: `KIRIMDEV_API_KEY`, `KIRIMDEV_WEBHOOK_SECRET`,
  `WORKERS_AI_API_TOKEN`, `R2_SECRET_ACCESS_KEY` (placeholders in
  `env.example`; real values in the VPS `.env`).
- One new Go dependency: `github.com/aws/aws-sdk-go-v2` (`config`,
  `credentials`, `service/s3`) for SigV4 signing and presigning against R2.
- Receipt photos are now stored, which changes the privacy policy and the
  Play Data safety answer (updated alongside this ADR).
- Transactions carry a `source` (`app` or `whatsapp`) and an optional
  receipt photo id.
- The Workers AI free quota is shared account-wide; Gemini is the safety net
  and its cost is not capped by this feature beyond the per-user daily limits.
