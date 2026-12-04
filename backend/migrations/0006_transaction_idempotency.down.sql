DROP INDEX IF EXISTS uq_transactions_workspace_idempotency_key;
ALTER TABLE transactions DROP COLUMN IF EXISTS idempotency_key;
