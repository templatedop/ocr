-- ============================================================================
-- Migration: 032_payment_transactions.sql
-- Description: PMTGW (unified Payment Gateway) integration — tables to track
--              indents created against the PG, their transaction/status
--              lifecycle, callback acknowledgements, and the service-rendered
--              flag used for PG-driven auto-refund streaming.
--
--              Flow (see PMTGW_Integration_Doc_09012025):
--                1. Indent Creation -> INSERT row BEFORE calling PMTGW,
--                   indent_status = 'INITIATED'. On a successful PG response,
--                   UPDATE indent_id / indent_status = 'CREATED'. On a failed
--                   call (timeout, non-201, network error — no indent_id ever
--                   issued), UPDATE indent_status = 'FAILED' + failure_reason.
--                   Inserting before the outbound call (rather than only on
--                   success) guarantees every attempt — including ones that
--                   never got a PG response — has a durable row, not just a
--                   payment_gateway_api_log entry.
--                2. Payment Checkout -> customer redirected to PG (no DB write)
--                3. Callback / Status Check -> UPDATE status + amount +
--                   identifiers (rrn/arn/bank_transaction_id/cin) + ack fields.
--                   final_status = 'FAILED' (PSP decline etc.) also lands here,
--                   with the PG's reason in sub_status/status_description and
--                   failure_reason mirrored for quick access without a join.
--                5. Service Rendered Status -> UPDATE service_rendered_status
--                   once the application confirms fulfillment; PG streams rows
--                   where final_status = SUCCESS AND service_rendered_status = FALSE
--                   for auto-refund processing.
--
--              A transaction is uniquely identified by the composite key
--              (transaction_id, indent_id) per the integration doc's "Key
--              Observations" — enforced below via a UNIQUE constraint.
--
--              Enum-like fields (gateway, payment_channel, payment_mode,
--              platform, authtype, final_status) use VARCHAR + CHECK rather
--              than native ENUM types, following the ALTERNATIVE pattern in
--              031_bank_detail_channels.sql — avoids the non-transactional
--              ALTER TYPE ADD VALUE dance for a gateway-defined value list that
--              may grow as new PG channels/modes are onboarded.
--
-- Schema:      customer_core
-- References:  PMTGW_Integration_Doc_09012025.md, 030_bank_detail_nfs.sql
--              (update_timestamp() trigger fn reused below)
-- ============================================================================

BEGIN;

SET search_path TO customer_core, public;

