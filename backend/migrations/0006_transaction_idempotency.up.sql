-- Offline-first mobile clients queue transaction creates while offline and
-- replay them once back online. A replay whose first attempt actually reached
-- the server (response lost on a flaky network) must not create a second row,
-- so a create may carry a client-generated Idempotency-Key: the same key in
-- the same workspace always resolves to the same transaction.
-- Nullable + partial index: older clients that send no key are unaffected.
ALTER TABLE transactions ADD COLUMN idempotency_key TEXT;

CREATE UNIQUE INDEX uq_transactions_workspace_idempotency_key
    ON transactions(workspace_id, idempotency_key)
    WHERE idempotency_key IS NOT NULL;
