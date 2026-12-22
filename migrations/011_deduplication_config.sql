-- Migration: 011_deduplication_config.sql
-- Purpose: Configurable deduplication match rules and weights
-- References: BR-CUST-007, FR-CUST-014

CREATE TABLE IF NOT EXISTS deduplication_config (
    id SERIAL PRIMARY KEY,
    match_field VARCHAR(50) NOT NULL UNIQUE,
    match_method VARCHAR(20) NOT NULL CHECK (match_method IN ('EXACT', 'TRIGRAM', 'FUZZY')),
    score_weight INT NOT NULL CHECK (score_weight >= 0 AND score_weight <= 100),
    is_enabled BOOLEAN NOT NULL DEFAULT true,
    threshold DECIMAL(3,2),
    description VARCHAR(200),
    
    -- Record metadata
    created_at TIMESTAMP NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMP NOT NULL DEFAULT NOW()
);

COMMENT ON TABLE deduplication_config IS 'Configurable deduplication match rules - defines which fields to match and their weights';
COMMENT ON COLUMN deduplication_config.match_field IS 'Field to match: aadhaar_masked, pan_number, name, dob';
COMMENT ON COLUMN deduplication_config.match_method IS 'Match method: EXACT (=), TRIGRAM (similarity), FUZZY (Levenshtein)';
COMMENT ON COLUMN deduplication_config.score_weight IS 'Score weight (0-100) - total weights across enabled rules should sum to 100';
COMMENT ON COLUMN deduplication_config.threshold IS 'Minimum similarity threshold for TRIGRAM/FUZZY (e.g., 0.6 = 60% similar)';
