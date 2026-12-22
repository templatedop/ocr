-- Migration: 012_deduplication_result.sql
-- Purpose: Audit trail of deduplication checks performed
-- References: FR-CUST-014

CREATE TABLE IF NOT EXISTS deduplication_result (
    id BIGSERIAL PRIMARY KEY,
    event_id VARCHAR(100) NOT NULL UNIQUE,
    
    -- Input data for dedup check
    input_first_name VARCHAR(100),
    input_last_name VARCHAR(100),
    input_dob DATE,
    input_aadhaar_masked VARCHAR(14),
    input_pan_number VARCHAR(10),
    
    -- Dedup result
    matches_found INT NOT NULL DEFAULT 0,
    highest_score INT NOT NULL DEFAULT 0,
    recommendation VARCHAR(20) NOT NULL CHECK (recommendation IN ('EXACT', 'PROBABLE', 'POSSIBLE', 'NONE')),
    
    -- Matched customer (if any)
    matched_customer_id UUID REFERENCES customer_master(customer_id) ON DELETE SET NULL,
    matched_customer_number VARCHAR(20),
    matched_fields TEXT[],
    
    -- Full match result (JSON array of all matches)
    match_details JSONB,
    
    -- Metadata
    check_duration_ms INT,
    error_message TEXT,
    
    -- Record metadata
    created_at TIMESTAMP NOT NULL DEFAULT NOW()
);

COMMENT ON TABLE deduplication_result IS 'Audit trail of deduplication checks - stores results for compliance and debugging';
COMMENT ON COLUMN deduplication_result.event_id IS 'Unique event ID for idempotency - typically workflow execution ID';
COMMENT ON COLUMN deduplication_result.recommendation IS 'EXACT (score ≥90), PROBABLE (≥60), POSSIBLE (≥30), NONE (<30)';
COMMENT ON COLUMN deduplication_result.match_details IS 'Full JSON array of all matches with scores and matched fields';
