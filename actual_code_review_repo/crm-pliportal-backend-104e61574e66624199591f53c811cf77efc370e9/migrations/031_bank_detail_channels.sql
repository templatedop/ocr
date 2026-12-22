-- ============================================================================
-- Migration: 031_bank_detail_channels.sql
-- Description: Introduce the new origination-channel taxonomy used by the Bank
--              Detail NFS journey:
--
--                  IMSCPC, IMS, CP, AP, DAK_SEWA, WEBSITE, AA
--
--              "Indexing" for this journey is the request-creation step itself
--              (no separate INDEXING status). Channel drives document capture:
--                  - CP     : documents uploaded at creation; data-entry SKIPPED.
--                  - IMSCPC : documents uploaded at the data-entry stage (and all
--                             other manual channels behave the same way).
--
-- Scope:       service_request.channel only. Values are ADDED (not removed) so the
--              existing NFS journeys (address / name / mobile / email) that still
--              use the legacy Portal/Mobile/PostOffice/CallCenter/AgentPortal
--              taxonomy keep working. The Bank Detail HTTP validator is the layer
--              that restricts bank requests to the new set.
--
-- References:  018_create_nfs_schema.sql (nfs.channel_enum),
--              029_customer_channel.sql (same taxonomy on customer_master.channel),
--              030_bank_detail_nfs.sql
--
-- IMPORTANT — transactions:
--   ALTER TYPE ... ADD VALUE must NOT run inside a transaction block. If your
--   migration runner wraps each file in a single transaction, run this file with
--   transactions DISABLED.
--
-- IMPORTANT — confirm the enum type first:
--   The application reads/writes customer_core.service_request. Confirm the actual
--   type backing the channel column with:
--       SELECT data_type, udt_schema, udt_name
--       FROM information_schema.columns
--       WHERE table_name = 'service_request' AND column_name = 'channel';
--   If udt_name / udt_schema differ from customer_core.channel_enum below, adjust
--   the type name accordingly. If the column is instead a VARCHAR guarded by a
--   CHECK constraint (as customer_master.channel is in migration 029), use the
--   ALTERNATIVE section at the bottom instead of the ADD VALUE statements.
-- ============================================================================

-- ---------------------------------------------------------------------------
-- Primary path: channel column is backed by an ENUM type.
-- ---------------------------------------------------------------------------
ALTER TYPE customer_core.channel_enum ADD VALUE IF NOT EXISTS 'IMSCPC';
ALTER TYPE customer_core.channel_enum ADD VALUE IF NOT EXISTS 'IMS';
ALTER TYPE customer_core.channel_enum ADD VALUE IF NOT EXISTS 'CP';
ALTER TYPE customer_core.channel_enum ADD VALUE IF NOT EXISTS 'AP';
ALTER TYPE customer_core.channel_enum ADD VALUE IF NOT EXISTS 'DAK_SEWA';
ALTER TYPE customer_core.channel_enum ADD VALUE IF NOT EXISTS 'WEBSITE';
ALTER TYPE customer_core.channel_enum ADD VALUE IF NOT EXISTS 'AA';

-- ---------------------------------------------------------------------------
-- document_upload.upload_channel is a SEPARATE enum (nfs/customer_core
-- upload_channel_enum = Portal/Mobile/PostOffice/SecureLink). The bank-detail
-- handlers persist upload_channel = service_request.channel, so the new channel
-- values must also be valid there or the document INSERT will fail (this affects
-- CP documents at creation and IMSCPC documents at data-entry). Add them too.
-- Confirm the enum name the same way as above (column = upload_channel).
-- ---------------------------------------------------------------------------
ALTER TYPE customer_core.upload_channel_enum ADD VALUE IF NOT EXISTS 'IMSCPC';
ALTER TYPE customer_core.upload_channel_enum ADD VALUE IF NOT EXISTS 'IMS';
ALTER TYPE customer_core.upload_channel_enum ADD VALUE IF NOT EXISTS 'CP';
ALTER TYPE customer_core.upload_channel_enum ADD VALUE IF NOT EXISTS 'AP';
ALTER TYPE customer_core.upload_channel_enum ADD VALUE IF NOT EXISTS 'DAK_SEWA';
ALTER TYPE customer_core.upload_channel_enum ADD VALUE IF NOT EXISTS 'WEBSITE';
ALTER TYPE customer_core.upload_channel_enum ADD VALUE IF NOT EXISTS 'AA';

-- ---------------------------------------------------------------------------
-- ALTERNATIVE (run ONLY if channel is a VARCHAR + CHECK, not an enum):
--
--   ALTER TABLE customer_core.service_request
--       DROP CONSTRAINT IF EXISTS chk_service_request_channel;
--   ALTER TABLE customer_core.service_request
--       ADD CONSTRAINT chk_service_request_channel
--       CHECK (channel IN (
--           -- legacy values kept for other NFS journeys
--           'Portal','Mobile','PostOffice','CallCenter','AgentPortal',
--           -- new Bank Detail taxonomy
--           'IMSCPC','IMS','CP','AP','DAK_SEWA','WEBSITE','AA'
--       ));
-- ---------------------------------------------------------------------------
