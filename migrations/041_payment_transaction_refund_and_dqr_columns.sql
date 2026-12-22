-- ============================================================================
-- Migration: 041_payment_transaction_refund_and_dqr_columns.sql
-- Description: Closes the gaps between customer_core.payment_transaction (as
--              built by 032/033) and the PMTGW integration document:
--
--                A. Section 7 — "Data to be streamed to Payment Gateway
--                   application for refund processing". None of the refund
--                   eligibility/processing fields existed; the streamed row
--                   could not be assembled at all.
--                B. Section 6 — SBI DQR (Dynamic QR). gateway = 'SBIDQR' was
--                   already allowed, but there was nowhere to store the
--                   qr_string returned by Indent Creation, payment_mode
--                   rejected 'DQR', and indent_status could not express the
--                   'Signed QR Generated' state.
--                C. Width/values corrections: rrn was VARCHAR(12) (Section 3's
--                   "max 12") while Section 7's streaming DDL declares
--                   varchar(20).
--
--              Note on service_rendered_state vs service_rendered_status:
--              032 added the BOOLEAN service_rendered_status from Section 5.
--              Section 7 additionally requires a 3-valued
--              service_rendered_state (RENDERED / NOT_RENDERED / PARTIAL) —
--              partial fulfilment cannot be represented by the boolean, and
--              partial fulfilment is exactly what drives a PARTIAL refund.
--              BOTH are kept: the boolean stays the Section 5 streaming flag,
--              the varchar carries the Section 7 detail. Keep them consistent
--              in the application layer (RENDERED => TRUE, NOT_RENDERED =>
--              FALSE, PARTIAL => FALSE, since a partially rendered service is
--              refund-eligible).
--
--              Amount precision follows Section 7's numeric(18,2) for the
--              refund columns. This is deliberately wider than 032's
--              indent_amount NUMERIC(14,2); do not narrow it to match, the
--              PG's streamed contract is 18,2.
--
--              Columns marked "-- will be updated by PG team" in Section 7
--              (is_refund_processed, refund_processed_at,
--              is_subsequent_refund_processed, subsequent_refund_processed_at)
--              are written back by the Payment Gateway, not by this service.
--              They are nullable with no default so that "not yet processed"
--              and "processed as false" stay distinguishable.
--
-- Schema:      customer_core
-- References:  032_payment_transactions.sql, 033_payment_transaction_authorize_columns.sql,
--              PG_Integration_Document (Sections 5, 6, 7),
--              docs/PMTGW_Backend_Implementation.md §10 (Kafka streaming)
-- ============================================================================

BEGIN;

SET search_path TO customer_core, public;

-- ---------------------------------------------------------------------------
-- A. Section 7 — contact details for refund communication
-- ---------------------------------------------------------------------------
ALTER TABLE customer_core.payment_transaction
    ADD COLUMN IF NOT EXISTS mobile_number      VARCHAR(15),
    ADD COLUMN IF NOT EXISTS email_id           VARCHAR(255),
    ADD COLUMN IF NOT EXISTS reference_number   TEXT;

COMMENT ON COLUMN customer_core.payment_transaction.mobile_number IS
    'Customer mobile, streamed to PG for SMS on refund initiation/processing (Section 7).';
COMMENT ON COLUMN customer_core.payment_transaction.email_id IS
    'Customer email, optional, streamed to PG for refund communication (Section 7).';
COMMENT ON COLUMN customer_core.payment_transaction.reference_number IS
    'Free-form bank/PSP reference carried in the Section 7 stream, distinct from rrn/arn/bank_transaction_id/cin.';

-- ---------------------------------------------------------------------------
-- A. Section 7 — service rendered detail
-- ---------------------------------------------------------------------------
ALTER TABLE customer_core.payment_transaction
    ADD COLUMN IF NOT EXISTS service_rendered_state   VARCHAR(12)
        CHECK (service_rendered_state IS NULL
               OR service_rendered_state IN ('RENDERED','NOT_RENDERED','PARTIAL')),
    ADD COLUMN IF NOT EXISTS service_rendered_amount  NUMERIC(18,2)
        CHECK (service_rendered_amount IS NULL OR service_rendered_amount >= 0);

COMMENT ON COLUMN customer_core.payment_transaction.service_rendered_state IS
    'RENDERED / NOT_RENDERED / PARTIAL (Section 7). Finer grained than the Section 5 boolean service_rendered_status; PARTIAL maps to service_rendered_status = FALSE because a partially rendered service is refund-eligible.';
