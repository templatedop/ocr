-- ============================================================================
-- Migration 044 — Billing Method / Billing Frequency change request types
-- ============================================================================
-- Adds two service-request types so the customer-portal billing method and
-- billing frequency changes are fronted by this service (ticket number, audit
-- trail, status tracking and the sequential mobile-OTP → email-OTP two-factor
-- gate) before the change is applied in Policy Management.
--
--   BILLING_METHOD_CHANGE     -> NFS-BMC-{YYYYMMDD}-{SEQ6}
--   BILLING_FREQUENCY_CHANGE  -> NFS-BFC-{YYYYMMDD}-{SEQ6}
--
-- The type codes are mapped in repo/postgres/service_request.go
-- GenerateTicketNumber. No new tables: the journey-specific payload (the exact
-- body forwarded to Policy Management) is parked on service_request.metadata,
-- the same slot the CUSTOMER_SEARCH / registration journey already uses.
--
-- NOTE (PostgreSQL): ALTER TYPE ... ADD VALUE must NOT run inside a transaction
-- block. Run this file with transactions DISABLED (same as 030 / 038).
--
-- If the udt_schema / udt_name below differs in your environment, confirm with:
--   SELECT data_type, udt_schema, udt_name
--   FROM information_schema.columns
--   WHERE table_name = 'service_request' AND column_name IN ('request_type');
-- ============================================================================

ALTER TYPE customer_core.request_type_enum ADD VALUE IF NOT EXISTS 'BILLING_METHOD_CHANGE';
ALTER TYPE customer_core.request_type_enum ADD VALUE IF NOT EXISTS 'BILLING_FREQUENCY_CHANGE';

-- ----------------------------------------------------------------------------
-- Rollback: enum values cannot be dropped in PostgreSQL. Leaving the two values
-- in place after a rollback is harmless — nothing references them once the
-- handler / workflow are removed.
-- ----------------------------------------------------------------------------
