-- 026_add_data_entry_status_and_ho_office.sql
--
-- Data-Entry stage for the manual NFS journeys.
--
-- The manual Address Change (WF-NFS-002) and manual Name Change (WF-NFS-004)
-- workflows now route a freshly-created (indexed) request through a DATA_ENTRY
-- stage BEFORE the QC stage. After the request is created the workflow moves it
-- to DATA_ENTRY_IN_PROGRESS and waits for the operator to complete data entry
-- (office selection + supporting documents) via
--   PUT /nfs/{name|address}-change/{request_id}/data-entry
-- which sends the data_entry_submitted signal. Only then does the request
-- advance to PENDING_QC.
--
-- The data-entry step also resolves the servicing office's Head Office (HO) via
-- the bemasterdata office-details API (data.ho_id) and stores it on the request
-- as ho_office_id.
--
-- IMPORTANT — transactions:
--   ALTER TYPE ... ADD VALUE must NOT run inside a transaction block. If your
--   migration runner wraps each file in a transaction, run this file with
--   transactions disabled. The ADD COLUMN below is transaction-safe on its own.

-- 1. New request status for the data-entry stage.
ALTER TYPE customer_core.request_status_enum ADD VALUE IF NOT EXISTS 'DATA_ENTRY_IN_PROGRESS';

-- 2. Head-office id resolved from the servicing office (bemasterdata data.ho_id).
--    Nullable — populated during the data-entry step. Existing INSERT/SELECT
--    statements use explicit column lists, so a new nullable column is safe.
ALTER TABLE customer_core.service_request ADD COLUMN IF NOT EXISTS ho_office_id BIGINT;
