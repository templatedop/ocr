-- 064_customer_lookup_perf_indexes.sql
--
-- Indexes for slow queries seen in pg_stat_statements on customercoredb.
--
-- RUN OUTSIDE A TRANSACTION: CREATE INDEX CONCURRENTLY cannot run inside one.
-- If your migration runner wraps each file in a transaction, run this file with
-- transactions disabled. CONCURRENTLY does not block writes while it builds.
--
-- If a CONCURRENTLY build fails it leaves an INVALID index behind; check with
--   SELECT c.relname, i.indisvalid FROM pg_index i JOIN pg_class c ON c.oid = i.indexrelid
--   WHERE c.relname IN ('idx_customer_address_log_cust_action', 'idx_customer_identity_reference_key');
-- and DROP INDEX CONCURRENTLY the invalid one before running this file again.

-- 1. customer_address_log — AddressChangeRepository.GetOldAddressFromLog
--    (repo/postgres/address_change.go):
--      WHERE customer_id = $1 AND address_type = $2 AND action = 'UPDATE_OLD'
--      ORDER BY log_id DESC LIMIT 1
--    and its fallback without address_type. The table only had its primary key,
--    so every call scanned the whole log from disk (mean ~10.8 s, max ~32.6 s).
--    The table is trigger-fed on every customer_address INSERT / UPDATE / DELETE
--    and keeps growing. Column order serves both queries:
--    (customer_id, action) for the fallback, + address_type for the main lookup,
--    log_id DESC for the ORDER BY ... LIMIT 1.
CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_customer_address_log_cust_action
    ON customer_core.customer_address_log (customer_id, action, address_type, log_id DESC);

-- 2. customer_identity.reference_key — CustomerRepository.SearchCustomerIDs
--    (Aadhaar search: reference_key = $n) and CheckReferenceKeyOwner (eKYC).
--    Already present on customercoredb (created outside these migrations);
--    IF NOT EXISTS makes this a no-op there and creates it where it is missing.
CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_customer_identity_reference_key
    ON customer_core.customer_identity (reference_key)
    WHERE reference_key IS NOT NULL;

ANALYZE customer_core.customer_address_log;
ANALYZE customer_core.customer_identity;
