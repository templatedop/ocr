-- Migration: 004_customer_employment.sql
-- Purpose: Customer employment information (relevant for PLI government employees)
-- References: FR-CUST-008

CREATE TABLE IF NOT EXISTS customer_employment (
    id BIGSERIAL PRIMARY KEY,
    customer_id UUID NOT NULL REFERENCES customer_master(customer_id) ON DELETE CASCADE,
    
    -- Employment fields
    occupation VARCHAR(100) NOT NULL,
    pao_ddo_code VARCHAR(30),
    organization VARCHAR(200),
    designation VARCHAR(100),
    date_of_entry DATE,
    superior_designation VARCHAR(100),
    monthly_income DECIMAL(12,2) CHECK (monthly_income >= 0),
    qualification VARCHAR(100),
    
    -- Lifecycle
    is_active BOOLEAN NOT NULL DEFAULT true,
    
    -- Change tracking
    change_reason VARCHAR(500),
    approved_by VARCHAR(100),
    
    -- Record metadata
    created_at TIMESTAMP NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMP NOT NULL DEFAULT NOW(),
    
    CONSTRAINT unique_customer_employment UNIQUE (customer_id)
);

COMMENT ON TABLE customer_employment IS 'Customer employment details - 1-to-1 with customer_master';
COMMENT ON COLUMN customer_employment.pao_ddo_code IS 'PAO/DDO code for government employees - used for salary deduction billing';
COMMENT ON COLUMN customer_employment.date_of_entry IS 'Date of joining organization - cannot be future date';



-- Migration: 038_customer_employment_history.sql
-- Purpose: Drop unique constraint on customer_id to allow employment history

ALTER TABLE customer_employment DROP CONSTRAINT IF EXISTS unique_customer_employment;
