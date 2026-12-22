-- Migration: 005_customer_bank_account.sql
-- Purpose: Customer bank accounts with encrypted account numbers
-- References: BR-CUST-004, FR-CUST-009

CREATE TABLE IF NOT EXISTS customer_bank_account (
    id BIGSERIAL PRIMARY KEY,
    customer_id UUID NOT NULL REFERENCES customer_master(customer_id) ON DELETE CASCADE,
    
    -- Bank account fields
    account_number_encrypted BYTEA NOT NULL,
    account_number_masked VARCHAR(20) NOT NULL,
    ifsc_code VARCHAR(11) NOT NULL,
    bank_name VARCHAR(100) NOT NULL,
    branch_name VARCHAR(100),
    account_type VARCHAR(20) NOT NULL CHECK (account_type IN ('SAVINGS', 'CURRENT', 'POSB', 'IPPB')),
    
    -- Purpose and priority
    purpose VARCHAR(30) NOT NULL CHECK (purpose IN ('PAYOUT', 'PREMIUM_COLLECTION', 'BOTH')),
    is_primary BOOLEAN NOT NULL DEFAULT false,
    
    -- Lifecycle
    is_active BOOLEAN NOT NULL DEFAULT true,
    
    -- Change tracking
    change_reason VARCHAR(500),
    approved_by VARCHAR(100),
    
    -- Record metadata
    created_at TIMESTAMP NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMP NOT NULL DEFAULT NOW()
);

COMMENT ON TABLE customer_bank_account IS 'Customer bank accounts - account_number encrypted at rest using AES-256 (BR-CUST-004)';
COMMENT ON COLUMN customer_bank_account.account_number_encrypted IS 'AES-256-GCM encrypted account number (BYTEA)';
COMMENT ON COLUMN customer_bank_account.account_number_masked IS 'Masked format: ****1234 (last 4 digits visible)';
COMMENT ON COLUMN customer_bank_account.ifsc_code IS 'Format: 4 alpha + 0 + 6 alphanum (e.g., SBIN0001234)';
COMMENT ON COLUMN customer_bank_account.is_primary IS 'Exactly one primary account per purpose recommended';
