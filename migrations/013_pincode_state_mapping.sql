-- Migration: 013_pincode_state_mapping.sql
-- Purpose: Pincode-to-state mapping lookup for address validation
-- References: BR-CUST-002

CREATE TABLE IF NOT EXISTS pincode_state_mapping (
    id SERIAL PRIMARY KEY,
    pincode VARCHAR(6) NOT NULL,
    state VARCHAR(50) NOT NULL,
    district VARCHAR(100),
    region VARCHAR(100),
    is_active BOOLEAN NOT NULL DEFAULT true,
    
    -- Record metadata
    created_at TIMESTAMP NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMP NOT NULL DEFAULT NOW(),
    
    CONSTRAINT unique_pincode UNIQUE (pincode)
);

COMMENT ON TABLE pincode_state_mapping IS 'Pincode-to-state lookup table for BR-CUST-002 validation';
COMMENT ON COLUMN pincode_state_mapping.pincode IS '6-digit Indian pincode';
COMMENT ON COLUMN pincode_state_mapping.state IS 'State name - must match state field in customer_address';
