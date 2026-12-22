-- ============================================================================
-- Migration: 030_bank_detail_nfs.sql
-- Description: Bank Detail NFS (Non-Financial Service) journey.
--              Adds the Bank Detail change request type and its supporting
--              tables so a customer bank account can be ADDED, UPDATED, or made
--              INACTIVE (deactivated) through the standard NFS workflow:
--
--                  CREATED
--                    -> DATA_ENTRY_IN_PROGRESS   (request initiation + data entry)
--                    -> PENDING_QC               (QC review)
--                    -> PENDING_APPROVAL         (approver)
--                    -> COMPLETED
--                  (QC SEND_BACK -> PENDING_DOCUMENTS -> re-submit -> PENDING_QC)
--
--              A single request_type (BANK_DETAIL_CHANGE) carries an operation
--              flag (ADD / UPDATE / DEACTIVATE), mirroring the address_change
--              journey (migration 018 / repo/postgres/address_change.go).
--
--              Versioning is effective-dated, identical to address_version_history:
--              on approval the currently-active version for the account is
--              deactivated (is_active = false, effective_to = NOW()) and a new
--              version row is inserted with an incremented version_number.
--
-- Schema:      customer_core   (the schema the application reads/writes; see
--                               repo/postgres/service_request.go, address_change.go)
-- References:  018_create_nfs_schema.sql, 005_customer_bank_account.sql,
--              024/025/026 (FAILED / PENDING_QC / DATA_ENTRY_IN_PROGRESS status)
--
-- IMPORTANT — transactions:
--   ALTER TYPE ... ADD VALUE must NOT run inside a transaction block. If your
--   migration runner wraps each file in a single transaction, run SECTION 1 of
--   this file with transactions DISABLED, then run SECTION 2 normally. The two
--   sections are separated below and SECTION 2 is explicitly wrapped in
--   BEGIN / COMMIT.
-- ============================================================================


-- ===========================================================================
-- SECTION 1 — ENUM EXTENSIONS  (run OUTSIDE a transaction)
-- ===========================================================================
--
-- If any udt_schema / udt_name below differs in your environment, confirm with:
--   SELECT data_type, udt_schema, udt_name
--   FROM information_schema.columns
--   WHERE table_name = 'service_request' AND column_name IN ('request_type','status');

-- 1.1 New request type for the Bank Detail journey.
ALTER TYPE customer_core.request_type_enum   ADD VALUE IF NOT EXISTS 'BANK_DETAIL_CHANGE';

-- 1.2 Document types accepted for bank-detail proof (data-entry / QC stage).
--     Adjust the type name if your customer_core document enum differs.
ALTER TYPE customer_core.document_type_enum  ADD VALUE IF NOT EXISTS 'CANCELLED_CHEQUE';
ALTER TYPE customer_core.document_type_enum  ADD VALUE IF NOT EXISTS 'BANK_PASSBOOK';
ALTER TYPE customer_core.document_type_enum  ADD VALUE IF NOT EXISTS 'BANK_STATEMENT';
ALTER TYPE customer_core.document_type_enum  ADD VALUE IF NOT EXISTS 'BANK_DETAIL_CHANGE_APPLICATION_FORM';


-- ===========================================================================
-- SECTION 2 — TYPES, TABLES, INDEXES, CONSTRAINTS, TRIGGERS  (transactional)
-- ===========================================================================
BEGIN;

SET search_path TO customer_core, public;

-- ---------------------------------------------------------------------------
-- 2.1  Operation enum: which of the three actions a request performs.
-- ---------------------------------------------------------------------------
DO $$
BEGIN
    IF NOT EXISTS (
        SELECT 1 FROM pg_type t JOIN pg_namespace n ON n.oid = t.typnamespace
        WHERE t.typname = 'bank_operation_enum' AND n.nspname = 'customer_core'
    ) THEN
        CREATE TYPE customer_core.bank_operation_enum AS ENUM (
            'ADD',        -- add a new bank account
            'UPDATE',     -- update an existing bank account's details
            'DEACTIVATE'  -- make an existing bank account inactive
        );
    END IF;
