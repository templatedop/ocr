-- Migration: 060_customer_keycloak_registered.sql
-- Purpose: Record whether a customer_id has been registered (provisioned) in
--          Keycloak through the customer-portal registration journey
--          (POST /v1/customer/verify-otp).

SET search_path TO customer_core, public;

ALTER TABLE customer_master
    ADD COLUMN IF NOT EXISTS is_keycloak_registered BOOLEAN NOT NULL DEFAULT FALSE,
    ADD COLUMN IF NOT EXISTS registered_at TIMESTAMP;

COMMENT ON COLUMN customer_master.is_keycloak_registered IS 'TRUE once the customer portal login has been created/enabled in Keycloak via registration; FALSE otherwise';
COMMENT ON COLUMN customer_master.registered_at IS 'When the customer was registered in Keycloak via the portal registration journey; NULL if not registered';
