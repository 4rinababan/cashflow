-- WhatsApp AI ledger: admin-managed number registration, a durable inbound
-- queue, short-lived conversation sessions, AI usage metadata and receipt
-- photo bookkeeping. See docs/superpowers/specs/2026-12-04-whatsapp-ai-ledger-design.md
-- section 7.2.

-- One live (pending or active) link per phone number; deactivated rows are
-- kept for history and do not block re-registration.
CREATE TABLE whatsapp_links (
    id                UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    phone_e164        TEXT NOT NULL,
    user_id           UUID NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    workspace_id      UUID NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE,
    default_account_id UUID NOT NULL REFERENCES accounts(id) ON DELETE CASCADE,
    status            TEXT NOT NULL CHECK (status IN ('pending', 'active', 'deactivated')),
    verify_code_hash  TEXT,
    verify_expires_at TIMESTAMPTZ,
    verify_attempts   INT NOT NULL DEFAULT 0,
    created_at        TIMESTAMPTZ NOT NULL DEFAULT now(),
    activated_at      TIMESTAMPTZ,
    deactivated_at    TIMESTAMPTZ
);
CREATE UNIQUE INDEX uq_whatsapp_links_phone_live
    ON whatsapp_links(phone_e164)
    WHERE status IN ('pending', 'active');
CREATE INDEX idx_whatsapp_links_user_id ON whatsapp_links(user_id);
CREATE INDEX idx_whatsapp_links_workspace_id ON whatsapp_links(workspace_id);
CREATE INDEX idx_whatsapp_links_default_account_id ON whatsapp_links(default_account_id);

-- Durable queue + dedupe (wamid UNIQUE). Raw payloads are never stored;
-- body/media_ref/media_url/caption are cleared by the worker when a row
-- reaches done/failed. media_ref is the Meta media id.
CREATE TABLE whatsapp_inbound (
    id           UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    wamid        TEXT NOT NULL UNIQUE,
    from_phone   TEXT NOT NULL,
    kind         TEXT NOT NULL CHECK (kind IN ('text', 'image', 'other')),
    body         TEXT,
    media_ref    TEXT,
    media_url    TEXT,
    caption      TEXT,
    status       TEXT NOT NULL DEFAULT 'pending' CHECK (status IN ('pending', 'processing', 'done', 'failed')),
    attempts     INT NOT NULL DEFAULT 0,
    last_error   TEXT,
    received_at  TIMESTAMPTZ NOT NULL DEFAULT now(),
    processed_at TIMESTAMPTZ
);
CREATE INDEX idx_whatsapp_inbound_status_received_at ON whatsapp_inbound(status, received_at);
CREATE INDEX idx_whatsapp_inbound_from_phone_status ON whatsapp_inbound(from_phone, status);

-- Conversation context, one row per link. last_tx_ids is a list because one
-- message may post up to 5 transactions.
CREATE TABLE whatsapp_sessions (
    link_id     UUID PRIMARY KEY REFERENCES whatsapp_links(id) ON DELETE CASCADE,
    history     JSONB NOT NULL DEFAULT '[]',
    pending     JSONB,
    last_tx_ids JSONB NOT NULL DEFAULT '[]',
    last_tx_at  TIMESTAMPTZ,
    updated_at  TIMESTAMPTZ NOT NULL DEFAULT now(),
    expires_at  TIMESTAMPTZ NOT NULL
);

-- Once-per-24h "not registered" reply rule.
CREATE TABLE whatsapp_unregistered_replies (
    phone_e164      TEXT PRIMARY KEY,
    last_replied_at TIMESTAMPTZ NOT NULL
);

-- Per-AI-call audit row (metadata only) for daily limits and admin stats.
CREATE TABLE ai_usage (
    id         UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    user_id    UUID NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    channel    TEXT NOT NULL CHECK (channel IN ('app', 'whatsapp')),
    kind       TEXT NOT NULL CHECK (kind IN ('text', 'photo')),
    provider   TEXT NOT NULL,
    status     TEXT NOT NULL CHECK (status IN ('ok', 'failed')),
    created_at TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE INDEX idx_ai_usage_user_channel_kind_created_at ON ai_usage(user_id, channel, kind, created_at);

-- Receipt photo metadata. transaction_id is NULL until the photo is attached;
-- deleting a transaction deletes its photo row (and the trigger below leaves
-- a tombstone so the R2 object still gets removed).
CREATE TABLE receipt_photos (
    id                 UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    workspace_id       UUID NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE,
    transaction_id     UUID UNIQUE REFERENCES transactions(id) ON DELETE CASCADE,
    object_key         TEXT NOT NULL,
    content_type       TEXT NOT NULL,
    size_bytes         BIGINT NOT NULL,
    source             TEXT NOT NULL CHECK (source IN ('app', 'whatsapp')),
    created_by_user_id UUID NOT NULL,
    created_at         TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE INDEX idx_receipt_photos_workspace_id ON receipt_photos(workspace_id);

CREATE TABLE receipt_object_tombstones (
    object_key TEXT PRIMARY KEY,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now()
);

-- Any path that removes a photo row (transaction delete, workspace/account
-- cascade, orphan sweep) leaves a tombstone for the sweep to delete the object.
CREATE FUNCTION receipt_photos_tombstone() RETURNS trigger AS $$
BEGIN
    INSERT INTO receipt_object_tombstones (object_key)
    VALUES (OLD.object_key)
    ON CONFLICT DO NOTHING;
    RETURN OLD;
END;
$$ LANGUAGE plpgsql;

CREATE TRIGGER trg_receipt_photos_tombstone
    AFTER DELETE ON receipt_photos
    FOR EACH ROW EXECUTE FUNCTION receipt_photos_tombstone();

ALTER TABLE transactions
    ADD COLUMN source TEXT NOT NULL DEFAULT 'app' CHECK (source IN ('app', 'whatsapp'));

-- At most one in-flight message per sender, enforced by the database so two
-- workers can never process the same phone concurrently.
CREATE UNIQUE INDEX uq_whatsapp_inbound_phone_processing
    ON whatsapp_inbound(from_phone)
    WHERE status = 'processing';
