-- ============================================================================
-- Migration: 033_payment_transaction_authorize_columns.sql
-- Description: Idempotency columns for AuthorizeCollectionActivity (see
--              docs/PMTGW_Backend_Implementation.md §9 — Idempotency).
--
--              PaymentCallbackWorkflow calls beimscollections
--              /v1/collections/authorize (payment_method=ONLINE) once a
--              callback confirms final_status = SUCCESS. A retried activity
--              or a redelivered callback must never fire authorize twice for
--              the same transaction — the activity does
--                UPDATE ... SET authorize_status = 'IN_PROGRESS'
--                WHERE authorize_status IS NULL
--              before calling out, so this column doubles as the guard.
--
-- Schema:      customer_core
-- References:  032_payment_transactions.sql
-- ============================================================================

BEGIN;

SET search_path TO customer_core, public;

ALTER TABLE customer_core.payment_transaction
    ADD COLUMN IF NOT EXISTS authorize_status   VARCHAR(20)
        CHECK (authorize_status IS NULL OR authorize_status IN ('IN_PROGRESS', 'DONE', 'FAILED')),
    ADD COLUMN IF NOT EXISTS authorized_at      TIMESTAMPTZ,
    ADD COLUMN IF NOT EXISTS authorize_response JSONB;

COMMENT ON COLUMN customer_core.payment_transaction.authorize_status IS
    'Guards AuthorizeCollectionActivity from double-firing beimscollections/v1/collections/authorize on a retried activity or redelivered callback. NULL = not yet attempted, IN_PROGRESS = claimed by an in-flight activity, DONE = authorize call succeeded, FAILED = authorize call failed (does not block a future retry).';
COMMENT ON COLUMN customer_core.payment_transaction.authorized_at IS
    'Set when authorize_status transitions to DONE.';
COMMENT ON COLUMN customer_core.payment_transaction.authorize_response IS
    'Raw beimscollections/v1/collections/authorize response, for audit/debugging without a join to payment_gateway_api_log.';

COMMIT;

-- ============================================================================
-- ROLLBACK (manual):
--   ALTER TABLE customer_core.payment_transaction
--     DROP COLUMN IF EXISTS authorize_status,
--     DROP COLUMN IF EXISTS authorized_at,
--     DROP COLUMN IF EXISTS authorize_response;
-- ============================================================================
