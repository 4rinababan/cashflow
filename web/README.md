# Catetin web

The site at `https://catetin.online`: a public landing page (`/`) and the
signed-in app (`/app`). React 19, TypeScript, Vite, React Router, TanStack
Query, Tailwind. Online only; offline use is the Android app's job.

## How it talks to the API

- The app calls the API on its **own origin** under `/api`. In production
  the shared Caddy strips `/api` and forwards to `catetin-api-1`
  (`../catetin-caddy-route.json`); in development Vite's proxy does the same
  (`vite.config.ts`, target `CATETIN_API`, default `http://localhost:8080`).
  Same origin means no CORS configuration anywhere.
- Every request sends `X-Catetin-Client: web`. With that header the API puts
  the refresh token in a `__Host-catetin_rt` cookie (HttpOnly, Secure,
  SameSite=Strict) instead of the response body, and reads it from there on
  `/auth/refresh` and `/auth/logout` (`backend/internal/auth/webcookie.go`).
  Script never sees the refresh token. The 15-minute access token is kept
  in memory only; a reload gets a fresh one from the cookie.
- Components never call `fetch`. They use the typed services in
  `src/api/` (`authApi`, `ledgerApi`, `reportsApi`, `workspacesApi`,
  `passkeysApi`, `receiptsApi`) through TanStack Query. `src/api/http.ts` owns the base
  path, the bearer header, one shared refresh on 401, and error mapping.
  Every response is parsed with zod (`src/api/schemas.ts`). A `FormData`
  body is sent as multipart (the receipt photo upload).
- Receipt scan (`/app/scan`, `src/pages/app/Scan.tsx`): camera or gallery
  picker, the photo is shrunk to a JPEG of at most 2000 px in the browser
  (`src/lib/image.ts`), sent to `POST /receipts/scan`, and the AI draft opens
  in the normal transaction form. Nothing is saved until the user presses
  Simpan; the saved transaction carries the receipt photo.
- Broadcasts from the admin (`src/pages/app/broadcasts.tsx`): a bell with an
  unread count in the header, the inbox at `/app/notifikasi`, and a popup for
  the newest unread one once per app load. Button links go through
  `ctaTarget` in `src/api/notifications.ts`: `/app/...` stays in the app,
  `https://` opens a new tab with `noopener`, anything else is dropped.
- Web Push (`src/lib/push.ts`, `public/sw.js`): the user turns it on in
  Notifikasi. The service worker only shows notifications and opens
  `/app/notifikasi` on click; it caches nothing. nginx serves `/sw.js` with
  `no-cache` so a new version is picked up at once.
- The splash (`src/components/Splash.tsx`) shows the Ryuga Solusindo logo,
  then Catetin, once per browser session; a tap skips it and "reduce motion"
  turns the light sweep off.
- Password fields use `PasswordField` (`src/components/ui.tsx`) with a
  show/hide eye button. `/lupa-password` resets a forgotten password with a
  `RESET <code>` WhatsApp message (the same wait screen as signup,
  `src/pages/WhatsAppVerify.tsx`); the profile menu has "Ganti kata sandi".
- Look: on phones (below Tailwind's `md`, 768 px) the app copies the Android
  app: a blue gradient page header with a rounded bottom (`PageHeader` in
  `src/components/ui.tsx`), a bottom bar Beranda · Transaksi · scan ·
  Laporan · Akun with a raised round scan button, and the profile as a menu.
  From `md` up the same pages sit beside a sidebar. Icons are Material Icons
  Round (Apache-2.0), the Android app's icon font, self-hosted as
  `public/fonts/material-icons-round.woff2` and subset to the glyphs listed
  in `glyphs` in `src/components/ui.tsx`. To add an icon, add its code point
  there and regenerate the subset from the Android app's
  `Resources/Fonts/MaterialIconsRound-Regular.otf` with fonttools:
  `pyftsubset MaterialIconsRound-Regular.otf --unicodes=<all code points>
  --flavor=woff2 --layout-features='' --no-hinting
  --output-file=public/fonts/material-icons-round.woff2`.
- Passkeys use the browser's WebAuthn API (`src/lib/webauthn.ts`). The
  backend's RP ID is `catetin.online` and `WEBAUTHN_ORIGINS` must include
  `https://catetin.online`.

## Develop

```bash
npm ci
npm run dev          # http://localhost:5173, API proxied to CATETIN_API
npm test             # vitest (lib, http client, scan)
npm run build        # typecheck + production build to dist/
```

On Windows run vitest from a path with an upper-case drive letter
(`C:\...`): from `c:\...` it fails with "Vitest failed to find the runner".

For passkeys against a local backend set `WEBAUTHN_RP_ID=localhost` and
`WEBAUTHN_ORIGINS=http://localhost:5173` (or `:4173` for `npm run preview`).

## Deploy

`Dockerfile` builds the static files and serves them from
`nginxinc/nginx-unprivileged` on port 8080 as a non-root user, with the
security headers in `security-headers.conf` (strict CSP without inline
script or style, HSTS, `frame-ancestors 'none'`). In production the
container is `catetin-web-1`, read-only with a tmpfs `/tmp`, no published
port; see `docs/ops/production-deployment.md`.
