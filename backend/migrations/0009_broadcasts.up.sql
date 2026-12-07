-- Admin broadcasts: an announcement (campaign, new feature) shown as an
-- in-app popup and in the notification list, optionally pushed to browsers.
-- The image is small (checked and re-encoded by the API) and few rows exist,
-- so it lives here rather than in object storage.
CREATE TABLE broadcasts (
    id         UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    title      TEXT NOT NULL CHECK (char_length(title) BETWEEN 1 AND 80),
    body       TEXT NOT NULL CHECK (char_length(body) BETWEEN 1 AND 1000),
    image      BYTEA,
    image_type TEXT CHECK (image_type IN ('image/jpeg', 'image/png')),
    cta_label  TEXT CHECK (char_length(cta_label) <= 30),
    cta_url    TEXT CHECK (char_length(cta_url) <= 500),
    audience   TEXT NOT NULL CHECK (audience IN ('all', 'selected')),
    status     TEXT NOT NULL DEFAULT 'draft' CHECK (status IN ('draft', 'sent')),
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    sent_at    TIMESTAMPTZ,
    expires_at TIMESTAMPTZ,
    CHECK ((image IS NULL) = (image_type IS NULL)),
    CHECK ((cta_label IS NULL) = (cta_url IS NULL)),
    CHECK ((status = 'sent') = (sent_at IS NOT NULL))
);
CREATE INDEX idx_broadcasts_sent_at ON broadcasts(sent_at DESC) WHERE status = 'sent';

-- Recipients of an audience = 'selected' broadcast.
CREATE TABLE broadcast_recipients (
    broadcast_id UUID NOT NULL REFERENCES broadcasts(id) ON DELETE CASCADE,
    user_id      UUID NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    PRIMARY KEY (broadcast_id, user_id)
);
CREATE INDEX idx_broadcast_recipients_user_id ON broadcast_recipients(user_id);

-- A user has seen (opened or dismissed) a broadcast.
CREATE TABLE broadcast_reads (
    broadcast_id UUID NOT NULL REFERENCES broadcasts(id) ON DELETE CASCADE,
    user_id      UUID NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    read_at      TIMESTAMPTZ NOT NULL DEFAULT now(),
    PRIMARY KEY (broadcast_id, user_id)
);
CREATE INDEX idx_broadcast_reads_user_id ON broadcast_reads(user_id);

-- Browser Web Push subscriptions (RFC 8030). The endpoint is a URL on the
-- browser vendor's push service; p256dh and auth are the subscription's
-- public key and auth secret (base64url), needed to encrypt a message.
CREATE TABLE web_push_subscriptions (
    id         UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    user_id    UUID NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    endpoint   TEXT NOT NULL UNIQUE,
    p256dh     TEXT NOT NULL,
    auth       TEXT NOT NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE INDEX idx_web_push_subscriptions_user_id ON web_push_subscriptions(user_id);
