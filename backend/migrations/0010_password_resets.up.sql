-- A forgotten-password reset waiting for its phone to be proven: the user
-- sends "RESET <code>" from that number to our WhatsApp number. A row is
-- created for any valid number, registered or not, so starting a reset does
-- not reveal whether an account exists. The new password is stored already
-- hashed; the code and the poll secret only as sha256.
CREATE TABLE password_resets (
    id                UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    phone_e164        TEXT NOT NULL,
    new_password_hash TEXT NOT NULL,
    code_hash         TEXT NOT NULL,
    secret_hash       TEXT NOT NULL,
    attempts          INT NOT NULL DEFAULT 0,
    status            TEXT NOT NULL DEFAULT 'pending' CHECK (status IN ('pending', 'verified', 'completed', 'expired')),
    expires_at        TIMESTAMPTZ NOT NULL,
    verified_at       TIMESTAMPTZ,
    created_at        TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE INDEX idx_password_resets_phone_created ON password_resets(phone_e164, created_at);
