-- ============================================================================
-- Migration 046 — Make last_name optional
-- ============================================================================
-- Customers (and name-change requests) may have no last name.
--   * customer_master.last_name            -> nullable
--   * name_change_detail.new_last_name     -> nullable
--   * name_version_history.last_name       -> nullable
--   * chk_last_name_valid                  -> allows NULL / empty, else same rules
--   * idx_customer_search_gin              -> rebuilt with COALESCE(last_name,'')
-- The tables live in different schemas depending on the environment
-- (public / customer_core / nfs), so each statement is applied to every schema
-- where the table exists. Idempotent.
-- ============================================================================
DO $$
DECLARE
    r RECORD;
BEGIN
    FOR r IN
        SELECT table_schema, table_name, column_name
          FROM information_schema.columns
         WHERE (table_name, column_name) IN (
                   ('customer_master',     'last_name'),
                   ('name_change_detail',  'new_last_name'),
                   ('name_version_history','last_name'))
           AND table_schema IN ('public', 'customer_core', 'nfs')
           AND is_nullable = 'NO'
    LOOP
        EXECUTE format('ALTER TABLE %I.%I ALTER COLUMN %I DROP NOT NULL',
                       r.table_schema, r.table_name, r.column_name);
    END LOOP;

    -- Relax the format constraint on name_change_detail.new_last_name.
    FOR r IN
        SELECT n.nspname AS table_schema, c.relname AS table_name
          FROM pg_constraint k
          JOIN pg_class c ON c.oid = k.conrelid
          JOIN pg_namespace n ON n.oid = c.relnamespace
         WHERE k.conname = 'chk_last_name_valid'
    LOOP
        EXECUTE format('ALTER TABLE %I.%I DROP CONSTRAINT chk_last_name_valid',
                       r.table_schema, r.table_name);
        EXECUTE format($c$ALTER TABLE %I.%I ADD CONSTRAINT chk_last_name_valid CHECK (
                new_last_name IS NULL OR TRIM(new_last_name) = '' OR
                (LENGTH(TRIM(new_last_name)) <= 100 AND new_last_name ~ '^[a-zA-Z\s]+$'))$c$,
                r.table_schema, r.table_name);
    END LOOP;
END $$;

-- Trigram search index: NULL last_name would make the whole expression NULL.
DO $$
DECLARE
    s text;
BEGIN
    FOR s IN
        SELECT schemaname FROM pg_indexes
         WHERE indexname = 'idx_customer_search_gin' AND tablename = 'customer_master'
    LOOP
        EXECUTE format('DROP INDEX %I.idx_customer_search_gin', s);
        EXECUTE format($i$CREATE INDEX idx_customer_search_gin ON %I.customer_master
            USING gin ((first_name || ' ' || COALESCE(middle_name, '') || ' ' || COALESCE(last_name, '')) gin_trgm_ops)$i$, s);
    END LOOP;
END $$;
