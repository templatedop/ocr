-- 065_customer_identity_nohash_sha256_indexes.sql
--
-- Fixes the slow CID-merge duplicate lookup (repo/postgres/deduplication_repo.go,
-- ~1.7 s per call: four full scans of customer_identity, ~15.4M rows).
--
-- The fallback branches match identity rows whose aadhaar_hash / pan_hash was never
-- populated. Two changes make them index-served:
--   1. The query now filters on `*_hash IS NULL` instead of `COALESCE(*_hash, '') = ''`,
--      so the 062 partial indexes (WHERE *_hash IS NULL AND *_encrypted IS NOT NULL)
--      serve the direct `*_encrypted = convert_to($n, 'UTF8')` compare. Safe because the
--      hash columns hold no '' values (checked 2026-12-01: 0 empty, 298,427 NULL
--      aadhaar_hash, 4,181,261 NULL pan_hash).
--   2. The indexes below serve the `encode(sha256(*_encrypted), 'hex') = $n` compare,
--      which had no index at all. The expression and WHERE must stay exactly in step
--      with the query text or the planner will not use them.
--
-- RUN OUTSIDE A TRANSACTION: CREATE INDEX CONCURRENTLY cannot run inside one.
-- If a CONCURRENTLY build fails it leaves an INVALID index behind; check with
--   SELECT c.relname, i.indisvalid FROM pg_index i JOIN pg_class c ON c.oid = i.indexrelid
--   WHERE c.relname LIKE 'idx_customer_identity_%_nohash_sha256';
-- and DROP INDEX CONCURRENTLY the invalid one before running this file again.

CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_customer_identity_aadhaar_nohash_sha256
    ON customer_core.customer_identity ((encode(sha256(aadhaar_encrypted), 'hex')))
    WHERE aadhaar_hash IS NULL AND aadhaar_encrypted IS NOT NULL;

CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_customer_identity_pan_nohash_sha256
    ON customer_core.customer_identity ((encode(sha256(pan_encrypted), 'hex')))
    WHERE pan_hash IS NULL AND pan_encrypted IS NOT NULL;

ANALYZE customer_core.customer_identity;
