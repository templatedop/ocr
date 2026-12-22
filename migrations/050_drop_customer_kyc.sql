-- ============================================================================
-- Migration: 050_drop_customer_kyc.sql
-- Description: Phase 2 of retiring customer_core.customer_kyc. Run only after
--              049 AND after the build that no longer reads or writes
--              customer_kyc is deployed everywhere.
--
--              Refuses to drop if any document still depends on customer_kyc
--              for its customer link (i.e. 049 did not cover it).
-- Schema:      customer_core
-- ============================================================================

BEGIN;

DO $$
DECLARE
    orphaned bigint := 0;
BEGIN
    IF EXISTS (
        SELECT 1 FROM information_schema.columns
        WHERE table_schema = 'customer_core'
          AND table_name   = 'customer_kyc'
          AND column_name  = 'req_id'
    ) THEN
        SELECT count(*) INTO orphaned
        FROM customer_core.customer_document d
        JOIN customer_core.customer_kyc k ON d.request_id::text = k.req_id::text
        WHERE d.customer_id IS NULL;

        IF orphaned > 0 THEN
            RAISE EXCEPTION
                'customer_kyc still links % document(s) with NULL customer_id; run 049 first', orphaned;
        END IF;
    END IF;
END $$;

DROP TABLE IF EXISTS customer_core.customer_kyc;

COMMIT;

-- ROLLBACK (manual): restore from backup; the table held req_id/customer_id
-- links and optional identifier columns that are not recreated here.
