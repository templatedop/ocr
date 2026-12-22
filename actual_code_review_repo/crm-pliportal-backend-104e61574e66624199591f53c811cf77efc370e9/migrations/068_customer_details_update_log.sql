-- ============================================================================
-- Migration 068 - customer details update log
-- (PUT /v1/customer/:customer_id/details)
-- ============================================================================
-- One row per call of the customer details update API, whatever the result:
-- updated, updated with warnings, nothing changed (is_dob_editable false, or
-- only fields an eKYC customer cannot change), validation errors, customer not
-- found, duplicate Aadhaar / PAN rejections and server errors.
--
-- Only field NAMES are stored, never the Aadhaar / PAN / mobile / e-mail
-- values. For a duplicate rejection, duplicate_customer_ids lists the other
-- customers holding the value (input for CID merge).
--
-- No foreign key on customer_id: calls for unknown customers are logged too.
-- (066 and 067 are used by the DOB change and Aadhaar Data Vault work.)
-- ============================================================================

CREATE TABLE IF NOT EXISTS customer_core.customer_details_update_log (
    log_id                 bigserial    PRIMARY KEY,
    customer_id            int8         NOT NULL,
    updated_by             int8         NULL,
    http_status            int4         NOT NULL,
    -- UPDATED, UPDATED_WITH_WARNINGS, NOT_EDITABLE, NOTHING_UPDATED,
    -- VALIDATION_FAILED, DUPLICATE_REJECTED, NOT_FOUND, FAILED
    outcome                varchar(30)  NOT NULL,
    message                text         NULL,
    is_dob_editable        boolean      NULL,
    ekyc                   boolean      NULL,  -- flag on record (NULL: not read)
    ekyc_sent              boolean      NULL,  -- flag the caller sent
    sent_fields            text[]       NOT NULL DEFAULT '{}',
    updated_fields         text[]       NOT NULL DEFAULT '{}',
    ignored_fields         text[]       NOT NULL DEFAULT '{}',
    cleared_fields         text[]       NOT NULL DEFAULT '{}',  -- duplicate: own value removed
    shared_fields          text[]       NOT NULL DEFAULT '{}',  -- duplicate: own value kept (shared)
    duplicate_customer_ids int8[]       NOT NULL DEFAULT '{}',
    warnings               text[]       NOT NULL DEFAULT '{}',
    created_at             timestamp    NOT NULL DEFAULT now()
);

CREATE INDEX IF NOT EXISTS idx_customer_details_update_log_customer
    ON customer_core.customer_details_update_log (customer_id, created_at DESC);

CREATE INDEX IF NOT EXISTS idx_customer_details_update_log_outcome
    ON customer_core.customer_details_update_log (outcome, created_at DESC);

COMMENT ON TABLE customer_core.customer_details_update_log IS
    'One row per PUT /v1/customer/:customer_id/details call: result, warnings and duplicate Aadhaar/PAN rejections (field names only, no values)';