COMMENT ON COLUMN customer_core.payment_transaction.service_rendered_amount IS
    'How much of the collected amount corresponds to service actually delivered (Section 7).';

-- ---------------------------------------------------------------------------
-- A. Section 7 — refund eligibility, first attempt
-- ---------------------------------------------------------------------------
ALTER TABLE customer_core.payment_transaction
    ADD COLUMN IF NOT EXISTS eligible_refund_amount       NUMERIC(18,2)
        CHECK (eligible_refund_amount IS NULL OR eligible_refund_amount >= 0),
    ADD COLUMN IF NOT EXISTS previously_refunded_amount   NUMERIC(18,2) NOT NULL DEFAULT 0
        CHECK (previously_refunded_amount >= 0),
    ADD COLUMN IF NOT EXISTS remaining_refundable_amount  NUMERIC(18,2)
        CHECK (remaining_refundable_amount IS NULL OR remaining_refundable_amount >= 0),
    ADD COLUMN IF NOT EXISTS is_refund_eligible           BOOLEAN,
    ADD COLUMN IF NOT EXISTS refund_type                  VARCHAR(10)
        CHECK (refund_type IS NULL OR refund_type IN ('FULL','PARTIAL')),
    ADD COLUMN IF NOT EXISTS refund_amount                NUMERIC(18,2)
        CHECK (refund_amount IS NULL OR refund_amount >= 0),
    ADD COLUMN IF NOT EXISTS refund_remarks               TEXT,
    ADD COLUMN IF NOT EXISTS is_refund_processed          BOOLEAN,
    ADD COLUMN IF NOT EXISTS refund_processed_at          TIMESTAMPTZ;

COMMENT ON COLUMN customer_core.payment_transaction.eligible_refund_amount IS
    'Refund amount this application team proposes as eligible (Section 7).';
COMMENT ON COLUMN customer_core.payment_transaction.previously_refunded_amount IS
    'Amount already refunded against this transaction, if any. NOT NULL DEFAULT 0 per Section 7.';
COMMENT ON COLUMN customer_core.payment_transaction.remaining_refundable_amount IS
    'Derived: eligible_refund_amount - previously_refunded_amount (Section 7).';
COMMENT ON COLUMN customer_core.payment_transaction.is_refund_eligible IS
    'True/False — whether this transaction qualifies for the first refund attempt (Section 7).';
COMMENT ON COLUMN customer_core.payment_transaction.refund_type IS
    'FULL / PARTIAL (Section 7).';
COMMENT ON COLUMN customer_core.payment_transaction.refund_amount IS
    'Exact amount to be refunded, derived from the amount columns above (Section 7).';
COMMENT ON COLUMN customer_core.payment_transaction.refund_remarks IS
    'Optional remarks from this team accompanying the refund request (Section 7).';
COMMENT ON COLUMN customer_core.payment_transaction.is_refund_processed IS
    'Written back by the PG team once the refund is processed. NULL = not yet attempted (Section 7).';
COMMENT ON COLUMN customer_core.payment_transaction.refund_processed_at IS
    'Written back by the PG team when the refund completes (Section 7).';

-- ---------------------------------------------------------------------------
-- A. Section 7 — refund eligibility, one additional attempt only
-- ---------------------------------------------------------------------------
ALTER TABLE customer_core.payment_transaction
    ADD COLUMN IF NOT EXISTS is_subsequent_refund_eligible   BOOLEAN,
    ADD COLUMN IF NOT EXISTS subsequent_refund_type          VARCHAR(10)
        CHECK (subsequent_refund_type IS NULL OR subsequent_refund_type = 'PARTIAL'),
    ADD COLUMN IF NOT EXISTS subsequent_refund_amount        NUMERIC(18,2)
        CHECK (subsequent_refund_amount IS NULL OR subsequent_refund_amount >= 0),
    ADD COLUMN IF NOT EXISTS subsequent_refund_remarks       TEXT,
    ADD COLUMN IF NOT EXISTS is_subsequent_refund_processed  BOOLEAN,
    ADD COLUMN IF NOT EXISTS subsequent_refund_processed_at  TIMESTAMPTZ;

COMMENT ON COLUMN customer_core.payment_transaction.is_subsequent_refund_eligible IS
    'True/False — Section 7 allows exactly ONE additional refund attempt beyond the first.';
COMMENT ON COLUMN customer_core.payment_transaction.subsequent_refund_type IS
    'PARTIAL only — Section 7 lists no FULL option for the subsequent attempt.';
