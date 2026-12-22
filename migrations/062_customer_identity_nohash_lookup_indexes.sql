-- Supports the CID-merge fallback lookup that compares aadhaar_encrypted /
-- pan_encrypted directly for identity rows whose hash was never populated.
-- Partial indexes keep them small (only the un-hashed rows).
CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_customer_identity_aadhaar_nohash
    ON customer_core.customer_identity (aadhaar_encrypted)
    WHERE aadhaar_hash IS NULL AND aadhaar_encrypted IS NOT NULL;
CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_customer_identity_pan_nohash
    ON customer_core.customer_identity (pan_encrypted)
    WHERE pan_hash IS NULL AND pan_encrypted IS NOT NULL;
