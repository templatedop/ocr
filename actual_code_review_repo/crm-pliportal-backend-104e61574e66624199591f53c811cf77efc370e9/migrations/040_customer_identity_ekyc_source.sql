-- ═══════════════════════════════════════════════════════════════════
-- Migration: record HOW a customer's eKYC was performed
--
-- Until now customer_identity carried only `ekyc` (a boolean) and
-- `reference_key` (the UIDAI vault handle produced by the Aadhaar OTP
-- eKYC flow). With DigiLocker (Meri Pehchaan) added as a second eKYC
-- channel there is no way to tell the two apart after the fact —
-- DigiLocker's e-Aadhaar response carries no reference_key at all, so
-- "reference_key is empty" cannot be used as a proxy either.
--
-- ekyc_source makes the channel explicit:
--   EAADHAR    — Aadhaar OTP eKYC via the AUA/KUA vault (reference_key set)
--   DIGILOCKER — DigiLocker e-Aadhaar pull        (reference_key absent)
--
-- Nullable: legacy rows predate the column and rows created without eKYC
-- have no source at all.
-- ═══════════════════════════════════════════════════════════════════

BEGIN;

SET search_path TO customer_core, public;

ALTER TABLE customer_core.customer_identity
    ADD COLUMN IF NOT EXISTS ekyc_source VARCHAR(20);

-- Backfill: every existing eKYC row was completed through the Aadhaar OTP
-- vault flow, which is the only channel that existed before DigiLocker.
UPDATE customer_core.customer_identity
SET ekyc_source = 'EAADHAR'
WHERE ekyc_source IS NULL
  AND ekyc IS TRUE
  AND reference_key IS NOT NULL
  AND reference_key <> '';

DO $$
BEGIN
    IF NOT EXISTS (
        SELECT 1 FROM pg_constraint
        WHERE conname = 'chk_customer_identity_ekyc_source'
    ) THEN
        ALTER TABLE customer_core.customer_identity
            ADD CONSTRAINT chk_customer_identity_ekyc_source
                CHECK (ekyc_source IS NULL OR ekyc_source IN ('DIGILOCKER', 'EAADHAR'));
    END IF;
END $$;

CREATE INDEX IF NOT EXISTS idx_customer_identity_ekyc_source
    ON customer_core.customer_identity (ekyc_source);

COMMENT ON COLUMN customer_core.customer_identity.ekyc_source IS
    'Channel the eKYC was performed through: EAADHAR (Aadhaar OTP via UIDAI vault, sets reference_key) or DIGILOCKER (DigiLocker e-Aadhaar, no reference_key). NULL for non-eKYC/legacy rows.';

COMMIT;
