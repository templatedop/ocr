-- ═══════════════════════════════════════════════════════════════════
-- Migration: CPC application staging + KYC documents
-- Adds idempotency_key, product_type, workflow_id to customer_master;
-- creates cpc_application and customer_kyc tables.
-- ═══════════════════════════════════════════════════════════════════

BEGIN;

SET search_path TO customer_core, public;

-- ──────────────────────────────────────────────────────────────────
-- 1. customer_master additions
-- ──────────────────────────────────────────────────────────────────

ALTER TABLE customer_core.customer_master
    ADD COLUMN IF NOT EXISTS idempotency_key    VARCHAR(100),
    ADD COLUMN IF NOT EXISTS product_type       VARCHAR(10),
    ADD COLUMN IF NOT EXISTS workflow_id        VARCHAR(255),
    ADD COLUMN IF NOT EXISTS workflow_run_id    VARCHAR(255),
    ADD COLUMN IF NOT EXISTS cpc_application_id BIGINT;

UPDATE customer_core.customer_master
SET idempotency_key = 'legacy-' || customer_id::text
WHERE idempotency_key IS NULL;

UPDATE customer_core.customer_master
SET product_type = 'PLI' WHERE product_type IS NULL;

ALTER TABLE customer_core.customer_master
    ALTER COLUMN idempotency_key SET NOT NULL,
    ALTER COLUMN product_type    SET NOT NULL;

ALTER TABLE customer_core.customer_master
    ADD CONSTRAINT uq_customer_master_idempotency UNIQUE (idempotency_key);

ALTER TABLE customer_core.customer_master
    ADD CONSTRAINT chk_customer_master_product_type
        CHECK (product_type IN ('PLI', 'RPLI'));

CREATE INDEX IF NOT EXISTS idx_customer_workflow
    ON customer_core.customer_master (workflow_id)
    WHERE workflow_id IS NOT NULL;

-- ──────────────────────────────────────────────────────────────────
-- 2. Enums for CPC + KYC
-- ──────────────────────────────────────────────────────────────────

DO $$
BEGIN
    IF NOT EXISTS (SELECT 1 FROM pg_type t JOIN pg_namespace n ON n.oid=t.typnamespace
                   WHERE t.typname='cpc_application_status_enum' AND n.nspname='customer_core') THEN
        CREATE TYPE customer_core.cpc_application_status_enum AS ENUM (
            'PENDING_REVIEW', 'APPROVED', 'REJECTED', 'EXPIRED', 'CANCELLED'
        );
    END IF;

    IF NOT EXISTS (SELECT 1 FROM pg_type t JOIN pg_namespace n ON n.oid=t.typnamespace
                   WHERE t.typname='id_proof_type_enum' AND n.nspname='customer_core') THEN
        CREATE TYPE customer_core.id_proof_type_enum AS ENUM (
            'AADHAAR', 'PAN', 'PASSPORT', 'VOTER_ID', 'DRIVING_LICENSE'
        );
    END IF;

    IF NOT EXISTS (SELECT 1 FROM pg_type t JOIN pg_namespace n ON n.oid=t.typnamespace
                   WHERE t.typname='address_proof_type_enum' AND n.nspname='customer_core') THEN
        CREATE TYPE customer_core.address_proof_type_enum AS ENUM (
            'AADHAAR', 'UTILITY_BILL', 'BANK_STATEMENT', 'RENT_AGREEMENT', 'PASSPORT'
        );
    END IF;
END $$;

-- ──────────────────────────────────────────────────────────────────
-- 3. cpc_application table
-- ──────────────────────────────────────────────────────────────────

