-- Migration: 061_customer_contact_address_is_customer_registered.sql
-- Purpose: Flag the specific customer_contact / customer_address row that the
--          customer registered with through the customer-portal registration
--          journey (POST /v1/customer/verify-otp). Complements
--          customer_master.is_keycloak_registered (migration 060), which is
--          per customer; this is per row.

SET search_path TO customer_core, public;

ALTER TABLE customer_contact
    ADD COLUMN IF NOT EXISTS is_customer_registered BOOLEAN NOT NULL DEFAULT FALSE;

ALTER TABLE customer_address
    ADD COLUMN IF NOT EXISTS is_customer_registered BOOLEAN NOT NULL DEFAULT FALSE;

COMMENT ON COLUMN customer_contact.is_customer_registered IS 'TRUE for the contact row the customer registered with on the portal (the e-mail the Keycloak login was created for); FALSE otherwise';
COMMENT ON COLUMN customer_address.is_customer_registered IS 'TRUE for the address row the customer registered with on the portal; FALSE otherwise';