END $$;

-- ---------------------------------------------------------------------------
-- 2.2  Shared updated_at trigger function (idempotent; matches nfs.update_timestamp).
-- ---------------------------------------------------------------------------
CREATE OR REPLACE FUNCTION customer_core.update_timestamp()
RETURNS TRIGGER AS $$
BEGIN
    NEW.updated_at = NOW();
    RETURN NEW;
END;
$$ LANGUAGE plpgsql;

-- ---------------------------------------------------------------------------
-- TABLE: customer_core.bank_detail_change_detail
-- Per-request working snapshot — exactly one row per service_request
-- (UNIQUE on request_id), mirroring address_change_detail (E-2).
--
--   ADD        : new_* populated,  old_* / bank_account_id NULL
--   UPDATE     : bank_account_id + old_* (current values) + new_* (target values)
--   DEACTIVATE : bank_account_id + old_* populated, new_* NULL, deactivation_reason set
--
-- Account number is stored encrypted (BYTEA) + masked, per 005_customer_bank_account
-- (BR-CUST-004: AES-256 at rest).
-- ---------------------------------------------------------------------------
CREATE TABLE IF NOT EXISTS customer_core.bank_detail_change_detail (
    detail_id                    UUID                          PRIMARY KEY DEFAULT gen_random_uuid(),
    request_id                   UUID                          NOT NULL,
    operation                    customer_core.bank_operation_enum NOT NULL,

    -- Target account for UPDATE / DEACTIVATE (NULL for ADD).
    bank_account_id              BIGINT,

    -- OLD values (snapshot of the account before the change; NULL for ADD).
    old_account_number_encrypted BYTEA,
    old_account_number_masked    VARCHAR(20),
    old_ifsc_code                VARCHAR(11),
    old_bank_name                VARCHAR(100),
    old_branch_name              VARCHAR(100),
    old_account_type             VARCHAR(20),
    old_purpose                  VARCHAR(30),
    old_is_primary               BOOLEAN,
    old_is_active                BOOLEAN,

    -- NEW values (target of ADD / UPDATE; NULL for DEACTIVATE).
    new_account_number_encrypted BYTEA,
    new_account_number_masked    VARCHAR(20),
    new_ifsc_code                VARCHAR(11),
    new_bank_name                VARCHAR(100),
    new_branch_name              VARCHAR(100),
    new_account_type             VARCHAR(20),
    new_purpose                  VARCHAR(30),
    new_is_primary               BOOLEAN                       DEFAULT FALSE,

    -- Reason captured when making an account inactive (DEACTIVATE).
    deactivation_reason          VARCHAR(500),

    -- Version linkage (see bank_detail_version_history).
    old_version                  INTEGER,
    new_version                  INTEGER,

    -- Record metadata (matches address_change_detail).
    created_at                   TIMESTAMPTZ                   NOT NULL DEFAULT NOW(),
    updated_at                   TIMESTAMPTZ                   NOT NULL DEFAULT NOW(),
    created_by                   BIGINT                        NOT NULL,
    updated_by                   BIGINT,
    deleted_at                   TIMESTAMPTZ,
    version                      INTEGER                       NOT NULL DEFAULT 1,
    metadata                     JSONB                         DEFAULT '{}',

    CONSTRAINT uk_bank_detail_change_request UNIQUE (request_id)
);