CREATE TABLE IF NOT EXISTS customer_core.cpc_application (
    application_id              bigserial    NOT NULL,
    application_number          varchar(50)  NOT NULL,
    idempotency_key             varchar(100) NOT NULL UNIQUE,
    workflow_id                 varchar(255) NOT NULL,
    workflow_run_id             varchar(255) NOT NULL,
    status                      customer_core.cpc_application_status_enum NOT NULL DEFAULT 'PENDING_REVIEW',
    product_type                varchar(10)  NOT NULL CHECK (product_type IN ('PLI', 'RPLI')),
    first_name                  varchar(100) NOT NULL,
    middle_name                 varchar(100) NULL,
    last_name                   varchar(100) NULL,
    date_of_birth               date         NOT NULL,
    gender                      customer_core.gender_enum NOT NULL,
    aadhaar_masked              varchar(20)  NULL,
    pan_masked                  varchar(20)  NULL,
    payload                     jsonb        NOT NULL,
    id_proof_object_key         varchar(500) NOT NULL,
    id_proof_document_type      customer_core.id_proof_type_enum NOT NULL,
    id_proof_file_name          varchar(255) NOT NULL,
    id_proof_mime_type          varchar(100) NOT NULL,
    id_proof_size_bytes         int4         NULL,
    address_proof_object_key    varchar(500) NOT NULL,
    address_proof_document_type customer_core.address_proof_type_enum NOT NULL,
    address_proof_file_name     varchar(255) NOT NULL,
    address_proof_mime_type     varchar(100) NOT NULL,
    address_proof_size_bytes    int4         NULL,
    customer_id                 int8         NULL,
    reviewed_by                 int8         NULL,
    reviewed_at                 timestamp    NULL,
    review_notes                text         NULL,
    rejection_reason            varchar(500) NULL,
    submitted_at                timestamp    DEFAULT now() NOT NULL,
    decision_deadline           timestamp    NOT NULL,
    created_at                  timestamp    DEFAULT now() NOT NULL,
    updated_at                  timestamp    DEFAULT now() NOT NULL,
    created_by                  int8         NULL,
    updated_by                  int8         NULL,
    CONSTRAINT cpc_application_pkey PRIMARY KEY (application_id),
    CONSTRAINT uq_cpc_application_number UNIQUE (application_number),
    CONSTRAINT fk_cpc_customer
        FOREIGN KEY (customer_id) REFERENCES customer_core.customer_master(customer_id)
);

CREATE INDEX IF NOT EXISTS idx_cpc_status         ON customer_core.cpc_application (status);
CREATE INDEX IF NOT EXISTS idx_cpc_submitted_at   ON customer_core.cpc_application (submitted_at);
CREATE INDEX IF NOT EXISTS idx_cpc_workflow       ON customer_core.cpc_application (workflow_id);
CREATE INDEX IF NOT EXISTS idx_cpc_name_dob       ON customer_core.cpc_application (last_name, first_name, date_of_birth);
CREATE INDEX IF NOT EXISTS idx_cpc_pending_deadline
    ON customer_core.cpc_application (decision_deadline)
    WHERE status = 'PENDING_REVIEW';

-- ──────────────────────────────────────────────────────────────────
-- 4. customer_kyc table
-- ──────────────────────────────────────────────────────────────────

CREATE TABLE IF NOT EXISTS customer_core.customer_kyc (
    kyc_id                          bigserial    NOT NULL,
    customer_id                     int8         NOT NULL,
    application_id                  int8         NOT NULL,
    status                          customer_core.kyc_status_enum NOT NULL,
    id_proof_object_key             varchar(500) NOT NULL,
    id_proof_document_type          customer_core.id_proof_type_enum NOT NULL,
    id_proof_file_name              varchar(255) NOT NULL,
    id_proof_mime_type              varchar(100) NOT NULL,
    address_proof_object_key        varchar(500) NOT NULL,
    address_proof_document_type     customer_core.address_proof_type_enum NOT NULL,
    address_proof_file_name         varchar(255) NOT NULL,
    address_proof_mime_type         varchar(100) NOT NULL,
    reviewed_by                     int8         NULL,
    reviewed_at                     timestamp    NULL,
    review_notes                    text         NULL,
    created_at                      timestamp    DEFAULT now() NOT NULL,
    updated_at                      timestamp    DEFAULT now() NOT NULL,
    created_by                      int8         NULL,
    CONSTRAINT customer_kyc_pkey PRIMARY KEY (kyc_id),
    CONSTRAINT uq_customer_kyc_customer UNIQUE (customer_id),
    CONSTRAINT fk_kyc_customer
        FOREIGN KEY (customer_id) REFERENCES customer_core.customer_master(customer_id) ON DELETE CASCADE,
    CONSTRAINT fk_kyc_application
        FOREIGN KEY (application_id) REFERENCES customer_core.cpc_application(application_id)
);

CREATE INDEX IF NOT EXISTS idx_kyc_customer ON customer_core.customer_kyc (customer_id);

COMMIT;
