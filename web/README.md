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
  `passkeysApi`) through TanStack Query. `src/api/http.ts` owns the base
  path, the bearer header, one shared refresh on 401, and error mapping.
  Every response is parsed with zod (`src/api/schemas.ts`).
- Passkeys use the browser's WebAuthn API (`src/lib/webauthn.ts`). The
  backend's RP ID is `catetin.online` and `WEBAUTHN_ORIGINS` must include
  `https://catetin.online`.

## Develop

```bash
npm ci
npm run dev          # http://localhost:5173, API proxied to CATETIN_API
npm test             # vitest (lib + http client)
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
