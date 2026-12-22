-- ============================================================================
-- Migration: 058_payment_transaction_final_status_default_pending.sql
-- Description: 1. payment_transaction.final_status defaults to 'PENDING'
--                 instead of NULL. The callback / status check still overwrite
--                 it with SUCCESS, FAILED or PENDING. Existing NULL rows are
--                 backfilled to PENDING.
--
--              2. Rows whose indent create failed (indent_status = 'FAILED')
--                 keep final_status = 'PENDING' but are completed so every
--                 Kafka-stream column is populated. Only values that are still
--                 NULL are filled; nothing already stored is overwritten:
--                   rrn, bank_transaction_id, reference_number = '0'
--                   indent_created_at     = created_at (a timestamp cannot be 0)
--                   service_rendered_*    = NOT_RENDERED / false / amount 0
--                   is_refund_eligible    = true, refund_type FULL,
--                   refund_amount, eligible_refund_amount,
--                   remaining_refundable_amount = indent_amount
--                 New failed rows get the same values from
--                 PaymentTransactionRepository.MarkCreateFailed.
--
--              Code that tested "final_status IS NULL" must also accept
--              PENDING (FindStuckInitiated is updated in the same change).
-- Schema:      customer_core
-- ============================================================================

BEGIN;

SET search_path TO customer_core, public;

ALTER TABLE customer_core.payment_transaction
    ALTER COLUMN final_status SET DEFAULT 'PENDING';

UPDATE customer_core.payment_transaction
   SET final_status = 'PENDING'
 WHERE final_status IS NULL;

UPDATE customer_core.payment_transaction
   SET rrn                         = COALESCE(rrn, '0'),
       bank_transaction_id         = COALESCE(bank_transaction_id, '0'),
       reference_number            = COALESCE(reference_number, '0'),
       indent_created_at           = COALESCE(indent_created_at, created_at),
       service_rendered_status     = COALESCE(service_rendered_status, FALSE),
       service_rendered_state      = COALESCE(service_rendered_state, 'NOT_RENDERED'),
       service_rendered_amount     = COALESCE(service_rendered_amount, 0),
       service_rendered_at         = COALESCE(service_rendered_at, NOW()),
       is_refund_eligible          = COALESCE(is_refund_eligible, TRUE),
       refund_type                 = COALESCE(refund_type, 'FULL'),
       refund_amount               = COALESCE(refund_amount, indent_amount),
       eligible_refund_amount      = COALESCE(eligible_refund_amount, indent_amount),
       remaining_refundable_amount = COALESCE(remaining_refundable_amount, indent_amount)
 WHERE indent_status = 'FAILED';

COMMENT ON COLUMN customer_core.payment_transaction.final_status IS
    'SUCCESS / FAILED / PENDING. Defaults to PENDING until the callback or a status check reports the outcome.';

COMMIT;

-- ROLLBACK (manual):
--   ALTER TABLE customer_core.payment_transaction ALTER COLUMN final_status DROP DEFAULT;
--   (the backfilled values are not reverted)
