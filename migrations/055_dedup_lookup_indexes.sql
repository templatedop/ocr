-- 055_dedup_lookup_indexes.sql
-- Supports the rewritten dedup query (DeduplicationRepository.RunCheckAndLog)
-- and CustomerRepository.Search (`%` trigram operator).
--
-- RUN OUTSIDE A TRANSACTION (CONCURRENTLY):  psql -f migrations/055_dedup_lookup_indexes.sql
--
-- BEFORE RUNNING, see what already exists (avoid duplicate indexes):
--   SELECT tablename, indexname, indexdef FROM pg_indexes
--   WHERE schemaname='customer_core'
--     AND tablename IN ('customer_identity','customer_master');
-- If an index on customer_identity(aadhaar_hash) / (pan_hash) / (customer_id),
-- customer_master(date_of_birth) or the trigram GIN already exists, skip that line.

-- Aadhaar / PAN hash lookups (branches A and B of the candidate query).
CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_customer_identity_aadhaar_hash
    ON customer_core.customer_identity (aadhaar_hash) WHERE aadhaar_hash IS NOT NULL;
CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_customer_identity_pan_hash
    ON customer_core.customer_identity (pan_hash) WHERE pan_hash IS NOT NULL;

-- Per-customer EXISTS lookups on identity.
CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_customer_identity_customer_id
    ON customer_core.customer_identity (customer_id);

-- Exact normalised name (branch C). Expression must match the query text.
CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_customer_master_name_norm
    ON customer_core.customer_master
    (LOWER(TRIM(TRIM(first_name) || ' ' || TRIM(COALESCE(last_name, '')))));

-- DOB equality (branch D). 014_indexes.sql created idx_customer_dob on the old
-- column name `dob`; if the column was renamed to date_of_birth it is already
-- covered. Otherwise uncomment:
-- CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_customer_master_date_of_birth
--     ON customer_core.customer_master (date_of_birth);

-- Name search in CustomerRepository.Search uses idx_customer_search_gin
-- (migration 014). Verify it exists in the live DB.

ANALYZE customer_core.customer_identity;
ANALYZE customer_core.customer_master;
