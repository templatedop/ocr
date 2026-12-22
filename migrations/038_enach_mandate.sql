-- ============================================================================
-- Migration: 038_enach_mandate.sql
-- Description: SBI e-Mandate (NPCI e-NACH) mandate REGISTRATION.
--
--              Registration only. Debit/collection execution, mandate amend
--              and revoke, and T+1 MIS ingestion are explicitly out of scope
--              (see docs/ENACH_Registration_Implementation_Plan.md §1).
--
--              Flow (plan §5, §6.4):
--                1. /initiate  -> INSERT row BEFORE building the outbound
--                   payload, status = 'INITIATED'. Once encdata is handed to
--                   the browser, status = 'REDIRECTED'. Inserting before the
--                   outbound step guarantees every attempt has a durable row
--                   even when the customer abandons the bank page or SBI never
--                   answers — the reconciler in §6.4 depends on that row
--                   existing.
--                2. Customer authenticates on SBI's page (INB / Debit Card /
--                   Aadhaar). Nothing is written here; no credential of any
--                   kind is captured at our end (plan §9.1).
--                3. SBI POSTs encdata to our return URL -> decrypt, verify the
--                   MD5 checksum, match ref_no + amount, status =
--                   'RESPONSE_RECEIVED' (or 'FAILED'). The browser response is
--                   PROVISIONAL by contract.
--                4. Double Verification (server-to-server, MANDATORY for every
--                   attempt per SRGD Part-II §II) -> status = SUCCESS /
--                   FAILED / PENDING and verification_status =
--                   VERIFIED / MISMATCH.
--
--              A mandate is only ever shown to a customer as registered when
--              status = 'SUCCESS' AND verification_status = 'VERIFIED'
--              (plan §6.5). The partial index at the bottom of this file is
--              what makes the reconciliation sweep cheap.
--
--              Identity: ref_no is OUR reference and is UNIQUE — it is the
--              idempotency key for a redelivered SBI response. sbi_ref_no is
--              the bank's. The pair (ref_no, sbi_ref_no) is the e-NACH
--              equivalent of PMTGW's (transaction_id, indent_id).
--
--              Enum-like fields use VARCHAR + CHECK rather than native ENUM
--              types, following 031_bank_detail_channels.sql and
--              032_payment_transactions.sql — the NPCI code lists (Frqcy,
--              SeqTp) are bank-defined and may grow, and ALTER TYPE ADD VALUE
--              is not transactional.
--
-- Schema:      customer_core
-- References:  docs/ENACH_Registration_Implementation_Plan.md
--              srgd_e_mandate_composite.md (SBI SRGD, Tables 6-12)
--              aadhaar_based_mandate_flow.md (ON-US / OFF-US process flow)
--              032_payment_transactions.sql (payment_gateway_api_log pattern,
--              update_timestamp() trigger fn reused below)
--
-- IMPORTANT — transactions:
--   SECTION 1 extends an ENUM type and must NOT run inside a transaction
--   block. If the migration runner wraps each file in a single transaction,
--   run SECTION 1 with transactions DISABLED, then run SECTION 2 normally.
--   This mirrors the split already used by 030_bank_detail_nfs.sql.
-- ============================================================================


-- ===========================================================================
-- SECTION 1 — ENUM EXTENSION  (run OUTSIDE a transaction)
-- ===========================================================================
--
-- New service-request type so a mandate registration gets a ticket number,
-- audit trail and status tracking like every other NFS journey (plan §8).
-- Ticket format: NFS-ENA-{YYYYMMDD}-{SEQ6} — the 'ENA' type code is mapped in
-- repo/postgres/service_request.go GenerateTicketNumber.
--
-- If the udt_schema / udt_name below differs in your environment, confirm with:
--   SELECT data_type, udt_schema, udt_name
--   FROM information_schema.columns
--   WHERE table_name = 'service_request' AND column_name IN ('request_type','status');

ALTER TYPE customer_core.request_type_enum ADD VALUE IF NOT EXISTS 'ENACH_REG';


-- ===========================================================================
-- SECTION 2 — TABLES, INDEXES, CONSTRAINTS, TRIGGERS  (transactional)
-- ===========================================================================
BEGIN;

SET search_path TO customer_core, public;

