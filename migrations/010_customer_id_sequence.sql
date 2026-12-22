-- Migration: 010_customer_id_sequence.sql
-- Purpose: Customer number sequence configuration (PLI vs RPLI series)
-- References: BR-CUST-006

CREATE TABLE IF NOT EXISTS customer_id_sequence (
    id SERIAL PRIMARY KEY,
    product_type VARCHAR(10) NOT NULL UNIQUE CHECK (product_type IN ('PLI', 'RPLI')),
    series_prefix VARCHAR(2) NOT NULL UNIQUE,
    sequence_name VARCHAR(50) NOT NULL UNIQUE,
    current_value BIGINT NOT NULL DEFAULT 0,
    description VARCHAR(200),
    
    -- Record metadata
    created_at TIMESTAMP NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMP NOT NULL DEFAULT NOW()
);

COMMENT ON TABLE customer_id_sequence IS 'Customer number sequence configuration - separate series for PLI (1-XXXXXXXX) and RPLI (5-XXXXXXXX)';
COMMENT ON COLUMN customer_id_sequence.series_prefix IS 'Customer number prefix: 1 for PLI, 5 for RPLI';
COMMENT ON COLUMN customer_id_sequence.sequence_name IS 'PostgreSQL sequence name to use for generating customer numbers';
