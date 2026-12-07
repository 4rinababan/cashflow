# Production deployment

First deployed 2026-09-13; reworked 2026-09-14 to a proper git-based,
self-hosted deploy model (no GitHub Actions — see "Why not CI/CD" below).
Read this before touching the VPS again — the Caddy wiring in particular is
not obvious from the code alone.

## Where it runs

- **VPS** (since 2026-12-05): `103.89.7.184`, user `bot-service`, SSH key
  `~/.ssh/bot-service.pem` (in the WSL home of the machine that manages this
  deployment). Ubuntu, Docker + Docker Compose installed.
  - The previous VPS (`103.89.7.185`, user `catetin`) presented new host
    keys on 2026-12-05 and no longer served Catetin; its database and
    backups were not recoverable, so Catetin was redeployed here with an
    empty database.
- **This is a shared VPS.** It already runs a separate, unrelated production
  app (`rxtrade`) under a Docker Compose project named `rxtrade` —
  containers `rxtrade-api-1`, `rxtrade-worker-1`, `rxtrade-ai-1`,
  `rxtrade-postgres-1`, `rxtrade-caddy-1` — deployed by its own GitHub
  Actions runner in `~/actions-runner`. Catetin's own stack is a
  completely separate Compose project (`catetin`, directory `~/catetin/`
  on the VPS) with its own Postgres, network, and volume — nothing is
  shared with that other app except the reverse proxy (see below), and
  resource limits (see "Resource isolation") keep it from being able to
  starve that app even by accident. Do not assume this VPS is dedicated to
  Catetin.
- **Code layout on the VPS**: `~/catetin/` is a real `git clone` of
  <https://github.com/4rinababan/cashflow> over https (the repo is public,
  so no deploy key is needed). `~/catetin/.env` (mode 600, git-ignored)
  holds production secrets.
- **Domain**: `https://api.catetin.online` → this VPS, through Cloudflare
  (proxied, SSL mode "Full (strict)"). `catetin.online` itself is reserved
  for the web app. The legacy `https://api.laburaku.com` (DNS at the
  `laburaku.com` registrar, not proxied) is routed to the same API so old
  app builds keep working until users update.

## Why not CI/CD

GitHub Actions is not used — the GitHub account's billing is locked
("GitHub Actions workflows can't be executed on this repository"), which
blocks **every** Actions run account-wide, hosted or self-hosted (a
self-hosted runner was registered and tested specifically to check this; it
made no difference — GitHub refuses to even schedule a run while billing is
locked). Rather than wait on that, deployment is plain `git pull` +
`docker compose`, run by hand over SSH — see "Deploying" below. If billing
ever gets sorted, `.github/workflows/*.yml` still exist and are valid, but
nothing currently depends on them.

## Deploying

```bash
ssh -i ~/.ssh/bot-service.pem bot-service@103.89.7.184
~/catetin/scripts/deploy-vps.sh
```

That one script does everything: `git fetch` + hard-reset to
`origin/master`, rebuild + restart the stack with the production override,
print status, and re-apply the shared Caddy route (idempotent — see
below). It's meant to be safe to re-run if it fails partway.

**GitHub access**: anonymous https pull (public repo); nothing to rotate.

## Resource isolation

`docker-compose.prod.yml` caps `api` at 256MB RAM / 1 CPU and `postgres` at
512MB RAM / 1 CPU (`deploy.resources.limits`, honored by plain
`docker compose up`, not just Swarm). The VPS has 3.8GB RAM total and the
other app's whole stack normally uses well under 500MB, so this leaves
comfortable headroom for both — the actual point of the limits is a hard
ceiling: a leak or a runaway request storm in Catetin can eat at most
768MB, never the whole box, so it can never take `rxtrade` down
as a side effect. Check current usage any time with `docker stats
--no-stream`; check the limits actually took with
`docker inspect catetin-api-1 --format '{{.HostConfig.Memory}} {{.HostConfig.NanoCpus}}'`.

## Networking: why there's no public port, and how HTTPS works

`docker-compose.prod.yml` overrides both `postgres` and `api` to publish
**no ports at all** (`ports: !reset []` — a plain `ports: []` does NOT work,
Compose merges list values from the base file by default; `!reset` is
required to actually clear it). Both services are reachable only from
inside the `catetin_default` Docker network. Always deploy with both
compose files together (`deploy-vps.sh` already does this):