COMMENT ON COLUMN customer_core.payment_transaction.subsequent_refund_amount IS
    'Exact amount for the one additional refund attempt (Section 7).';
COMMENT ON COLUMN customer_core.payment_transaction.subsequent_refund_remarks IS
    'Optional remarks from this team for the subsequent refund request (Section 7).';
COMMENT ON COLUMN customer_core.payment_transaction.is_subsequent_refund_processed IS
    'Written back by the PG team (Section 7).';
COMMENT ON COLUMN customer_core.payment_transaction.subsequent_refund_processed_at IS
    'Written back by the PG team (Section 7).';

-- ---------------------------------------------------------------------------
-- B. Section 6 — SBI DQR (Dynamic QR)
-- ---------------------------------------------------------------------------
ALTER TABLE customer_core.payment_transaction
    ADD COLUMN IF NOT EXISTS qr_string TEXT;

COMMENT ON COLUMN customer_core.payment_transaction.qr_string IS
    'Base64-encoded signed UPI QR payload returned by Indent Creation when gateway = SBIDQR (Section 6.3). TEXT, not VARCHAR(255) — it is a signed payload, not an identifier. Base64-decode to the upi:// intent string before rendering. Never returned to a client that did not create the indent.';

-- payment_mode must accept 'DQR' (Section 6.2 mandates payment_mode = DQR).
-- The 032 constraint was declared inline, so PostgreSQL named it
-- payment_transaction_payment_mode_check. Drop both that and the explicit name
-- in case an environment already carries a renamed variant, then re-add under
-- an explicit, stable name.
ALTER TABLE customer_core.payment_transaction
    DROP CONSTRAINT IF EXISTS payment_transaction_payment_mode_check,
    DROP CONSTRAINT IF EXISTS chk_payment_txn_payment_mode;

ALTER TABLE customer_core.payment_transaction
    ADD CONSTRAINT chk_payment_txn_payment_mode
    CHECK (payment_mode IN ('BQR','UPI','UPIN','CC','DC','NB','NEFT','DQR','ALL'));

-- indent_status must be able to express the DQR-specific state. PMTGW returns
-- indent_status = 'Signed QR Generated' for a DQR indent; it is a distinct
-- state from CREATED (a QR has been issued and is awaiting a scan, with no
-- checkout redirect involved), so reconciliation should be able to see it
-- rather than have it flattened into CREATED.
ALTER TABLE customer_core.payment_transaction
    DROP CONSTRAINT IF EXISTS payment_transaction_indent_status_check,
    DROP CONSTRAINT IF EXISTS chk_payment_txn_indent_status;

ALTER TABLE customer_core.payment_transaction
    ADD CONSTRAINT chk_payment_txn_indent_status
    CHECK (indent_status IN ('INITIATED','CREATED','SIGNED_QR_GENERATED','FAILED'));

COMMENT ON COLUMN customer_core.payment_transaction.indent_status IS
    'INITIATED = row written before calling PMTGW; CREATED = PG accepted, indent_id issued; SIGNED_QR_GENERATED = DQR indent accepted with a signed QR (PMTGW''s "Signed QR Generated", normalised); FAILED = the create call itself failed.';

-- ---------------------------------------------------------------------------
-- C. Width correction — rrn
-- Section 3 documents rrn as max 12, but Section 7's streaming DDL declares
-- rrn character varying(20). Widen to 20 so a longer RRN cannot fail the
-- callback insert; widening a varchar does not rewrite the table.
-- ---------------------------------------------------------------------------
ALTER TABLE customer_core.payment_transaction
    ALTER COLUMN rrn TYPE VARCHAR(20);

COMMENT ON COLUMN customer_core.payment_transaction.rrn IS
    'Retrieval Reference Number. Widened to 20 to match Section 7''s streaming DDL (Section 3 documents 12).';

-- ---------------------------------------------------------------------------
-- Indexes supporting the refund pipeline
-- ---------------------------------------------------------------------------

-- Rows this team has marked eligible but the PG has not processed yet — the
-- outbound refund-streaming query.
CREATE INDEX IF NOT EXISTS idx_payment_txn_refund_pending
    ON customer_core.payment_transaction (final_status, is_refund_eligible)
    WHERE final_status = 'SUCCESS'
      AND is_refund_eligible = TRUE
      AND is_refund_processed IS NOT TRUE;

