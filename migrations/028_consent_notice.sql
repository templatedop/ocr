-- Migration: 028_consent_notice.sql
-- Purpose: Versioned store of consent notice texts. customer_consent.notice_version
--          references consent_notice.version so the exact wording a customer
--          agreed to can always be reproduced (DPDP Act 2023 record of consent).
--
-- Rule: exactly one active notice per consent_type at a time (partial unique index).
--       Publishing a new version = insert new row + flip is_active.

SET search_path TO customer_core, public;

CREATE TABLE IF NOT EXISTS consent_notice (
    id             BIGSERIAL PRIMARY KEY,

    consent_type   VARCHAR(50) NOT NULL CHECK (consent_type IN (
        'DATA_PROCESSING',
        'KYC_AADHAAR',
        'COMM_MARKETING'
    )),
    version        VARCHAR(20)  NOT NULL,   -- e.g. 'v1.0'
    notice_text    TEXT         NOT NULL,   -- full wording shown to the customer
    purpose        VARCHAR(500) NOT NULL,   -- short purpose stored on each consent row

    is_active      BOOLEAN   NOT NULL DEFAULT TRUE,
    effective_from TIMESTAMP NOT NULL DEFAULT NOW(),
    created_at     TIMESTAMP NOT NULL DEFAULT NOW(),

    CONSTRAINT uq_consent_notice_type_version UNIQUE (consent_type, version)
);

-- Only one active notice per consent_type.
CREATE UNIQUE INDEX IF NOT EXISTS uq_consent_notice_active
    ON consent_notice (consent_type)
    WHERE is_active;

COMMENT ON TABLE  consent_notice             IS 'Versioned consent notice texts. customer_consent.notice_version points here.';
COMMENT ON COLUMN consent_notice.version     IS 'Notice version tag agreed to by the customer, e.g. v1.0';
COMMENT ON COLUMN consent_notice.notice_text IS 'Full consent notice wording for this version';

-- ---------------------------------------------------------------------------
-- Seed v1.0 for each consent type.
-- ---------------------------------------------------------------------------
INSERT INTO consent_notice (consent_type, version, notice_text, purpose, is_active)
VALUES
(
    'DATA_PROCESSING', 'v1.0',
    'I authorise the Department of Posts (India Post) to collect, store, and process the personal data and documents I provide - including identity, contact, KYC, and financial details - for the purpose of onboarding, servicing, and administering my Postal Life Insurance / Rural Postal Life Insurance policy. I understand my data will be used only for these purposes and as required under applicable law, that I may withdraw this consent or request access to or correction of my data at any time by contacting the Department of Posts, and that my data will be retained only as long as necessary or as mandated by regulation.',
    'Collection, storage and processing of personal data for PLI/RPLI policy onboarding, servicing and administration.',
    TRUE
),
(
    'KYC_AADHAAR', 'v1.0',
    'I consent to the use of my Aadhaar / KYC details for the purpose of identity verification in connection with my Postal Life Insurance / Rural Postal Life Insurance policy, as permitted under applicable law. I understand these details will be used solely for identity verification.',
    'Use of Aadhaar/KYC details for identity verification as permitted by law.',
    TRUE
),
(
    'COMM_MARKETING', 'v1.0',
    'I agree to receive service and promotional communications from the Department of Posts regarding Postal Life Insurance products and services via SMS, email or WhatsApp. I understand this consent is optional and I may withdraw it at any time.',
    'Receiving service and promotional communications via SMS, email or WhatsApp.',
    TRUE
)
ON CONFLICT (consent_type, version) DO NOTHING;