```bash
docker compose -f docker-compose.yml -f docker-compose.prod.yml up -d --build
```

Deploying with the override forgotten (`docker compose up -d --build`
alone) will publish Postgres and the API directly to the public internet on
their default ports — this happened once during the very first deploy and
was caught and fixed within a couple of minutes, but check the `PORTS`
column of `docker compose ps` after every manual deploy to be sure (it
should show bare `8080/tcp` / `5432/tcp`, never `0.0.0.0:...`).

HTTPS for `api.catetin.online` (and `api.laburaku.com`) is handled by the **existing shared Caddy**
(`rxtrade-caddy-1`), not a Caddy of Catetin's own — there's nowhere else for
it to go, since that container already owns host ports 80/443. Two things
make this work, both deliberately *not* touching anything that belongs to
the `rxtrade` project:

1. A dedicated Docker network, `catetin_edge`, holds only
   `rxtrade-caddy-1`, `catetin-api-1` and `catetin-web-1` (`docker network connect`, which
   adds no compose service alias). Safe, reversible
   (`docker network disconnect catetin_edge rxtrade-caddy-1`), does not
   restart the container or touch its files.
   - **Never attach Caddy to `catetin_default`.** There the Catetin API
     carries the compose alias `api`, and rxtrade's Caddyfile proxies
     `/api/*` to `api:8080`. On 2026-12-05 that happened for a few minutes
     and rxtrade's MT5 EA and vps-agent requests got 404s from Catetin.
     The reapply script now refuses (and detaches) if `api` inside Caddy
     could resolve to Catetin.