-- ---------------------------------------------------------------------------
-- TABLE: customer_core.payment_transaction
-- One row per indent. Created at indent-creation time; updated by the
-- callback handler (primary path) or the status-check reconciliation job
-- (exceptional path only — PG must NOT be polled routinely).
-- ---------------------------------------------------------------------------
CREATE TABLE IF NOT EXISTS customer_core.payment_transaction (
    id                            BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY,

    -- Indent Creation request fields ----------------------------------------
    application_id                BIGINT                      NOT NULL,
    transaction_id                VARCHAR(30)                 NOT NULL,
    transaction_note              VARCHAR(255)                NOT NULL,
    facility_id                   VARCHAR(50)                 NOT NULL,
    user_id                       VARCHAR(50)                 NOT NULL,

    -- gateway_params (SBIPOS-specific; NULL when not applicable)
    gw_pincode                    VARCHAR(6),
    gw_counter_number             VARCHAR(5),
    gw_shift_number                VARCHAR(5),

    -- app_params — free-form key/value bag specific to the calling app
    app_params                    JSONB                       DEFAULT '{}',

    product_id                    VARCHAR(100)                NOT NULL,
    account_head                  JSONB                       DEFAULT '{}',
    gstbreakup                    VARCHAR(255),
    authtype                      VARCHAR(20)
        CHECK (authtype IS NULL OR authtype IN ('CUSTOM','PASSWORD','BIOMETRIC','OTP')),
    platform                      VARCHAR(20)                 NOT NULL
        CHECK (platform IN ('INTERNAL','EXTERNAL','MOBILE','WEB','KIOSK')),
    network_address                INET,
    gateway                        VARCHAR(20)                 NOT NULL
        CHECK (gateway IN ('SBIEPAY','SBIPOS','SBIDQR')),
    payment_channel                VARCHAR(20)                 NOT NULL
        CHECK (payment_channel IN ('UPI','CARD','NB','NETBANKING','NEFT','ALL')),
    payment_mode                   VARCHAR(20)                 NOT NULL
        CHECK (payment_mode IN ('BQR','UPI','UPIN','CC','DC','NB','NEFT','ALL')),

    -- Indent Creation response fields ---------------------------------------
    indent_id                      VARCHAR(30),
    indent_amount                  NUMERIC(14,2)                NOT NULL CHECK (indent_amount > 0),
    -- INITIATED = row written before calling PMTGW; CREATED = PG accepted and
    -- returned indent_id; FAILED = the create call itself failed (no indent_id).
    indent_status                  VARCHAR(20)                  NOT NULL DEFAULT 'INITIATED'
        CHECK (indent_status IN ('INITIATED','CREATED','FAILED')),
    indent_created_at              TIMESTAMPTZ,

    -- Populated on ANY failure — indent-creation failure (indent_status =
    -- FAILED) or a post-checkout payment failure (final_status = FAILED) —
    -- so the UI/reconciliation queries don't need to join payment_gateway_api_log
    -- for the common case.
    failure_reason                 VARCHAR(255),

    -- Status Check / Callback response fields --------------------------------
    transaction_processed_amount   NUMERIC(14,2),
    currency                       VARCHAR(3)                   DEFAULT 'INR',

    indent_status_details          VARCHAR(20),
    interim_status                 VARCHAR(20),
    final_status                   VARCHAR(20)
        CHECK (final_status IS NULL OR final_status IN ('SUCCESS','FAILED','PENDING')),
    sub_status                     VARCHAR(50),
    status_description             VARCHAR(255),

    rrn                             VARCHAR(12),
    arn                             VARCHAR(23),
    bank_transaction_id             VARCHAR(50),
    cin                             VARCHAR(20),

    transaction_processed_at        TIMESTAMPTZ,
    indent_updated_at               TIMESTAMPTZ,

    -- Callback acknowledgement ------------------------------------------------
    callback_received_at            TIMESTAMPTZ,
    callback_ack_status             VARCHAR(10)                 DEFAULT NULL CHECK (callback_ack_status IS NULL OR callback_ack_status = 'ACK'),
    callback_ack_time               TIMESTAMPTZ,

    -- Service Rendered Status Data Streaming (Section 5) -----------------------
    service_rendered_status         BOOLEAN                     DEFAULT NULL,
    service_rendered_at             TIMESTAMPTZ,
    streamed_to_pg_at                TIMESTAMPTZ,

    -- Record metadata -----------------------------------------------------------
    created_at                       TIMESTAMPTZ                 NOT NULL DEFAULT NOW(),
    updated_at                       TIMESTAMPTZ                 NOT NULL DEFAULT NOW(),

    CONSTRAINT uk_payment_txn_indent UNIQUE (transaction_id, indent_id)
);

-- ---------------------------------------------------------------------------
-- TABLE: customer_core.payment_gateway_api_log
-- Raw request/response capture for every outbound PMTGW call (indent create,
-- status check) and inbound callback, per the doc's "Request and response
-- logs should be saved for analysis" note. Insert-only.
-- ---------------------------------------------------------------------------
CREATE TABLE IF NOT EXISTS customer_core.payment_gateway_api_log (
    id                BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    transaction_id    VARCHAR(30),
    indent_id         VARCHAR(30),
    api_name          VARCHAR(30)   NOT NULL
        CHECK (api_name IN ('INDENT_CREATE','STATUS_CHECK','CALLBACK')),
    direction         VARCHAR(10)   NOT NULL CHECK (direction IN ('OUTBOUND','INBOUND')),
    http_status       INTEGER,
    request_payload   JSONB,
    response_payload  JSONB,
    error_message     TEXT,
    created_at        TIMESTAMPTZ   NOT NULL DEFAULT NOW()
);

