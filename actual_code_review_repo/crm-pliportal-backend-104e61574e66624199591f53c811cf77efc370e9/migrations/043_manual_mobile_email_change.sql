-- ============================================================================
-- Migration: 043_manual_mobile_email_change.sql
-- Description: Manual (no-OTP) Mobile Change and Email Change journeys.
--
--              The existing WF-NFS-006 (Mobile Change) and WF-NFS-007 (Email
--              Change) workflows verify the customer with a TWO-STEP OTP
--              (existing contact OTP + new contact OTP) and apply the change
--              immediately. This migration adds the artefacts for the parallel
--              OPERATOR-ASSISTED journeys:
--
--                  CREATED  (indexing == request creation)
--                    -> DATA_ENTRY_IN_PROGRESS   (data_entry_submitted)
--                    -> PENDING_QC               (qc_decision: FORWARD|SEND_BACK)
--                    -> PENDING_APPROVAL         (approval_decision: APPROVE|REJECT)
--                    -> COMPLETED
--
--              These journeys carry auth_method = 'MANUAL' on
--              customer_core.service_request; the OTP journeys keep
--              auth_method = 'OTP'. The request_type stays MOBILE_CHANGE /
--              EMAIL_CHANGE, exactly as BANK_DETAIL_CHANGE carries both its
--              MANUAL and AADHAAR journeys (migration 030).
--
--              Channel taxonomy (IMSCPC, IMS, CP, AP, DAK_SEWA, WEBSITE, AA)
--              was already added by migration 031; the statuses
--              DATA_ENTRY_IN_PROGRESS / PENDING_QC / FAILED by migrations
--              024-026. Nothing there needs repeating — only the document types
--              for the two new journeys are new.
--
--              "Indexing" for these journeys is the request-creation step
--              itself (no separate INDEXING status), matching bank detail:
--                  - CP     : documents uploaded at creation; data-entry SKIPPED.
--                  - IMSCPC : documents uploaded at the data-entry stage (and
--                             all other manual channels behave the same way).
--
-- References:  018_create_nfs_schema.sql, 022_add_mobile_email_request_types.sql,
--              024_add_failed_status.sql, 025_add_pending_qc_status.sql,
--              026_add_data_entry_status_and_ho_office.sql,
--              030_bank_detail_nfs.sql, 031_bank_detail_channels.sql
--
-- IMPORTANT — transactions:
--   ALTER TYPE ... ADD VALUE must NOT run inside a transaction block. If your
--   migration runner wraps each file in a single transaction, run this file
--   with transactions DISABLED.
-- ============================================================================

-- ---------------------------------------------------------------------------
-- SECTION 1 — Document types for the manual mobile / email change journeys.
--
-- AADHAAR_CARD, PAN_CARD, IDENTITY_PROOF and OTHER already exist (migration
-- 032); they are repeated with IF NOT EXISTS so this file is self-contained on
-- a database that has not run 032.
-- ---------------------------------------------------------------------------
ALTER TYPE customer_core.document_type_enum ADD VALUE IF NOT EXISTS 'MOBILE_CHANGE_APPLICATION_FORM';
ALTER TYPE customer_core.document_type_enum ADD VALUE IF NOT EXISTS 'EMAIL_CHANGE_APPLICATION_FORM';
ALTER TYPE customer_core.document_type_enum ADD VALUE IF NOT EXISTS 'CONTACT_CHANGE_APPLICATION_FORM';
ALTER TYPE customer_core.document_type_enum ADD VALUE IF NOT EXISTS 'AADHAAR_CARD';
ALTER TYPE customer_core.document_type_enum ADD VALUE IF NOT EXISTS 'PAN_CARD';
ALTER TYPE customer_core.document_type_enum ADD VALUE IF NOT EXISTS 'IDENTITY_PROOF';
ALTER TYPE customer_core.document_type_enum ADD VALUE IF NOT EXISTS 'OTHER';

-- ---------------------------------------------------------------------------
-- SECTION 2 — auth_method.
--
-- 'MANUAL' is part of the base enum (018) and 'OTP' was added by 022, so the
-- manual journeys need no new auth_method value. Re-asserted defensively.
-- ---------------------------------------------------------------------------
ALTER TYPE customer_core.auth_method_enum ADD VALUE IF NOT EXISTS 'MANUAL';

-- ---------------------------------------------------------------------------
-- SECTION 3 — Defensive re-assertion of the statuses the manual journeys use.
--
-- Already added by 024 (FAILED), 025 (PENDING_QC) and 026
-- (DATA_ENTRY_IN_PROGRESS). Listed again so a fresh database that applies
-- migrations out of order still gets a working manual journey.
-- ---------------------------------------------------------------------------
ALTER TYPE customer_core.request_status_enum ADD VALUE IF NOT EXISTS 'DATA_ENTRY_IN_PROGRESS';
ALTER TYPE customer_core.request_status_enum ADD VALUE IF NOT EXISTS 'PENDING_QC';
ALTER TYPE customer_core.request_status_enum ADD VALUE IF NOT EXISTS 'FAILED';

-- ---------------------------------------------------------------------------
-- SECTION 4 — updated_by / updated_at on the change-detail tables.
--
-- The data-entry stage lets the operator correct the captured value before QC
-- (PUT /nfs/{mobile|email}-change/{request_id}/data-entry). The detail tables
-- already carry updated_by / updated_at (migration 019); the columns are
-- re-asserted here because some environments created these tables from an
-- earlier script that omitted them.
-- ---------------------------------------------------------------------------
ALTER TABLE customer_core.mobile_change_detail
    ADD COLUMN IF NOT EXISTS updated_by VARCHAR(100);
ALTER TABLE customer_core.mobile_change_detail
    ADD COLUMN IF NOT EXISTS updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW();

ALTER TABLE customer_core.email_change_detail
    ADD COLUMN IF NOT EXISTS updated_by VARCHAR(100);
ALTER TABLE customer_core.email_change_detail
    ADD COLUMN IF NOT EXISTS updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW();

-- ---------------------------------------------------------------------------
-- SECTION 5 — Indexes supporting the QC / approver work queues.
--
-- The QC and approver screens list requests by office and status for a given
-- request_type; the manual mobile / email journeys join that same queue.
-- ---------------------------------------------------------------------------
CREATE INDEX IF NOT EXISTS idx_service_request_type_status_office
    ON customer_core.service_request (request_type, status, office_id)
    WHERE deleted_at IS NULL;

CREATE INDEX IF NOT EXISTS idx_service_request_type_status_ho_office
    ON customer_core.service_request (request_type, status, ho_office_id)
    WHERE deleted_at IS NULL;

-- ---------------------------------------------------------------------------
-- VERIFICATION
--
--   SELECT unnest(enum_range(NULL::customer_core.document_type_enum));
--   SELECT unnest(enum_range(NULL::customer_core.request_status_enum));
--   SELECT unnest(enum_range(NULL::customer_core.auth_method_enum));
--
--   -- manual requests in flight
--   SELECT request_type, auth_method, status, count(*)
--   FROM customer_core.service_request
--   WHERE request_type IN ('MOBILE_CHANGE','EMAIL_CHANGE')
--     AND auth_method = 'MANUAL'
--   GROUP BY 1,2,3;
-- ---------------------------------------------------------------------------
