-- Migration: 002_customer_address.sql
-- Purpose: Versioned customer addresses with history preservation
-- References: BR-CUST-002, BR-CUST-009, FR-CUST-006

CREATE TABLE IF NOT EXISTS customer_address (
    id BIGSERIAL PRIMARY KEY,
    customer_id UUID NOT NULL REFERENCES customer_master(customer_id) ON DELETE CASCADE,
    
    -- Address fields
    address_type VARCHAR(20) NOT NULL CHECK (address_type IN ('COMMUNICATION', 'PERMANENT', 'EMPLOYER')),
    line1 VARCHAR(200) NOT NULL,
    line2 VARCHAR(200),
    village VARCHAR(100),
    mandal VARCHAR(100),
    city VARCHAR(100) NOT NULL,
    district VARCHAR(100) NOT NULL,
    state VARCHAR(50) NOT NULL,
    country VARCHAR(50) NOT NULL DEFAULT 'INDIA',
    pincode VARCHAR(6) NOT NULL,
    
    -- Versioning and lifecycle
    version INT NOT NULL DEFAULT 1,
    is_active BOOLEAN NOT NULL DEFAULT true,
    effective_from TIMESTAMP NOT NULL DEFAULT NOW(),
    effective_to TIMESTAMP,
    
    -- Change tracking
    change_reason VARCHAR(500),
    approved_by VARCHAR(100),
    
    -- Record metadata
    created_at TIMESTAMP NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMP NOT NULL DEFAULT NOW()
);

COMMENT ON TABLE customer_address IS 'Versioned customer addresses - full history preserved for 10-year retention (BR-CUST-009)';
COMMENT ON COLUMN customer_address.version IS 'Address version number - incremented on each update';
COMMENT ON COLUMN customer_address.is_active IS 'Only one version per address_type should be active at a time';
COMMENT ON COLUMN customer_address.pincode IS 'Must be validated against pincode_state_mapping (BR-CUST-002)';
