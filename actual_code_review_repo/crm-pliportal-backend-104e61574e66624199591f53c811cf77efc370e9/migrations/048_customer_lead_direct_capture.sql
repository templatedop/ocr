-- ============================================================================
-- Migration 048 — Customer lead capture WITHOUT mobile OTP
-- ============================================================================
-- POST /v1/customer/lead stores a lead directly (no lead_otp row), so the
-- OTP-linkage columns added in 047 must be optional:
--   request_id       NULL  => lead was not captured through the OTP journey
--   otp_verified_at  NULL  => no OTP was verified by this service (the caller's
--                             Keycloak session is the authentication)
-- The UNIQUE(request_id) constraint is kept: Postgres allows many NULLs, and
-- OTP-captured leads stay one-per-verified-OTP.
-- ============================================================================

SET search_path TO customer_core, public;

ALTER TABLE customer_lead ALTER COLUMN request_id      DROP NOT NULL;
ALTER TABLE customer_lead ALTER COLUMN otp_verified_at DROP NOT NULL;

COMMENT ON COLUMN customer_lead.request_id      IS 'lead_otp.request_id for OTP-captured leads; NULL for leads posted directly';
COMMENT ON COLUMN customer_lead.otp_verified_at IS 'NULL when captured directly under an existing Keycloak session (no OTP step in this service)';
