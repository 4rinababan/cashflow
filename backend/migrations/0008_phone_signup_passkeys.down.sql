DROP INDEX IF EXISTS idx_workspace_invites_phone;
ALTER TABLE workspace_invites DROP COLUMN IF EXISTS phone_e164;
DROP TABLE IF EXISTS passkey_ceremonies;
DROP TABLE IF EXISTS passkey_credentials;
DROP TABLE IF EXISTS signup_requests;
ALTER TABLE users DROP CONSTRAINT IF EXISTS users_phone_e164_key;
ALTER TABLE users DROP COLUMN IF EXISTS phone_e164;
