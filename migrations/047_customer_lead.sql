-- ============================================================================
-- Migration 047 — Customer lead capture via mobile OTP (no service request)
-- ============================================================================
-- Flow:
--   POST /v1/customer/lead/otp/request  -> row in lead_otp (OTP hash only)
--   POST /v1/customer/lead/otp/verify   -> on a correct OTP, lead_otp is marked
--                                          used AND customer_lead is inserted,
--                                          in ONE transaction.
-- No service_request / ticket is created for this journey.
-- ============================================================================

SET search_path TO customer_core, public;

CREATE TABLE IF NOT EXISTS lead_otp (
    request_id     UUID         PRIMARY KEY,
    otp_id         UUID         NOT NULL UNIQUE,          -- returned as otp_reference_id
    mobile_number  VARCHAR(10)  NOT NULL
                   CONSTRAINT chk_lead_otp_mobile CHECK (mobile_number ~ '^[6-9][0-9]{9}$'),
    otp_hash       VARCHAR(64)  NOT NULL,                 -- hex HMAC-SHA256(secret, request_id|otp); never the plain OTP
    attempts       INTEGER      NOT NULL DEFAULT 0,
    max_attempts   INTEGER      NOT NULL DEFAULT 3,
    is_used        BOOLEAN      NOT NULL DEFAULT FALSE,
    expires_at     TIMESTAMPTZ  NOT NULL,
    verified_at    TIMESTAMPTZ,
    created_at     TIMESTAMPTZ  NOT NULL DEFAULT now()
);

-- supports the per-mobile "N OTP requests per window" rate limit
CREATE INDEX IF NOT EXISTS idx_lead_otp_mobile_created
    ON lead_otp (mobile_number, created_at DESC);

CREATE TABLE IF NOT EXISTS customer_lead (
    lead_id                UUID         PRIMARY KEY,
    request_id             UUID         NOT NULL UNIQUE
                           REFERENCES lead_otp (request_id),   -- one lead per verified OTP; makes retries idempotent
    is_defence_personnel   BOOLEAN      NOT NULL,
    gender                 VARCHAR(10)  NOT NULL
                           CONSTRAINT chk_customer_lead_gender CHECK (gender IN ('MALE', 'FEMALE', 'OTHER')),
    name                   VARCHAR(100) NOT NULL,
    mobile_number          VARCHAR(10)  NOT NULL
                           CONSTRAINT chk_customer_lead_mobile CHECK (mobile_number ~ '^[6-9][0-9]{9}$'),
    dob                    DATE         NOT NULL
                           CONSTRAINT chk_customer_lead_dob CHECK (dob <= CURRENT_DATE),
    pincode                VARCHAR(6)   NOT NULL
                           CONSTRAINT chk_customer_lead_pincode CHECK (pincode ~ '^[1-9][0-9]{5}$'),
    is_rural               BOOLEAN      NOT NULL,
    otp_verified_at        TIMESTAMPTZ  NOT NULL,
    created_at             TIMESTAMPTZ  NOT NULL DEFAULT now()
);

CREATE INDEX IF NOT EXISTS idx_customer_lead_mobile ON customer_lead (mobile_number);

COMMENT ON TABLE  lead_otp      IS 'OTP requests for the customer lead capture journey (no service request)';
COMMENT ON TABLE  customer_lead IS 'Customer details captured after successful mobile OTP verification';
COMMENT ON COLUMN customer_lead.is_defence_personnel IS 'Applicant declared as defence personnel';
COMMENT ON COLUMN customer_lead.is_rural             IS 'Applicant declared as residing in a rural area';
