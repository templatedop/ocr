-- ============================================================================
-- Migration: 042_payment_transaction_authorize_success.sql
-- Description: A direct, queryable answer to "did the beimscollections
--              authorize API actually succeed for this payment?", plus the
--              bookkeeping needed to re-initiate the authorize workflow for a
--              payment where it did not.
--
--              Migration 033 gave payment_transaction an authorize_status
--              column, but that column's job is to be a CLAIM: it goes
--              NULL -> IN_PROGRESS the moment an activity decides to call out,
--              before any call is made. It answers "has someone started?", not
--              "did it work". Two consequences this migration addresses:
--
--              1. authorize_success is the outcome flag. Written TRUE only by
--                 MarkAuthorizeDone, i.e. only once beimscollections has
--                 actually returned success. Anything else — never attempted,
--                 claimed by an activity that then crashed, called and refused
--                 — leaves it FALSE. This is what
--                 PaymentTransactionRepository.IsAuthorizeSuccessful reads, and
--                 what the sbiepay-status-check handler consults before
--                 (re)starting PaymentAuthorizeWorkflow for a SUCCESS payment.
--
--              2. authorize_claimed_at makes a stale claim recoverable. Before
--                 this, a worker that died between ClaimAuthorize and
--                 MarkAuthorizeDone left the row at IN_PROGRESS forever, and
--                 ClaimAuthorize's "WHERE authorize_status IS NULL" meant no
--                 later attempt could ever take it: a collected payment that
--                 is never authorized, with nothing in the schema able to
--                 notice. ClaimAuthorize now also claims FAILED rows and
--                 IN_PROGRESS rows whose claim is older than
--                 pmtgw.authorize.staleafter, which needs a claim timestamp —
--                 authorized_at only exists once the row reaches DONE.
--
--              authorize_workflow_id records which Temporal execution owns the
--              current claim. The workflow ID is deterministic
--              (pmtgw-authorize-<transaction_id>-<indent_id>), so this is not
--              needed to FIND the workflow; it is there so an operator looking
--              at a stuck row can go straight to the execution that stalled,
--              and so a re-claim after a stale IN_PROGRESS records which run
--              superseded which.
--
-- Schema:      customer_core
-- References:  032_payment_transactions.sql, 033_payment_transaction_authorize_columns.sql
-- ============================================================================

BEGIN;

SET search_path TO customer_core, public;

ALTER TABLE customer_core.payment_transaction
    ADD COLUMN IF NOT EXISTS authorize_success     BOOLEAN NOT NULL DEFAULT FALSE,
    ADD COLUMN IF NOT EXISTS authorize_workflow_id VARCHAR(120),
    ADD COLUMN IF NOT EXISTS authorize_claimed_at  TIMESTAMPTZ;

COMMENT ON COLUMN customer_core.payment_transaction.authorize_success IS
    'TRUE only when beimscollections /v1/collections/authorize returned success for this transaction (written by MarkAuthorizeDone). Distinct from authorize_status, which is a claim marker set BEFORE the call is made. Read via PaymentTransactionRepository.IsAuthorizeSuccessful; a SUCCESS payment with authorize_success = FALSE is one whose collection still has to be authorized.';
COMMENT ON COLUMN customer_core.payment_transaction.authorize_workflow_id IS
    'Temporal workflow execution ID holding the current authorize claim (pmtgw-authorize-<transaction_id>-<indent_id>). Recorded by ClaimAuthorize so a stuck row points at the execution that stalled.';
COMMENT ON COLUMN customer_core.payment_transaction.authorize_claimed_at IS
    'When authorize_status was last set to IN_PROGRESS. Lets ClaimAuthorize re-claim a row whose claiming worker died (claim older than pmtgw.authorize.staleafter) instead of leaving it locked forever.';

-- Backfill: rows already authorized under migration 033 are successes. Guarded
-- so re-running this migration cannot flip a row that has since been reset.
UPDATE customer_core.payment_transaction
   SET authorize_success = TRUE
 WHERE authorize_status = 'DONE'
   AND authorize_success = FALSE;

-- Rows sitting at IN_PROGRESS from before this migration have no claim
-- timestamp, so the staleness test below would never fire for them and they
-- would stay locked. Date the claim from authorized_at/updated_at so the first
-- staleness sweep can reclaim them.
UPDATE customer_core.payment_transaction
   SET authorize_claimed_at = COALESCE(authorized_at, updated_at, created_at)
 WHERE authorize_status = 'IN_PROGRESS'
   AND authorize_claimed_at IS NULL;

-- Finding the payments that were collected but never authorized is the query
-- this whole migration exists to serve, so index exactly that set. Partial, so
-- it stays small: the overwhelming majority of rows are either not SUCCESS or
-- already authorized.
CREATE INDEX IF NOT EXISTS idx_payment_transaction_unauthorized_success
    ON customer_core.payment_transaction (final_status, authorize_success, created_at)
 WHERE final_status = 'SUCCESS' AND authorize_success = FALSE;

COMMIT;

-- ============================================================================
-- ROLLBACK (manual):
--   DROP INDEX IF EXISTS customer_core.idx_payment_transaction_unauthorized_success;
--   ALTER TABLE customer_core.payment_transaction
--     DROP COLUMN IF EXISTS authorize_success,
--     DROP COLUMN IF EXISTS authorize_workflow_id,
--     DROP COLUMN IF EXISTS authorize_claimed_at;
-- ============================================================================
