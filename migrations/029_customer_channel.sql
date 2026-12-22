-- Migration: 029_customer_channel.sql
-- Purpose: Capture the origination channel of a customer (CPC/AGENT/MOBILE/WEBSITE)
--          and realign customer_consent.captured_channel to the same enum so the
--          consent record reflects the channel the customer actually used.

SET search_path TO customer_core, public;

-- ---------------------------------------------------------------------------
-- 1. customer_master.channel — how this customer was originated.
--    Nullable: historical rows predate this column. The API enforces it as
--    required for all new customers.
-- ---------------------------------------------------------------------------
ALTER TABLE customer_master
    ADD COLUMN IF NOT EXISTS channel VARCHAR(20);

ALTER TABLE customer_master
    DROP CONSTRAINT IF EXISTS chk_customer_master_channel;

ALTER TABLE customer_master
    ADD CONSTRAINT chk_customer_master_channel
    CHECK (channel IS NULL OR channel IN ('IMSCPC', 'IMS', 'CP', 'AP','DAK_SEWA','WEBSITE'));

COMMENT ON COLUMN customer_master.channel IS 'Origination channel: IMSCPC, IMS, CP, AP,DAK_SEWA,WEBSITE';

-- ---------------------------------------------------------------------------
-- 2. customer_consent.captured_channel — realign enum to match.
--    Map any existing values from the old enum (PORTAL/OFFICE/MOBILE).
-- ---------------------------------------------------------------------------
ALTER TABLE customer_consent
    DROP CONSTRAINT IF EXISTS customer_consent_captured_channel_check;

UPDATE customer_consent
SET    captured_channel = CASE captured_channel
                              WHEN 'PORTAL' THEN 'WEBSITE'
                              WHEN 'OFFICE' THEN 'CPC'
                              ELSE captured_channel
                          END
WHERE  captured_channel IN ('PORTAL', 'OFFICE');

ALTER TABLE customer_consent
    ALTER COLUMN captured_channel SET DEFAULT 'WEBSITE';

ALTER TABLE customer_consent
    ADD CONSTRAINT customer_consent_captured_channel_check
    CHECK (captured_channel IN ('CPC', 'AGENT', 'MOBILE', 'WEBSITE'));

COMMENT ON COLUMN customer_consent.captured_channel IS 'Channel the consent was captured through: CPC, AGENT, MOBILE, WEBSITE';