-- ---------------------------------------------------------------------------
-- TABLE: customer_core.bank_detail_version_history
-- Effective-dated version history per customer bank account, mirroring
-- address_version_history. Apply pattern (on approval):
--   1. UPDATE ... SET is_active = FALSE, effective_to = NOW()
--         WHERE bank_account_id = $1 AND is_active = TRUE;   (0 rows for a fresh ADD)
--   2. INSERT new row with version_number = prev + 1, is_active per operation.
-- DEACTIVATE simply inserts (or leaves) a row with is_active = FALSE and no
-- successor, recording that the account is now inactive.
-- ---------------------------------------------------------------------------
CREATE TABLE IF NOT EXISTS customer_core.bank_detail_version_history (
    version_id                UUID                          PRIMARY KEY DEFAULT gen_random_uuid(),
    customer_id               BIGINT                        NOT NULL,
    request_id                UUID,
    bank_account_id           BIGINT,
    operation                 customer_core.bank_operation_enum NOT NULL,

    -- Snapshot of the account at this version.
    account_number_encrypted  BYTEA                         NOT NULL,
    account_number_masked     VARCHAR(20)                   NOT NULL,
    ifsc_code                 VARCHAR(11)                   NOT NULL,
    bank_name                 VARCHAR(100)                  NOT NULL,
    branch_name               VARCHAR(100),
    account_type              VARCHAR(20)                   NOT NULL,
    purpose                   VARCHAR(30)                   NOT NULL,
    is_primary                BOOLEAN                       NOT NULL DEFAULT FALSE,

    version_number            INTEGER                       NOT NULL,
    is_active                 BOOLEAN                       NOT NULL DEFAULT TRUE,
    effective_from            TIMESTAMPTZ                   NOT NULL DEFAULT NOW(),
    effective_to              TIMESTAMPTZ,
    created_at                TIMESTAMPTZ                   NOT NULL DEFAULT NOW(),
    created_by                BIGINT                        NOT NULL,
    metadata                  JSONB                         DEFAULT '{}'
);

-- ---------------------------------------------------------------------------
-- 2.3  Indexes
-- ---------------------------------------------------------------------------
-- bank_detail_change_detail
CREATE INDEX IF NOT EXISTS idx_bank_detail_change_request_id
    ON customer_core.bank_detail_change_detail (request_id);
CREATE INDEX IF NOT EXISTS idx_bank_detail_change_account
    ON customer_core.bank_detail_change_detail (bank_account_id);
CREATE INDEX IF NOT EXISTS idx_bank_detail_change_operation
    ON customer_core.bank_detail_change_detail (operation);

-- bank_detail_version_history
CREATE INDEX IF NOT EXISTS idx_bank_version_customer
    ON customer_core.bank_detail_version_history (customer_id);
CREATE INDEX IF NOT EXISTS idx_bank_version_active
    ON customer_core.bank_detail_version_history (customer_id, is_active);
CREATE INDEX IF NOT EXISTS idx_bank_version_account
    ON customer_core.bank_detail_version_history (bank_account_id);
CREATE INDEX IF NOT EXISTS idx_bank_version_request
    ON customer_core.bank_detail_version_history (request_id);
-- At most one active version per account.
CREATE UNIQUE INDEX IF NOT EXISTS uq_bank_version_one_active
    ON customer_core.bank_detail_version_history (bank_account_id)
    WHERE is_active = TRUE AND bank_account_id IS NOT NULL;

-- ---------------------------------------------------------------------------
-- 2.4  Constraints
-- ---------------------------------------------------------------------------
-- FK: detail -> service_request (matches fk_address_change_request).
ALTER TABLE customer_core.bank_detail_change_detail
    ADD CONSTRAINT fk_bank_detail_change_request
    FOREIGN KEY (request_id)
    REFERENCES customer_core.service_request (request_id)
    ON DELETE CASCADE;