2. A route with Caddy id `catetin-api` (`catetin-caddy-route.json`) for
   three hosts, split by a subroute:
   - `api.catetin.online`, `api.laburaku.com` → `catetin-api-1:8080`;
   - `catetin.online/.well-known/assetlinks.json` (passkeys, see below) →
     `catetin-api-1:8080`;
   - `catetin.online/api/*` → strip `/api`, then `catetin-api-1:8080` (the web
     app's own-origin API, so no CORS);
   - everything else on `catetin.online` → `catetin-web-1:8080`, the web app
     (`web/`, static files on an unprivileged nginx: read-only, no
     capabilities, 64 MB limit, no published port).

   It is added to Caddy's **running** config via
   its admin API (`http://127.0.0.1:2019`, reachable only inside the
   container's network namespace — the script runs a throwaway
   `curlimages/curl` container with `--network container:rxtrade-caddy-1`,
   because the caddy image's busybox `wget` cannot send PATCH), **not** by
   editing rxtrade's Caddyfile, which is baked into rxtrade's image by its
   own CI/CD. Editing the JSON file and re-running the script updates the
   live route in place.
   - The upstream is the container name `catetin-api-1`, never the service
     alias `api`: rxtrade also has a service called `api` on the network
     Caddy already belongs to, so `api:8080` could resolve to rxtrade's API.

**The consequence**: this route lives only in Caddy's in-memory config. It
is lost if `rxtrade-caddy-1` is ever restarted (a host reboot, or rxtrade's
own deploy recreating it) — Caddy reloads from rxtrade's Caddyfile on
restart.

**This is handled automatically**: `scripts/reapply-caddy-route.sh` is
idempotent (re-attaches both containers to `catetin_edge` — a Catetin
redeploy recreates `catetin-api-1` without it — and re-adds the route only
when missing; exits non-zero if either container is gone or the `api` guard
trips) and runs from cron
every 10 minutes:

```
*/10 * * * * /home/bot-service/catetin/scripts/reapply-caddy-route.sh >> /home/bot-service/catetin-monitor/caddy-route.log 2>&1
```

So a Caddy restart causes at most a ~10-minute gap, self-heals with no one
having to notice or intervene, and `monitor.py` (below) would catch and
email about the gap regardless. To force it immediately instead of waiting
for cron: `~/catetin/scripts/reapply-caddy-route.sh`.

**Client IPs behind Cloudflare.** `api.catetin.online` is proxied by
Cloudflare, so Caddy's peer is a Cloudflare edge and the client's own address
arrives in `CF-Connecting-IP`. The API believes that header only when every
hop (Caddy's network and the Cloudflare edge in `X-Forwarded-For`) is inside
`TRUSTED_PROXY_CIDRS`, so `TRUSTED_PROXY_CIDRS` must list the `catetin_edge`
subnet **and** Cloudflare's published ranges
(<https://www.cloudflare.com/ips-v4>, <https://www.cloudflare.com/ips-v6>).
A request sent straight to the VPS IP cannot spoof it.

**Client IPs and rate limiting.** Behind Caddy every request's direct peer
is `rxtrade-caddy-1`, so without configuration the per-IP rate limits
(login/register 2/min, general 10/s) treat all users as one client: one
noisy client locks everyone out of login. Set `TRUSTED_PROXY_CIDRS` in the
server's `.env` to the `catetin_edge` subnet:

```
docker network inspect catetin_edge -f '{{(index .IPAM.Config 0).Subnet}}'
```

The API then reads `X-Forwarded-For` only from peers inside that subnet,
right to left, and keys limits on the first address outside it. Requests
from any other peer ignore the header, so a client cannot spoof its IP.
If `catetin_edge` is ever recreated with a different subnet, the setting
stops matching and the API falls back to the old shared-bucket behaviour
(safe, not exploitable); update the value and redeploy. If Cloudflare (or
another proxy) is ever put in front of Caddy, the rightmost entry becomes
that proxy's edge IP: add its published ranges to `TRUSTED_PROXY_CIDRS`
as well. Check the actual hop count before relying on it.

## Secrets

`~/catetin/.env` on the VPS (mode 600, git-ignored, never committed) holds
the real production values: `JWT_SIGNING_KEY` and `POSTGRES_PASSWORD` were
generated directly on the VPS with `openssl rand` (never displayed
anywhere, including in this chat/repo); `AI_API_KEY` (Gemini) and
`SMTP_PASSWORD` were provided by the user for this deployment specifically.
`APP_BASE_URL=https://catetin.online` (used to build workspace-invite
links). This file is **not** part of the git clone and is **not**
recreated by `deploy-vps.sh` — it was set up once by hand and survives
every `git reset --hard` deploy untouched (it's git-ignored, so a hard
reset never touches it).

## Phone signup and passkeys

Keys in `~/catetin/.env` (none of them are secret):

- `SIGNUP_WHATSAPP_NUMBER`: the KirimDev business number in E.164
  (`+62…`). New users send `DAFTAR <code>` to it, and users who forgot
  their password send `RESET <code>`. Needs the `KIRIMDEV_*` keys; startup
  fails if it is set without them. Empty: signup and password reset answer
  503.
- `WEBAUTHN_RP_ID=catetin.online` and `WEBAUTHN_ORIGINS=https://catetin.online`.
  Empty RP ID: passkey routes answer 503.
- `ANDROID_CERT_SHA256`: comma-separated SHA-256 fingerprints of the
  certificates the Android app is signed with. For a Play Store build this
  is the **app signing key** (Play Console → Test and release → App
  integrity → App signing), not only the upload key. Add the upload key
  and the debug key too while sideloaded APKs are in use
  (`keytool -list -v -keystore <file>` prints "SHA256:"). Each one becomes
  an allowed origin `android:apk-key-hash:<base64url>` and is listed in
  `/.well-known/assetlinks.json`.

Android only offers a passkey for `catetin.online` when
`https://catetin.online/.well-known/assetlinks.json` returns that file.
`catetin.online` must therefore resolve to this VPS through Cloudflare
(proxied A record), and the `catetin-api` Caddy route above forwards that one
path to the API. Check after a deploy:

```bash
curl -s https://catetin.online/.well-known/assetlinks.json
```

## WhatsApp channel (KirimDev, Workers AI, R2)

Design: `docs/adr/0003-whatsapp-channel.md`. The feature is off until all
KirimDev values are set in `~/catetin/.env` (never committed; placeholders
in `env.example`). Not yet live-verified; follow these steps and run the
smoke test at the end.

1. **R2 bucket.** In the Cloudflare dashboard create a bucket (e.g.
   `catetin-receipts`), keep it **private** (no public access, no custom
   public domain). Create an R2 API token scoped to that bucket only
   (Object Read & Write). Put `R2_ACCOUNT_ID`, `R2_ACCESS_KEY_ID`,
   `R2_SECRET_ACCESS_KEY`, `R2_BUCKET` in `.env`. All four must be set or R2
   stays off (photo flow then replies "coba lagi nanti"; the receipt-view
   route answers 404).
2. **Workers AI.** Create an API token with Workers AI permission only; set
   `WORKERS_AI_ACCOUNT_ID` and `WORKERS_AI_API_TOKEN`. Accept the Meta
   Llama 3.2 license **once per Cloudflare account** by sending the prompt
   `agree` to `@cf/meta/llama-3.2-11b-vision-instruct` (see ADR 0003), or
   vision silently falls back to Gemini. The free quota (10,000 neurons/day)
   is account-wide.
3. **KirimDev.** Set `KIRIMDEV_API_KEY`, `KIRIMDEV_PHONE_NUMBER_ID` and
   `KIRIMDEV_WEBHOOK_SECRET` (a partial set makes the API refuse to start).
4. **Webhook subscription.** In KirimDev create a subscription for the event
   `message.received` with URL `https://api.catetin.online/webhooks/kirimdev`
   (the route is public; it is authenticated by the `X-Kirim-Signature`
   HMAC, 300 s window). The Caddy route already proxies the whole API host.
   Copy the subscription's signing secret into `KIRIMDEV_WEBHOOK_SECRET`.
5. **Secret rotation.** Put old and new secret in
   `KIRIMDEV_WEBHOOK_SECRET` comma-separated (`new,old`), redeploy/restart
   the API, switch the secret in KirimDev, confirm deliveries return 2xx,
   then remove the old one and restart again. Rotate `KIRIMDEV_API_KEY` /
   Workers AI / R2 keys by replacing the value and restarting.
6. **Register a number.** Open `/admin/whatsapp` (Basic Auth), enter the
   number (placeholder format `+6281200000000`), pick the user, workspace and
   default account; the user then sends `DAFTAR` from that WhatsApp number
   within 24 h ("Perpanjang 24 jam" on the page extends the window). No
   SMTP needed.
7. **Photo sweep.** Nothing to schedule: the API runs it in-process every
   10 minutes (deletes tombstoned R2 objects and unconfirmed photos older
   than 24 h). Look for `receipt photo sweep failed` in the API logs.
8. **Stop grace period.** `docker-compose.yml` and `docker-compose.prod.yml`
   set `stop_grace_period: 70s` on the `api` service. A clean stop needs
   about 64 s: WhatsApp worker finish budget 44 s, + 10 s waiting for
   background goroutines, + 10 s `srv.Shutdown`. Docker's default 10 s would
   SIGKILL the API mid-message (the message is retried, but a clean stop is
   better). Deploys therefore may take up to ~70 s to restart the API when a
   message is in flight.
9. **Smoke test (pending).** Send a text ("kopi 54500") and a receipt photo
   from a registered number; confirm the replies, the transaction, the
   stored photo (via `GET /workspaces/{id}/transactions/{id}/receipt`), and
   that deleting the transaction removes the photo. Also check whether
   KirimDev re-signs retries with a fresh `t` (retries older than 300 s get
   401 otherwise).

## Verified working

`https://api.catetin.online/healthz` and `/readyz` both 200 with a real
Let's Encrypt certificate (issued automatically by Caddy once DNS
resolved); a full register → personal workspace → `DELETE /auth/me`
round trip was run against the live production instance to confirm
everything works end to end, then the test account was deleted again. The
`gawean-management` stack was confirmed still `Up ... (healthy)`,
untouched, throughout — including through the 2026-09-14 rework (stack
moved from the `catetin-deploy` project/directory to `catetin`, verified
`SELECT count(*) FROM users` was 0 before the switch so nothing was lost,
and the public URL was re-tested immediately after).

## Backups

`scripts/backup-docker.sh` (a container-aware variant of
`scripts/backup.sh` — Postgres here has no port published to the host, so
`pg_dump` has to run *inside* the container via `docker exec`, not connect
over the network) is scheduled via cron:

```
0 3 * * * /home/bot-service/catetin/scripts/backup-docker.sh catetin-postgres-1 catetin catetin /home/bot-service/catetin-backups >> /home/bot-service/catetin-backups/backup.log 2>&1
```

Daily at 03:00 Asia/Jakarta (the VPS's local time). Dumps land in
`~/catetin-backups/catetin-<UTC-timestamp>.dump` (pg_dump custom format —
restore with `scripts/restore.sh`, or manually via
`pg_restore --clean --if-exists --no-owner` against a running Postgres),
pruned after 30 days (`RETENTION_DAYS` env var on the script, same as the
non-Docker variant). Verified working (ran it manually, confirmed the
dump's `PGDMP` magic header via `od -c`; re-verified again after the
2026-09-14 container rename).

Restoring a dump into the live container follows the same "run pg_restore
inside the container" pattern: `docker cp` the dump file in, then
`docker exec catetin-postgres-1 pg_restore --clean --if-exists
--no-owner -U catetin -d catetin /path/inside/container.dump`. Not yet
scripted as its own `restore-docker.sh` — do that before the first time you
actually need it under pressure, not during an incident.

## Monitoring

`scripts/monitor.py` checks `GET /healthz` and `/readyz` on the public URL
every 5 minutes via cron:

```
*/5 * * * * /usr/bin/python3 /home/bot-service/catetin/scripts/monitor.py >> /home/bot-service/catetin-monitor/monitor.log 2>&1
```

It emails **ari.decentindonesia@gmail.com** (using the same SMTP account
Catetin itself uses for workspace invites — no new credentials) only on a
state *transition* (up→down or down→up), tracked in
`~/catetin-monitor/state` — never on every single check, so a sustained
outage sends exactly one "DOWN" email and one "RECOVERED" email, not one
every 5 minutes. Both the health check and the SMTP send retry up to 3
times, 5 seconds apart, before giving up — this VPS's DNS resolver showed
transient one-off lookup failures a few times during setup (immediately
succeeding on retry), and the retry exists specifically so that never turns
into a false alert.

Test the email path directly, independent of actual up/down state:
`python3 ~/catetin/scripts/monitor.py --test-email`. This uptime check is
separate from the error-log alerting below — it only knows "responding" vs
"not responding," not application-level errors.

## Admin dashboard (analytics + error log)

`GET https://api.catetin.online/admin` — an internal-only page, gated by HTTP
Basic Auth (`ADMIN_USER`/`ADMIN_PASSWORD` in `.env`; the dashboard route
isn't even registered if either is unset — see `internal/admin`). Shows:

- Catetin: total users, total workspaces, users active in the last 7 days,
  and zero-filled daily (30d) / weekly (12w) / monthly (12mo) new-signup
  charts (server-rendered inline SVG — no JS dependency, no CDN).
- gawean-management: a total-user-count snapshot **only if**
  `GAWEAN_DATABASE_URL` is set to a read-only connection string for that
  app's own Postgres — otherwise shown plainly as "not connected". This
  project does not reach into that app's database on its own; wiring it up
  needs an explicit, narrowly-scoped read-only role created on that side
  and handed over for this purpose. There is no growth chart for it even
  once connected — ASP.NET Identity's `AspNetUsers` table has no signup
  timestamp column in that app's current schema, so there's no history to
  chart, only ever a current total.
- A recent-errors table, fed by `scripts/log-watch.py`.

Same numbers as plain JSON at `GET /admin/api/stats`, for anything that'd
rather poll than read HTML.

More pages, linked from the bar at the top of every admin page:

- `/admin/users`: every user, newest first, 50 per page. Search by name,
  email or phone (a local `0812...` number matches the stored `+62812...`).
  Columns: signup date, last active (latest transaction, AI call or sign-in),
  transactions created, workspaces, AI calls in 30 days, WhatsApp link,
  passkeys. Phones are masked here (`+62812****0000`).
- `/admin/users/{id}`: one user in full: phone and email, workspaces with
  role, AI calls in 30 days by channel, active sessions, passkeys and
  WhatsApp numbers. Read only; there are no actions on users.
- `/admin/ai`: every AI call in `ai_usage` over the last 30 Asia/Jakarta
  days: today's totals, a per-day chart and table split by app and WhatsApp,
  calls and failure rate per provider/model (`none` means no provider
  answered), and the 20 heaviest users. Receipt scans from the app write an
  `ai_usage` row (`channel = 'app'`) since this page was added; scans before
  that exist only in `receipt_scans` and do not show here.

- `/admin/broadcasts`: announcements for users (a new feature, a
  campaign). Each has a title, text, an optional image, an optional button
  (an `https://` link or an app path such as `/app/laporan`), an optional
  last day, and an audience: everyone, or a list of phone numbers. Saving
  makes a draft with a preview of the popup; **Kirim sekarang** sends it. A sent
  broadcast cannot be edited, only deleted. "Everyone" means users who
  already had an account when it was sent.

  Users see it as a popup the next time they open the web or Android app,
  and in the bell menu (Notifikasi). Browsers where the user turned on
  notifications (Profil, "Notifikasi di perangkat ini") also get a Web Push
  notification, even with the site closed. That part needs VAPID keys:

  ```bash
  cd ~/catetin/backend && go run ./cmd/vapidkeys
  # Copy the three VAPID_* lines into .env yourself. Change VAPID_SUBJECT to
  # a real contact address (mailto:...). Never share or commit the private key.
  ```

  Then redeploy. Without the keys, everything works except the push to
  closed browsers. Android push (FCM) is a later step and needs a Firebase
  project.

All admin routes share a per-IP limit of 20 requests a minute (burst 20),
checked before the password, so Basic Auth cannot be guessed quickly. Every
admin response carries a strict CSP, `X-Frame-Options: DENY` and
`Cache-Control: no-store`. Database errors are logged and answered with a
generic 500. Use `api.catetin.online/admin`; the copy reachable under
`catetin.online/api/admin` cannot submit the WhatsApp forms because the
CSRF cookie is scoped to `/admin`.

### Error-log scraping + email digests

`scripts/log-watch.py` runs every 5 minutes via cron:

```
*/5 * * * * /usr/bin/python3 /home/bot-service/catetin/scripts/log-watch.py >> /home/bot-service/catetin-monitor/log-watch.log 2>&1
```

For both `catetin-api-1` and `deploy-web-1` (gawean's web container), it
runs `docker logs --since <last-scan>`, keeps lines matching
`error|exception|panic|fatal|unhandled` (case-insensitive — simple and a
little over-inclusive on purpose: a false positive costs one noisy
dashboard row, a false negative hides a real crash), appends new matches to
`~/catetin-monitor/error-log.jsonl`, and emails
**ari.decentindonesia@gmail.com** a digest of everything new found in that
run (batched, not one email per line). The `api` container has no Docker
socket access — reading `docker logs` happens on the host via cron, and the
JSONL file is exposed to the container only as a narrow, read-only bind
mount (`docker-compose.prod.yml`) so `internal/admin` can display it.
Verified: the pattern was confirmed to actually match real content in
`deploy-web-1`'s history (23 hits over 7 days, a real Blazor JSInterop
exception among them) before trusting it in production.

Test the email path directly: `python3 ~/catetin/scripts/log-watch.py --test-email`.

## Everyday operations cheat sheet

| Want to... | Run |
| --- | --- |
| Deploy the latest `master` | `~/catetin/scripts/deploy-vps.sh` |
| Check both apps are healthy | `docker ps --format 'table {{.Names}}\t{{.Status}}'` |
| Check resource usage right now | `docker stats --no-stream` |
| Force the Caddy route to reapply | `~/catetin/scripts/reapply-caddy-route.sh` |
| Back up the database right now | `~/catetin/scripts/backup-docker.sh catetin-postgres-1 catetin catetin ~/catetin-backups` |
| Test the monitoring email path | `python3 ~/catetin/scripts/monitor.py --test-email` |
| Read backend logs | `docker compose -f ~/catetin/docker-compose.yml -f ~/catetin/docker-compose.prod.yml logs -f api` |
| Open the admin dashboard | `https://api.catetin.online/admin` (Basic Auth: `ADMIN_USER`/`ADMIN_PASSWORD` from `.env`) |
| Test the error-digest email path | `python3 ~/catetin/scripts/log-watch.py --test-email` |

## Not yet done

- No `restore-docker.sh` companion script yet (see Backups above).
- gawean-management's user count on the admin dashboard is not wired up
  yet — needs a read-only Postgres role created on that app's database and
  `GAWEAN_DATABASE_URL` set in `.env`.
- No signup-location (city/country) data — deliberately skipped for now;
  would need either IP geolocation at registration (a privacy policy
  update) or asking users directly.
- If GitHub billing ever gets fixed, decide whether to switch back to
  Actions-driven deploys or keep this git-pull model (it works, is simpler
  to reason about, and has no billing dependency at all — there's a real
  argument for keeping it either way).