-- ---------------------------------------------------------------------------
-- TABLE: customer_core.enach_mandate
-- One row per registration ATTEMPT (not per active mandate) — a customer who
-- fails authentication twice and succeeds on the third try has three rows, and
-- each of the first two must remain auditable with its own failure reason.
-- ---------------------------------------------------------------------------
CREATE TABLE IF NOT EXISTS customer_core.enach_mandate (
    id                      BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY,

    -- Correlation ---------------------------------------------------------
    -- ref_no is ours, generated per attempt as PLIEN{YYYYMMDD}{SEQ6}, and is
    -- the idempotency key: a redelivered /response for the same ref_no is a
    -- no-op that returns the stored status (plan §6.6).
    ref_no                  VARCHAR(50)     NOT NULL UNIQUE,
    -- Declared VARCHAR here and CONVERTED TO UUID further down when
    -- service_request.request_id is uuid (it differs between environments).
    -- The FK is added in that same guarded block. A type mismatch between
    -- these two columns makes every join between the tables fail, so this is
    -- not just about the constraint.
    request_id              VARCHAR(50),
    customer_id             BIGINT          NOT NULL,
    policy_number           VARCHAR(50),

    merchant_code           VARCHAR(30)     NOT NULL,

    -- Bank / NPCI response identifiers ------------------------------------
    sbi_ref_no              VARCHAR(15),    -- SRGD Table 8; MndtReqId at bank level
    npci_mndt_req_id        VARCHAR(35),    -- NPCI reference / UMRN

    -- Mandate terms (SRGD Table 6 + Table 7) -------------------------------
    -- amount is the Re. 1 registration charge and is a REAL debit, not a
    -- token — see plan §11 open question 10 before changing the consent text.
    amount                  NUMERIC(14,2)   NOT NULL DEFAULT 1.00
        CHECK (amount > 0),
    amount_type             CHAR(1)         NOT NULL
        CHECK (amount_type IN ('F','M')),          -- F = fixed, M = maximum
    seq_tp                  VARCHAR(4)      NOT NULL DEFAULT 'RCUR'
        CHECK (seq_tp IN ('RCUR','OOFF')),
    -- The nine NPCI frequency codes. Mandatory when seq_tp = 'RCUR'.
    frqcy                   VARCHAR(4)
        CHECK (frqcy IS NULL OR frqcy IN
            ('ADHO','INDA','DAIL','WEEK','MNTH','QURT','MIAN','YEAR','BIMN')),

    -- Stored as DATE; serialised onto the wire with the +05:30 offset the
    -- SRGD's 16-char ISO format requires (2026-09-01+05:30).
    first_colltn_dt         DATE            NOT NULL,
    -- NULL / blank means "debit until cancelled" — the customer must be warned
    -- of this explicitly in the UI (plan §7.4).
    fnl_colltn_dt           DATE,

    colltn_amt              NUMERIC(13,2)   CHECK (colltn_amt IS NULL OR colltn_amt > 0),
    max_amt                 NUMERIC(13,2)   CHECK (max_amt IS NULL OR max_amt > 0),

    -- Debtor (the customer's bank account) ---------------------------------
    debtor_name             VARCHAR(40)     NOT NULL,
    -- Full account number. Stored because Double Verification and any future
    -- dispute/MIS reconciliation need it; MUST be masked in every log line,
    -- API response and MIS display (plan §9.4). debtor_acc_last4 exists so
    -- read paths never have to touch the full value at all.
    debtor_acc_no           VARCHAR(35)     NOT NULL,
    debtor_acc_last4        VARCHAR(4)      NOT NULL,
    debtor_bank_ifsc        VARCHAR(11)     NOT NULL
        CHECK (debtor_bank_ifsc ~ '^[A-Z]{4}0[A-Z0-9]{6}$'),
    debtor_bank_name        VARCHAR(150),   -- resolved via the IFSC lookup
    account_type            VARCHAR(10)     NOT NULL
        CHECK (account_type IN ('SAVINGS','CURRENT')),

    customer_email          VARCHAR(40)     NOT NULL,   -- mandatory per Table 7
    customer_mobile         VARCHAR(10)     NOT NULL    -- mandatory per Table 7
        CHECK (customer_mobile ~ '^[0-9]{10}$'),

    -- Creditor / corporate snapshot ---------------------------------------
    -- Snapshotted from config AT REQUEST TIME rather than read live, so a
    -- later config change (new utility code, re-approved category) cannot
    -- silently rewrite the terms of a mandate already registered with NPCI.
    util_code               VARCHAR(18),
    util_name               VARCHAR(18),
    cat_code                VARCHAR(4),
    cat_desc                VARCHAR(50),
    creditor_name           VARCHAR(40),
    creditor_acc_no         VARCHAR(18),

    -- Routing / auth --------------------------------------------------------
    -- ON-US = SBI debtor (SBIN prefix), settled inside SBI. OFF-US = any other
    -- bank, routed through NPCI ONMAGS, which can legitimately sit at Pending
    -- for a while (see the Aadhaar flow doc, step 15).
    onus_offus              VARCHAR(6)
        CHECK (onus_offus IS NULL OR onus_offus IN ('ONUS','OFFUS')),
    -- Populated only if SBI returns it — plan §11 open question 4.
    auth_mode               VARCHAR(20)
        CHECK (auth_mode IS NULL OR auth_mode IN ('NETBANKING','DEBITCARD','AADHAAR')),

    -- Lifecycle (plan §6.5) ------------------------------------------------
    --   INITIATED         row written, payload not yet handed to the browser
    --   REDIRECTED        encdata handed over; awaiting SBI's response
    --   RESPONSE_RECEIVED browser response decrypted + checksum verified
    --   SUCCESS           Double Verification agreed
    --   FAILED            declined, checksum/amount mismatch, or build failure
    --   PENDING           no final answer yet (OFF-US in flight, or no response
    --                     within TAT and the reconciler took over)
    --   EXPIRED           still PENDING after dv.maxattempts
    --   REJECTED          customer rejected the mandate on SBI's page
    status                  VARCHAR(24)     NOT NULL DEFAULT 'INITIATED'
        CHECK (status IN ('INITIATED','REDIRECTED','RESPONSE_RECEIVED',
                          'SUCCESS','FAILED','PENDING','EXPIRED','REJECTED')),
    status_desc             VARCHAR(500),
    failure_reason          VARCHAR(500),

    -- Double Verification (orthogonal to status) ---------------------------
    -- MISMATCH means the browser response and the server-to-server response
    -- disagreed on status or amount. Per SRGD Part-II §II the facility is
    -- released ONLY when the parameters match, so MISMATCH must raise an
    -- operational alert and must never be auto-resolved (plan §6.5).
    verification_status     VARCHAR(16)     NOT NULL DEFAULT 'NOT_VERIFIED'
        CHECK (verification_status IN ('NOT_VERIFIED','VERIFIED','MISMATCH')),
    verification_attempts   INT             NOT NULL DEFAULT 0,

    redirected_at           TIMESTAMPTZ,
    response_received_at    TIMESTAMPTZ,
    verified_at             TIMESTAMPTZ,

    -- House convention ------------------------------------------------------
    created_at              TIMESTAMPTZ     NOT NULL DEFAULT NOW(),
    updated_at              TIMESTAMPTZ     NOT NULL DEFAULT NOW(),
    created_by              VARCHAR(100),
    updated_by              VARCHAR(100),
    version                 INT             NOT NULL DEFAULT 1,

    -- At least one amount must be present, and it must be the one the
    -- amount_type selects: ColltnAmt is required when amount_type = 'F',
    -- MaxAmt when amount_type = 'M' (SRGD Table 6).
    CONSTRAINT enach_mandate_amount_for_type_chk CHECK (
        (amount_type = 'F' AND colltn_amt IS NOT NULL)
        OR
        (amount_type = 'M' AND max_amt IS NOT NULL)
    ),

    -- Frqcy is mandatory for a recurring mandate.
    CONSTRAINT enach_mandate_frqcy_required_chk CHECK (
        seq_tp <> 'RCUR' OR frqcy IS NOT NULL
    ),

    -- A final collection date before the first one is nonsense; NULL is the
    -- documented "until cancelled" case and is allowed.
    CONSTRAINT enach_mandate_date_order_chk CHECK (
        fnl_colltn_dt IS NULL OR fnl_colltn_dt >= first_colltn_dt
    ),

    -- The stored last-4 must actually be the last 4 of the stored account, so
    -- a masked read path can never disagree with the full value.
    CONSTRAINT enach_mandate_last4_chk CHECK (
        debtor_acc_last4 = RIGHT(debtor_acc_no, 4)
    )
);

COMMENT ON TABLE customer_core.enach_mandate IS
    'SBI e-Mandate (NPCI e-NACH) registration attempts. One row per attempt. '
    'Registered = status SUCCESS AND verification_status VERIFIED.';
COMMENT ON COLUMN customer_core.enach_mandate.ref_no IS
    'Our reference, PLIEN{YYYYMMDD}{SEQ6}. UNIQUE — idempotency key for a redelivered SBI response.';
COMMENT ON COLUMN customer_core.enach_mandate.debtor_acc_no IS
    'Full debtor account number. MUST be masked in all logs, API responses and MIS output.';
COMMENT ON COLUMN customer_core.enach_mandate.verification_status IS
    'MISMATCH = browser response and Double Verification disagreed. Raise an alert; never auto-resolve.';

CREATE INDEX IF NOT EXISTS idx_enach_mandate_customer_status
    ON customer_core.enach_mandate (customer_id, status);

CREATE INDEX IF NOT EXISTS idx_enach_mandate_policy
    ON customer_core.enach_mandate (policy_number);

CREATE INDEX IF NOT EXISTS idx_enach_mandate_sbi_ref
    ON customer_core.enach_mandate (sbi_ref_no);

CREATE INDEX IF NOT EXISTS idx_enach_mandate_request
    ON customer_core.enach_mandate (request_id);

-- ---------------------------------------------------------------------------
-- FK: enach_mandate.request_id -> service_request.request_id
--
-- customer_core.service_request.request_id is VARCHAR in some environments and
-- UUID in others, so this block ADAPTS rather than assuming: it converts
-- enach_mandate.request_id to match, then adds the constraint.
--
-- Matching the type is not cosmetic. PostgreSQL has no
-- `uuid = character varying` operator, so leaving them mismatched makes every
-- join between the two tables fail outright:
--
--   ERROR: operator does not exist: uuid = character varying
--
-- The Go side is unaffected either way: domain.EnachMandate.RequestID is a
-- *string, pgx scans uuid into string, and a string parameter compared against
-- a uuid column is cast by PostgreSQL automatically.
--
-- An unhandled column type is reported and skipped rather than raised, so an
-- unexpected schema cannot abort the whole migration and take the tables with
-- it.
-- ---------------------------------------------------------------------------
DO $$
DECLARE
    sr_type TEXT;
BEGIN
    SELECT data_type INTO sr_type
      FROM information_schema.columns
     WHERE table_schema = 'customer_core'
       AND table_name   = 'service_request'
       AND column_name  = 'request_id';

    IF sr_type IS NULL THEN
        RAISE NOTICE 'enach_mandate: customer_core.service_request.request_id not found - FK skipped.';
        RETURN;
    END IF;

    IF sr_type = 'uuid' THEN
        -- Table was just created and is empty, so the cast is unconditional.
        ALTER TABLE customer_core.enach_mandate
            ALTER COLUMN request_id TYPE UUID USING request_id::uuid;
        RAISE NOTICE 'enach_mandate: request_id created as UUID to match service_request.';
    ELSIF sr_type NOT IN ('character varying', 'text') THEN
        RAISE NOTICE 'enach_mandate: service_request.request_id is % - unhandled type, FK skipped.', sr_type;
        RETURN;
    END IF;

    IF NOT EXISTS (
        SELECT 1 FROM pg_constraint WHERE conname = 'fk_enach_mandate_request'
    ) THEN
        ALTER TABLE customer_core.enach_mandate
            ADD CONSTRAINT fk_enach_mandate_request
            FOREIGN KEY (request_id)
            REFERENCES customer_core.service_request(request_id);
    END IF;
END $$;


-- ---------------------------------------------------------------------------
-- TABLE: customer_core.enach_api_log
-- Insert-only raw capture for every leg of the exchange, mirroring
-- payment_gateway_api_log (migration 032). This table IS the "sufficient logs
-- for all transactions" evidence the SRGD's Vendor Site Compliance Certificate
-- asks for (plan §9.5), so nothing here may be updated or deleted by the
-- application.
--
-- request_payload / response_payload hold the ENCRYPTED envelope plus a MASKED
-- decrypted copy — never the unmasked plaintext, which carries the debtor
-- account number.
-- ---------------------------------------------------------------------------
CREATE TABLE IF NOT EXISTS customer_core.enach_api_log (
    id                BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY,

    ref_no            VARCHAR(50),
    sbi_ref_no        VARCHAR(15),

    api_name          VARCHAR(30)     NOT NULL
        CHECK (api_name IN ('REGISTER_REQUEST','REGISTER_RESPONSE',
                            'DOUBLE_VERIFICATION','STATUS_ENQUIRY')),
    direction         VARCHAR(10)     NOT NULL
        CHECK (direction IN ('OUTBOUND','INBOUND')),

    http_status       INT,
    request_payload   JSONB,
    response_payload  JSONB,

    -- NULL when the leg carried no checksum to verify (an outbound build, or a
    -- transport-level failure with no payload at all). FALSE is a security
    -- event: a payload arrived whose MD5 did not match, and its status was
    -- therefore NOT read (plan §9.7).
    checksum_valid    BOOLEAN,
    error_message     VARCHAR(1000),

    created_at        TIMESTAMPTZ     NOT NULL DEFAULT NOW()
);

COMMENT ON TABLE customer_core.enach_api_log IS
    'Insert-only audit trail of every SBI e-Mandate call leg. VSCC evidence — never UPDATE or DELETE.';
COMMENT ON COLUMN customer_core.enach_api_log.checksum_valid IS
    'FALSE = MD5 mismatch; the payload status was not trusted. Investigate.';

CREATE INDEX IF NOT EXISTS idx_enach_api_log_ref
    ON customer_core.enach_api_log (ref_no, created_at DESC);

CREATE INDEX IF NOT EXISTS idx_enach_api_log_api
    ON customer_core.enach_api_log (api_name, created_at DESC);

-- Fast retrieval of checksum failures for the security review.
CREATE INDEX IF NOT EXISTS idx_enach_api_log_checksum_fail
    ON customer_core.enach_api_log (created_at DESC)
    WHERE checksum_valid = FALSE;


-- ---------------------------------------------------------------------------
-- SEQUENCE: per-day ref_no counter.
-- ref_no must be unique per attempt and readable by operations staff
-- (PLIEN{YYYYMMDD}{SEQ6}). A dedicated table keyed by date, rather than a bare
-- sequence, is what lets the counter restart at 1 each day — the same approach
-- customer_core.ticket_sequence uses for NFS ticket numbers (BR-NFS-011).
-- ---------------------------------------------------------------------------
CREATE TABLE IF NOT EXISTS customer_core.enach_ref_sequence (
    sequence_date   DATE    NOT NULL PRIMARY KEY,
    sequence_value  BIGINT  NOT NULL DEFAULT 0
);

COMMENT ON TABLE customer_core.enach_ref_sequence IS
    'Per-day counter behind ref_no = PLIEN{YYYYMMDD}{SEQ6}. Incremented under row lock.';


-- ---------------------------------------------------------------------------
-- Shared updated_at trigger function.
--
-- Migration 030 creates customer_core.update_timestamp(), so normally this is
-- already present. It is recreated here IF MISSING because a missing function
-- makes the CREATE TRIGGER below fail, and that failure rolls back this ENTIRE
-- transaction — every table above included. The symptom is baffling: the FK
-- NOTICE prints, then nothing exists.
--
-- Only created when absent, never replaced: other tables' triggers depend on
-- this function, and silently redefining a shared function from an unrelated
-- migration would be worse than the problem it solves. The body is copied
-- verbatim from 030 §2.2 so the two cannot diverge.
-- ---------------------------------------------------------------------------
DO $outer$
BEGIN
    IF NOT EXISTS (
        SELECT 1
          FROM pg_proc p
          JOIN pg_namespace n ON n.oid = p.pronamespace
         WHERE p.proname  = 'update_timestamp'
           AND n.nspname  = 'customer_core'
    ) THEN
        EXECUTE $fn$
            CREATE FUNCTION customer_core.update_timestamp()
            RETURNS TRIGGER AS $body$
            BEGIN
                NEW.updated_at = NOW();
                RETURN NEW;
            END;
            $body$ LANGUAGE plpgsql;
        $fn$;
        RAISE NOTICE 'enach_mandate: customer_core.update_timestamp() not found - created it (normally migration 030 does this).';
    END IF;
END $outer$;


-- ---------------------------------------------------------------------------
-- Triggers.
-- ---------------------------------------------------------------------------
DROP TRIGGER IF EXISTS trg_enach_mandate_updated_at ON customer_core.enach_mandate;
CREATE TRIGGER trg_enach_mandate_updated_at
    BEFORE UPDATE ON customer_core.enach_mandate
    FOR EACH ROW
    EXECUTE FUNCTION customer_core.update_timestamp();

COMMIT;


-- ===========================================================================
-- ROLLBACK (manual — the enum value cannot be removed)
-- ===========================================================================
-- BEGIN;
--   DROP TRIGGER IF EXISTS trg_enach_mandate_updated_at ON customer_core.enach_mandate;
--   DROP TABLE IF EXISTS customer_core.enach_api_log;
--   DROP TABLE IF EXISTS customer_core.enach_ref_sequence;
--   DROP TABLE IF EXISTS customer_core.enach_mandate;
-- COMMIT;
--
-- NOTE: PostgreSQL cannot remove a value from an ENUM type. 'ENACH_REG' will
-- remain in customer_core.request_type_enum after a rollback; that is harmless
-- (no row will reference it) and re-running SECTION 1 is a no-op thanks to
-- ADD VALUE IF NOT EXISTS.
