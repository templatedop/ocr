-- Migration: 027_customer_consent.sql
-- Purpose: Immutable, append-only consent ledger captured at onboarding.
--          Complies with the DPDP Act, 2023 (consent as lawful basis).
-- References: FR-CUST-CONSENT
--
-- Design: This table is APPEND-ONLY. A consent is never UPDATEd or DELETEd.
--         Withdrawal is recorded as a new row with consent_status = 'WITHDRAWN'.
--         Current state = latest row per (customer_id, consent_type).

SET search_path TO customer_core, public;

CREATE TABLE IF NOT EXISTS customer_consent (
    id               BIGSERIAL PRIMARY KEY,
    customer_id      BIGINT NOT NULL REFERENCES customer_master(customer_id) ON DELETE CASCADE,

    consent_type     VARCHAR(50) NOT NULL CHECK (consent_type IN (
        'DATA_PROCESSING',   -- mandatory lawful-basis consent
        'KYC_AADHAAR',       -- Aadhaar/KYC use for identity verification
        'COMM_MARKETING'     -- optional marketing / promotional communication
    )),
    consent_status   VARCHAR(20) NOT NULL CHECK (consent_status IN ('GRANTED', 'WITHDRAWN')),

    notice_version   VARCHAR(20)  NOT NULL,   -- version of the consent notice the user agreed to
    purpose          VARCHAR(500) NOT NULL,   -- human-readable purpose of processing

    -- Provenance / proof of consent
    captured_channel VARCHAR(30) NOT NULL DEFAULT 'PORTAL' CHECK (captured_channel IN ('PORTAL', 'OFFICE', 'MOBILE')),
    source_ip        VARCHAR(45),             -- IPv4/IPv6 of the data principal at capture time
    captured_by      VARCHAR(100),            -- officer id/name when captured at a counter

    consented_at     TIMESTAMP NOT NULL DEFAULT NOW(),
    created_at       TIMESTAMP NOT NULL DEFAULT NOW()
);

-- Fetch current status per consent type efficiently (latest row wins).
CREATE INDEX IF NOT EXISTS idx_consent_customer_type
    ON customer_consent (customer_id, consent_type, consented_at DESC);

COMMENT ON TABLE  customer_consent                  IS 'Append-only consent ledger per DPDP Act 2023. Never UPDATE/DELETE; withdrawal = new WITHDRAWN row.';
COMMENT ON COLUMN customer_consent.consent_type     IS 'DATA_PROCESSING (mandatory), KYC_AADHAAR, COMM_MARKETING (optional)';
COMMENT ON COLUMN customer_consent.consent_status   IS 'GRANTED or WITHDRAWN';
COMMENT ON COLUMN customer_consent.notice_version   IS 'Version of the consent notice text the customer agreed to';
COMMENT ON COLUMN customer_consent.source_ip        IS 'IP address of the data principal at time of consent (proof of consent)';