-- The one permitted additional attempt.
CREATE INDEX IF NOT EXISTS idx_payment_txn_subsequent_refund_pending
    ON customer_core.payment_transaction (is_subsequent_refund_eligible)
    WHERE is_subsequent_refund_eligible = TRUE
      AND is_subsequent_refund_processed IS NOT TRUE;

-- Section 5 streaming backlog: fulfilment decided, not yet streamed to PG.
CREATE INDEX IF NOT EXISTS idx_payment_txn_unstreamed
    ON customer_core.payment_transaction (service_rendered_status)
    WHERE streamed_to_pg_at IS NULL
      AND service_rendered_status IS NOT NULL;

COMMIT;

-- ============================================================================
-- OPTIONAL, NOT APPLIED ABOVE — duplicate INITIATED rows
--
-- uk_payment_txn_indent UNIQUE (transaction_id, indent_id) does not constrain
-- anything while indent_id IS NULL, so a retried Indent Creation can leave
-- several INITIATED rows for one transaction_id. Check first:
--
--   SELECT transaction_id, COUNT(*)
--     FROM customer_core.payment_transaction
--    WHERE indent_id IS NULL
--    GROUP BY transaction_id HAVING COUNT(*) > 1;
--
-- If that returns nothing and transaction_id is genuinely generated fresh per
-- Pay click (it is, in the customer portal — see pp-payment.js
-- generateTransactionId), this makes the retry case fail loudly instead of
-- silently duplicating:
--
--   CREATE UNIQUE INDEX CONCURRENTLY uq_payment_txn_pending
--       ON customer_core.payment_transaction (transaction_id)
--       WHERE indent_id IS NULL;
--
-- Left out of the transaction above deliberately: CONCURRENTLY cannot run
-- inside BEGIN/COMMIT, and any caller that reuses a transaction_id after a
-- failed create would start erroring on deploy.
-- ============================================================================

-- ============================================================================
-- ROLLBACK (manual):
--   ALTER TABLE customer_core.payment_transaction
--     DROP COLUMN IF EXISTS mobile_number,
--     DROP COLUMN IF EXISTS email_id,
--     DROP COLUMN IF EXISTS reference_number,
--     DROP COLUMN IF EXISTS service_rendered_state,
--     DROP COLUMN IF EXISTS service_rendered_amount,
--     DROP COLUMN IF EXISTS eligible_refund_amount,
--     DROP COLUMN IF EXISTS previously_refunded_amount,
--     DROP COLUMN IF EXISTS remaining_refundable_amount,
--     DROP COLUMN IF EXISTS is_refund_eligible,
--     DROP COLUMN IF EXISTS refund_type,
--     DROP COLUMN IF EXISTS refund_amount,
--     DROP COLUMN IF EXISTS refund_remarks,
--     DROP COLUMN IF EXISTS is_refund_processed,
--     DROP COLUMN IF EXISTS refund_processed_at,
--     DROP COLUMN IF EXISTS is_subsequent_refund_eligible,
--     DROP COLUMN IF EXISTS subsequent_refund_type,
--     DROP COLUMN IF EXISTS subsequent_refund_amount,
--     DROP COLUMN IF EXISTS subsequent_refund_remarks,
--     DROP COLUMN IF EXISTS is_subsequent_refund_processed,
--     DROP COLUMN IF EXISTS subsequent_refund_processed_at,
--     DROP COLUMN IF EXISTS qr_string;
--   ALTER TABLE customer_core.payment_transaction
--     DROP CONSTRAINT IF EXISTS chk_payment_txn_payment_mode,
--     DROP CONSTRAINT IF EXISTS chk_payment_txn_indent_status;
--   ALTER TABLE customer_core.payment_transaction
--     ADD CONSTRAINT payment_transaction_payment_mode_check
--       CHECK (payment_mode IN ('BQR','UPI','UPIN','CC','DC','NB','NEFT','ALL')),
--     ADD CONSTRAINT payment_transaction_indent_status_check
--       CHECK (indent_status IN ('INITIATED','CREATED','FAILED'));
--   ALTER TABLE customer_core.payment_transaction ALTER COLUMN rrn TYPE VARCHAR(12);
--   DROP INDEX IF EXISTS customer_core.idx_payment_txn_refund_pending;
--   DROP INDEX IF EXISTS customer_core.idx_payment_txn_subsequent_refund_pending;
--   DROP INDEX IF EXISTS customer_core.idx_payment_txn_unstreamed;
-- ============================================================================
