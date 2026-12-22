-- Migration: 001_customer_master.sql
-- Purpose: Core customer identity table with document references and status flags
-- References: BR-CUST-001, BR-CUST-005, BR-CUST-006, FR-CUST-003

CREATE TABLE IF NOT EXISTS customer_master (
    id BIGSERIAL PRIMARY KEY,
    customer_id UUID NOT NULL UNIQUE,
    customer_number VARCHAR(20) NOT NULL UNIQUE,
    
    -- Identity fields
    first_name VARCHAR(100) NOT NULL,
    middle_name VARCHAR(100),
    last_name VARCHAR(100),
    dob DATE NOT NULL,
    gender VARCHAR(10) NOT NULL CHECK (gender IN ('MALE', 'FEMALE', 'OTHER')),
    nationality VARCHAR(50) NOT NULL DEFAULT 'INDIAN',
    country_of_residence VARCHAR(50) NOT NULL DEFAULT 'INDIA',
    marital_status VARCHAR(20) CHECK (marital_status IN ('SINGLE', 'MARRIED', 'DIVORCED', 'WIDOWED', 'SEPARATED', NULL)),
    salutation VARCHAR(10),
    father_name VARCHAR(200),
    husband_name VARCHAR(200),
    is_insured_proposer_same BOOLEAN NOT NULL DEFAULT false,
    
    -- Document references
    aadhaar_masked VARCHAR(14),
    pan_number VARCHAR(10),
    eia_id VARCHAR(50),
    ckyc_number VARCHAR(50),
    gcif_id VARCHAR(50),
    
    -- Status flags (managed by external services, stored here)
    kyc_status VARCHAR(20) NOT NULL DEFAULT 'NOT_STARTED' CHECK (kyc_status IN ('NOT_STARTED', 'IN_PROGRESS', 'VERIFIED', 'FAILED', 'EXPIRED')),
    kyc_level VARCHAR(20) CHECK (kyc_level IN ('MIN', 'LOW', 'MEDIUM', 'FULL', NULL)),
    aml_status VARCHAR(20) NOT NULL DEFAULT 'NOT_CHECKED' CHECK (aml_status IN ('NOT_CHECKED', 'CLEAR', 'FLAGGED', 'BLOCKED')),
    fraud_flag VARCHAR(20) NOT NULL DEFAULT 'NONE' CHECK (fraud_flag IN ('NONE', 'SUSPICIOUS', 'CONFIRMED')),
    
    -- Record metadata
    status VARCHAR(20) NOT NULL DEFAULT 'ACTIVE' CHECK (status IN ('ACTIVE', 'INACTIVE', 'SUSPENDED')),
    version INT NOT NULL DEFAULT 1,
    created_at TIMESTAMP NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMP NOT NULL DEFAULT NOW()
);

COMMENT ON TABLE customer_master IS 'Core customer identity and document references - single source of truth for customer data';
COMMENT ON COLUMN customer_master.customer_id IS 'UUID v7 time-ordered unique identifier';
COMMENT ON COLUMN customer_master.customer_number IS 'Human-readable customer number from sequence (PLI: 1-XXXXXXXX, RPLI: 5-XXXXXXXX)';
COMMENT ON COLUMN customer_master.aadhaar_masked IS 'Masked Aadhaar format: XXXX-XXXX-1234 (last 4 digits only)';
COMMENT ON COLUMN customer_master.version IS 'Optimistic locking version for concurrent update protection';
