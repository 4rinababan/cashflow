# Business rules

Living document; extend as each phase adds behaviour. Do not contradict
`docs/roadmap.md` or the ADRs — if a rule here conflicts, the ADR wins and this
file should be corrected.

## Ownership

- A transaction, account, or category belongs to exactly one **workspace**,
  not directly to a user (Phase 9). A workspace has one or more members, each
  either `owner` or `member`: an owner can rename the workspace and
  invite/remove members; a member can read/write ledger data but cannot
  manage membership. The owner can never be removed (no ownership transfer,
  no "leave" flow in v1).
- Every new user gets exactly one personal workspace automatically at
  registration, so solo use needs no extra setup. Sharing beyond it (the
  household/family or UMKM case) is opt-in: create an additional workspace
  and invite others into it by email.
- A receipt scan still belongs to exactly one user directly (not a
  workspace) — its daily rate limit is per-user by design, and a scan is
  never itself saved as a transaction (see docs/adr/0002-ai-receipt-scanning.md).
- The API must reject (404, not 403 — never confirm another workspace's row
  exists) any request for a row the authenticated user's current workspace
  does not own, and any nested ledger/report route for a workspace the
  caller isn't a member of.
- Deleting your own account (Phase 8) deletes any workspace you are the
  *sole* member of, along with everything in it. A workspace you share with
  others survives your own deletion — only your membership in it goes away.

## Transactions

- Every transaction has: amount (positive decimal), a direction (`income` |
  `expense`), a currency, an `occurred_at` date, an account, a category, and an
  optional note.
- Amounts are stored as fixed-point (integer minor units or `numeric`), never
  floating point.
- Deleting a transaction is a soft delete (keep history for reports) unless the
  user explicitly asks for hard delete — decide the exact mechanism in Phase 3.
- A create may carry an optional `Idempotency-Key` header (8-64 chars of
  `A-Za-z0-9_-`). The same key in the same workspace always returns the same
  transaction, never a duplicate — this is what lets an offline-first client
  (the .NET MAUI app) safely replay its queued creates after reconnecting.

## Categories

- Ship a small set of sensible defaults (e.g. Food, Transport, Salary, Bills)
  per new workspace (a user's personal one at signup, or a shared one when
  created); any member can add/rename/archive on top.
- A category cannot be deleted while transactions reference it — archive
  instead.

## AI-drafted transactions

- (WhatsApp entries follow their own posting policy below.)
- A draft from receipt scanning is never saved as a real transaction until the
  user confirms it in the app (see ADR 0002). The draft is not a database row
  in the transactions table until confirmed.
- The app must show the AI's confidence / let the user see the original photo
  next to the extracted fields, so a bad read is easy to catch before saving.
- Receipt photos are now stored (private R2) and viewable from the
  transaction; see ADR 0003. (Receipt viewing in the mobile app is not built
  yet; the backend endpoint exists.)

## WhatsApp entries

Decision record: `docs/adr/0003-whatsapp-channel.md`.

- A WhatsApp number is linked by an admin to one user, one workspace and one
  default account; the user activates it by sending `DAFTAR` from that
  number within 24 h. A message is only ever recorded in the linked workspace.
- Posting policy: a **clear text message** (amount, direction and date
  resolved, confidence at least 0.8) is posted immediately; the reply says
  what was recorded and that "batal" undoes it (only the transaction just
  created, within 15 minutes). A **receipt photo**, or any uncertain result,
  is posted only after the user answers "ya". Up to 5 items per message.
- Every transaction has a `source`: `app` (default) or `whatsapp`.
- Limits per user per day: 50 text and 10 photo messages. Only successful AI
  calls count; ya/tidak/batal shortcuts and DAFTAR do not. Window and cap
  values: conversation session 30 minutes, amount at most Rp 1.000.000.000,
  date not in the future and not older than 366 days (Asia/Jakarta).
- Receipt photos (WhatsApp and app scans) are stored privately; deleting the
  transaction deletes its photo; photos never attached are deleted after
  24 h.

## Currency

- v1 target currency: IDR (the initial user's own use case). The schema should
  not hard-code IDR-only, but multi-currency UX polish is not required for v1.

## Free tier / cost control

- Receipt-scan rate limits are configuration, not a hard-coded constant, so
  they can change without a code change — see ADR 0002. The actual limit
  numbers are a product decision for the user to set in Phase 4.
