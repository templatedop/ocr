-- Migration: 007_customer_additional_info.sql
-- Purpose: Supplementary customer fields (marks of ID, female-specific, children's policy)
-- References: FR-CUST-012

CREATE TABLE IF NOT EXISTS customer_additional_info (
    id BIGSERIAL PRIMARY KEY,
    customer_id UUID NOT NULL REFERENCES customer_master(customer_id) ON DELETE CASCADE,
    
    -- Identification marks
    marks_of_id_1 VARCHAR(200),
    marks_of_id_2 VARCHAR(200),
    
    -- Female-specific fields
    num_children INT CHECK (num_children >= 0),
    date_last_delivery DATE,
    expected_month_of_delivery VARCHAR(7),
    
    -- Children's Policy fields
    mothers_name VARCHAR(200),
    parents_policy_number VARCHAR(20),
    
    -- Other fields
    age_proof_type VARCHAR(30) CHECK (age_proof_type IN ('STANDARD', 'NON_STANDARD', NULL)),
    policy_taken_under VARCHAR(20) CHECK (policy_taken_under IN ('INDIVIDUAL', 'HUF', 'MWPA', 'OTHER', NULL)),
    
    -- JSON fields for complex structures
    huf_details JSONB,
    mwpa_details JSONB,
    
    -- Change tracking
    change_reason VARCHAR(500),
    approved_by VARCHAR(100),
    
    -- Record metadata
    created_at TIMESTAMP NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMP NOT NULL DEFAULT NOW(),
    
    CONSTRAINT unique_customer_additional_info UNIQUE (customer_id)
);

COMMENT ON TABLE customer_additional_info IS 'Supplementary customer information - 1-to-1 with customer_master';
COMMENT ON COLUMN customer_additional_info.expected_month_of_delivery IS 'Format: YYYY-MM (for married female customers)';
COMMENT ON COLUMN customer_additional_info.huf_details IS 'JSON: {karta: {...}, coparceners: [{...}, ...]} for HUF policies';
COMMENT ON COLUMN customer_additional_info.mwpa_details IS 'JSON: {trustee: {...}} for MWPA policies';