-- ---------------------------------------------------------------------------
-- Indexes
-- ---------------------------------------------------------------------------
CREATE INDEX IF NOT EXISTS idx_payment_txn_transaction_id
    ON customer_core.payment_transaction (transaction_id);
CREATE UNIQUE INDEX IF NOT EXISTS uq_payment_txn_indent_id
    ON customer_core.payment_transaction (indent_id)
    WHERE indent_id IS NOT NULL;
CREATE INDEX IF NOT EXISTS idx_payment_txn_application_id
    ON customer_core.payment_transaction (application_id);
CREATE INDEX IF NOT EXISTS idx_payment_txn_final_status
    ON customer_core.payment_transaction (final_status);
-- Rows stuck in INITIATED past a few minutes never got a PG response at all
-- (crash/timeout mid-call) — reconciliation candidates alongside FAILED ones.
CREATE INDEX IF NOT EXISTS idx_payment_txn_indent_status
    ON customer_core.payment_transaction (indent_status)
    WHERE indent_status IN ('INITIATED','FAILED');
-- Drives the auto-refund streaming query: SUCCESS + service_rendered_status = FALSE.
CREATE INDEX IF NOT EXISTS idx_payment_txn_refund_candidates
    ON customer_core.payment_transaction (final_status, service_rendered_status)
    WHERE final_status = 'SUCCESS' AND service_rendered_status = FALSE;
CREATE INDEX IF NOT EXISTS idx_payment_txn_created_at
    ON customer_core.payment_transaction (created_at);

CREATE INDEX IF NOT EXISTS idx_pg_api_log_transaction_id
    ON customer_core.payment_gateway_api_log (transaction_id);
CREATE INDEX IF NOT EXISTS idx_pg_api_log_indent_id
    ON customer_core.payment_gateway_api_log (indent_id);
CREATE INDEX IF NOT EXISTS idx_pg_api_log_created_at
    ON customer_core.payment_gateway_api_log (created_at);

-- ---------------------------------------------------------------------------
-- Trigger (reuses customer_core.update_timestamp() from 030_bank_detail_nfs.sql)
-- ---------------------------------------------------------------------------
DROP TRIGGER IF EXISTS tr_payment_txn_timestamp ON customer_core.payment_transaction;
CREATE TRIGGER tr_payment_txn_timestamp
    BEFORE UPDATE ON customer_core.payment_transaction
    FOR EACH ROW EXECUTE FUNCTION customer_core.update_timestamp();

-- ---------------------------------------------------------------------------
-- Documentation
-- ---------------------------------------------------------------------------
COMMENT ON TABLE  customer_core.payment_transaction IS
    'PMTGW unified payment gateway indent/transaction lifecycle. Uniquely identified by (transaction_id, indent_id).';
COMMENT ON COLUMN customer_core.payment_transaction.indent_id IS
    'PG-generated indent identifier; single-use, valid 5 minutes from creation.';
COMMENT ON COLUMN customer_core.payment_transaction.service_rendered_status IS
    'NULL = not yet determined, TRUE = service fulfilled, FALSE = not fulfilled. Streamed to PG via Kafka for auto-refund when final_status = SUCCESS AND this = FALSE.';
COMMENT ON COLUMN customer_core.payment_transaction.callback_ack_status IS
    'Set to ACK once the callback has been persisted and acknowledged back to PG with callback_ack_time.';
COMMENT ON COLUMN customer_core.payment_transaction.indent_status IS
    'INITIATED = row written before calling PMTGW; CREATED = PG accepted, indent_id issued; FAILED = the create call itself failed.';
COMMENT ON COLUMN customer_core.payment_transaction.failure_reason IS
    'Human-readable failure reason for either indent_status = FAILED or final_status = FAILED, denormalized for quick display without joining payment_gateway_api_log.';
COMMENT ON TABLE  customer_core.payment_gateway_api_log IS
    'Insert-only raw request/response log for outbound PMTGW calls and inbound callbacks, for analysis/reconciliation.';

COMMIT;

-- ============================================================================
-- ROLLBACK (manual):
--   DROP TABLE IF EXISTS customer_core.payment_gateway_api_log;
--   DROP TABLE IF EXISTS customer_core.payment_transaction;
-- ============================================================================
