-- ============================================================================
-- Migration: 032_cid_merge_unmerge_document_types.sql
-- Description: Add document types for Customer ID Merge and Unmerge journeys
--              to PostgreSQL document_type_enum.
--
-- Supported document types:
--   - MERGING_FORM
--   - UNMERGE_FORM
--   - UNMERGING_FORM
--   - ORIGINAL_MERGE_FORM_COPY
--   - POLICY_BOND
--   - AADHAAR_CARD
--   - PAN_CARD
--   - IDENTITY_PROOF
--   - CID_MERGE_APPLICATION_FORM
--   - CID_UNMERGE_APPLICATION_FORM
--   - OTHER
--
-- NOTE: In PostgreSQL, ALTER TYPE ... ADD VALUE statements must run outside
--       a transaction block.
-- ============================================================================

-- Add to customer_core.document_type_enum
ALTER TYPE customer_core.document_type_enum ADD VALUE IF NOT EXISTS 'MERGING_FORM';
ALTER TYPE customer_core.document_type_enum ADD VALUE IF NOT EXISTS 'UNMERGE_FORM';
ALTER TYPE customer_core.document_type_enum ADD VALUE IF NOT EXISTS 'UNMERGING_FORM';
ALTER TYPE customer_core.document_type_enum ADD VALUE IF NOT EXISTS 'ORIGINAL_MERGE_FORM_COPY';
ALTER TYPE customer_core.document_type_enum ADD VALUE IF NOT EXISTS 'POLICY_BOND';
ALTER TYPE customer_core.document_type_enum ADD VALUE IF NOT EXISTS 'AADHAAR_CARD';
ALTER TYPE customer_core.document_type_enum ADD VALUE IF NOT EXISTS 'PAN_CARD';
ALTER TYPE customer_core.document_type_enum ADD VALUE IF NOT EXISTS 'IDENTITY_PROOF';
ALTER TYPE customer_core.document_type_enum ADD VALUE IF NOT EXISTS 'CID_MERGE_APPLICATION_FORM';
ALTER TYPE customer_core.document_type_enum ADD VALUE IF NOT EXISTS 'CID_UNMERGE_APPLICATION_FORM';
ALTER TYPE customer_core.document_type_enum ADD VALUE IF NOT EXISTS 'OTHER';