-- Domain checks mirror 005_customer_bank_account (SAVINGS/CURRENT/POSB/IPPB,
-- PAYOUT/PREMIUM_COLLECTION/BOTH). NULL allowed so UPDATE/DEACTIVATE snapshots
-- of legacy rows do not fail.
ALTER TABLE customer_core.bank_detail_change_detail
    ADD CONSTRAINT chk_bank_detail_new_account_type
        CHECK (new_account_type IS NULL OR new_account_type IN ('SAVINGS','CURRENT','POSB','IPPB')),
    ADD CONSTRAINT chk_bank_detail_new_purpose
        CHECK (new_purpose IS NULL OR new_purpose IN ('PAYOUT','PREMIUM_COLLECTION','BOTH')),
    ADD CONSTRAINT chk_bank_detail_old_account_type
        CHECK (old_account_type IS NULL OR old_account_type IN ('SAVINGS','CURRENT','POSB','IPPB')),
    ADD CONSTRAINT chk_bank_detail_old_purpose
        CHECK (old_purpose IS NULL OR old_purpose IN ('PAYOUT','PREMIUM_COLLECTION','BOTH'));

-- Operation-shape rules: enforce the right fields are present per operation.
ALTER TABLE customer_core.bank_detail_change_detail
    ADD CONSTRAINT chk_bank_detail_operation_shape CHECK (
        (operation = 'ADD'
            AND new_account_number_encrypted IS NOT NULL
            AND new_ifsc_code IS NOT NULL
            AND new_bank_name IS NOT NULL
            AND new_account_type IS NOT NULL
            AND new_purpose IS NOT NULL)
        OR
        (operation = 'UPDATE'
            AND bank_account_id IS NOT NULL
            AND new_account_number_encrypted IS NOT NULL
            AND new_ifsc_code IS NOT NULL)
        OR
        (operation = 'DEACTIVATE'
            AND bank_account_id IS NOT NULL)
    );

ALTER TABLE customer_core.bank_detail_version_history
    ADD CONSTRAINT chk_bank_version_account_type
        CHECK (account_type IN ('SAVINGS','CURRENT','POSB','IPPB')),
    ADD CONSTRAINT chk_bank_version_purpose
        CHECK (purpose IN ('PAYOUT','PREMIUM_COLLECTION','BOTH')),
    ADD CONSTRAINT chk_bank_version_number_positive
        CHECK (version_number > 0);

-- ---------------------------------------------------------------------------
-- 2.5  Triggers (auto-maintain updated_at, matches tr_address_change_timestamp).
-- ---------------------------------------------------------------------------
DROP TRIGGER IF EXISTS tr_bank_detail_change_timestamp ON customer_core.bank_detail_change_detail;
CREATE TRIGGER tr_bank_detail_change_timestamp
    BEFORE UPDATE ON customer_core.bank_detail_change_detail
    FOR EACH ROW EXECUTE FUNCTION customer_core.update_timestamp();

-- ---------------------------------------------------------------------------
-- 2.6  Documentation
-- ---------------------------------------------------------------------------
COMMENT ON TABLE  customer_core.bank_detail_change_detail IS
    'Per-request bank-detail change snapshot (one row per service_request). operation = ADD | UPDATE | DEACTIVATE.';
COMMENT ON COLUMN customer_core.bank_detail_change_detail.bank_account_id IS
    'Target customer_bank_account.id for UPDATE / DEACTIVATE; NULL for ADD.';
COMMENT ON COLUMN customer_core.bank_detail_change_detail.new_account_number_encrypted IS
    'AES-256-GCM encrypted account number (BYTEA), per BR-CUST-004.';
COMMENT ON TABLE  customer_core.bank_detail_version_history IS
    'Effective-dated version history for customer bank accounts. Deactivate current active row, then insert incremented version on approval.';
COMMENT ON COLUMN customer_core.bank_detail_version_history.is_active IS
    'TRUE = current active version. Set FALSE (with effective_to) when superseded or deactivated.';

COMMIT;

-- ============================================================================
-- ROLLBACK (manual; enum values cannot be dropped in PostgreSQL without
-- recreating the type). Run OUTSIDE a transaction as needed:
--   DROP TABLE IF EXISTS customer_core.bank_detail_version_history;
--   DROP TABLE IF EXISTS customer_core.bank_detail_change_detail;
--   DROP TYPE  IF EXISTS customer_core.bank_operation_enum;
-- (request_type_enum / document_type_enum additions are left in place.)
-- ============================================================================
