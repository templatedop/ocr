-- Migration: 003_customer_contact.sql
-- Purpose: Customer contact methods (mobile, email, landline)
-- References: FR-CUST-007

CREATE TABLE IF NOT EXISTS customer_contact (
    id BIGSERIAL PRIMARY KEY,
    customer_id UUID NOT NULL REFERENCES customer_master(customer_id) ON DELETE CASCADE,
    
    -- Contact fields
    contact_type VARCHAR(20) NOT NULL CHECK (contact_type IN ('MOBILE', 'EMAIL', 'LANDLINE', 'ALTERNATE_MOBILE', 'WORK_EMAIL')),
    contact_value VARCHAR(200) NOT NULL,
    is_primary BOOLEAN NOT NULL DEFAULT false,
    is_verified BOOLEAN NOT NULL DEFAULT false,
    
    -- Lifecycle
    is_active BOOLEAN NOT NULL DEFAULT true,
    
    -- Change tracking
    change_reason VARCHAR(500),
    approved_by VARCHAR(100),
    
    -- Record metadata
    created_at TIMESTAMP NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMP NOT NULL DEFAULT NOW()
);

COMMENT ON TABLE customer_contact IS 'Customer contact methods - at least one MOBILE required';
COMMENT ON COLUMN customer_contact.is_primary IS 'Exactly one primary contact per contact_type recommended';
COMMENT ON COLUMN customer_contact.contact_value IS 'Format validated by activity: MOBILE (10 digits), EMAIL (RFC 5322)';
