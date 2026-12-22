-- Migration: 006_customer_payment_instrument.sql
-- Purpose: Recurring payment mandates (ECS, NACH, SI, UPI AutoPay)
-- References: FR-CUST-010

CREATE TABLE IF NOT EXISTS customer_payment_instrument (
    id BIGSERIAL PRIMARY KEY,
    customer_id UUID NOT NULL REFERENCES customer_master(customer_id) ON DELETE CASCADE,
    bank_account_id BIGINT NOT NULL REFERENCES customer_bank_account(id) ON DELETE CASCADE,
    
    -- Payment instrument fields
    instrument_type VARCHAR(20) NOT NULL CHECK (instrument_type IN ('ECS', 'NACH', 'SI', 'UPI_AUTOPAY')),
    mandate_reference VARCHAR(50) NOT NULL,
    max_amount DECIMAL(12,2) NOT NULL CHECK (max_amount > 0),
    frequency VARCHAR(20) NOT NULL CHECK (frequency IN ('MONTHLY', 'QUARTERLY', 'HALF_YEARLY', 'YEARLY')),
    
    -- Validity period
    start_date DATE NOT NULL,
    end_date DATE,
    
    -- Status
    status VARCHAR(20) NOT NULL DEFAULT 'ACTIVE' CHECK (status IN ('ACTIVE', 'SUSPENDED', 'CANCELLED', 'EXPIRED')),
    
    -- Change tracking
    change_reason VARCHAR(500),
    approved_by VARCHAR(100),
    
    -- Record metadata
    created_at TIMESTAMP NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMP NOT NULL DEFAULT NOW(),
    
    CONSTRAINT chk_end_date CHECK (end_date IS NULL OR end_date > start_date),
    CONSTRAINT unique_mandate_reference UNIQUE (instrument_type, mandate_reference)
);

COMMENT ON TABLE customer_payment_instrument IS 'Recurring payment mandates linked to bank accounts';
COMMENT ON COLUMN customer_payment_instrument.mandate_reference IS 'Unique mandate ID per instrument_type';
COMMENT ON COLUMN customer_payment_instrument.start_date IS 'Mandate start date - cannot be in the past';
