-- Phone number becomes the primary identity (verified over WhatsApp at
-- signup); email is optional. SET NOT NULL fails on a database that still has
-- users without a phone: production was reset for the Catetin launch, and a
-- dev database must be recreated.
ALTER TABLE users ADD COLUMN phone_e164 TEXT;
ALTER TABLE users ALTER COLUMN phone_e164 SET NOT NULL;
ALTER TABLE users ADD CONSTRAINT users_phone_e164_key UNIQUE (phone_e164);
ALTER TABLE users ALTER COLUMN email DROP NOT NULL; -- UNIQUE still applies to non-NULL values

-- A signup waiting for its phone to be proven: the user sends
-- "DAFTAR <code>" from that number to our WhatsApp number. The password is
-- stored already hashed; the code and the poll secret only as sha256.
CREATE TABLE signup_requests (
    id            UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    phone_e164    TEXT NOT NULL,
    display_name  TEXT NOT NULL,
    email         TEXT,
    password_hash TEXT NOT NULL,
    code_hash     TEXT NOT NULL,
    secret_hash   TEXT NOT NULL,
    attempts      INT NOT NULL DEFAULT 0,
    status        TEXT NOT NULL DEFAULT 'pending' CHECK (status IN ('pending', 'verified', 'completed', 'expired')),
    expires_at    TIMESTAMPTZ NOT NULL,
    verified_at   TIMESTAMPTZ,
    created_at    TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE INDEX idx_signup_requests_phone_created ON signup_requests(phone_e164, created_at);

-- WebAuthn (passkey) credentials. data is the library's credential record
-- (public key, sign count, flags) as JSON; credential_id is indexed for login.
CREATE TABLE passkey_credentials (
    id            UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    user_id       UUID NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    credential_id BYTEA NOT NULL UNIQUE,
    data          JSONB NOT NULL,
    name          TEXT NOT NULL DEFAULT '',
    created_at    TIMESTAMPTZ NOT NULL DEFAULT now(),
    last_used_at  TIMESTAMPTZ
);
CREATE INDEX idx_passkey_credentials_user_id ON passkey_credentials(user_id);

-- Server-side WebAuthn ceremony state (challenge), single use, short-lived.
CREATE TABLE passkey_ceremonies (
    id         UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    user_id    UUID REFERENCES users(id) ON DELETE CASCADE,
    kind       TEXT NOT NULL CHECK (kind IN ('register', 'login')),
    data       JSONB NOT NULL,
    expires_at TIMESTAMPTZ NOT NULL
);

-- Workspace invites are addressed to a phone number and accepted in the app
-- by the account with that number; nothing is emailed any more.
ALTER TABLE workspace_invites ADD COLUMN phone_e164 TEXT;
ALTER TABLE workspace_invites ALTER COLUMN email DROP NOT NULL;
ALTER TABLE workspace_invites ALTER COLUMN token_hash DROP NOT NULL;
CREATE INDEX idx_workspace_invites_phone ON workspace_invites(phone_e164) WHERE accepted_at IS NULL;
