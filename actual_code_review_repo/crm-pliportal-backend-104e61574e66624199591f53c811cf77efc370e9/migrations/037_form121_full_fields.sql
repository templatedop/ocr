-- ============================================================================
-- Migration: 037_form121_full_fields.sql
-- Description: Aligns the Form 121 journey with the notified form (Form No.
--              121, rule 211 — "Declaration under section 393(6) for receipt
--              of certain incomes without deduction of tax").
--
--              Migration 035 modelled the 15G/15H-era subset. This migration
--              captures every field of Part A and Part B, and corrects two
--              structural assumptions in the UIN model.
--
-- ----------------------------------------------------------------------------
-- A. UIN MODEL CORRECTIONS
-- ----------------------------------------------------------------------------
--   A.1  Uniqueness is per DECLARATION, not per customer/PAN per tax year.
--        035 enforced one active UIN per customer_id per tax_year AND one per
--        pan_number per tax_year. Part A fields 11, 11(a) and 11(b) of the
--        notified form explicitly contemplate a declarant filing MULTIPLE
--        Form 121s during the same tax year ("Details of Form No. 121 other
--        than this form filed during the tax year") — the second one is
--        impossible under 035's indexes. Both partial unique indexes are
--        dropped and replaced by a unique index on request_id.
--
--        The customer_id/PAN cross-check is NOT removed — it moves from a
--        hard uniqueness constraint to an advisory duplicate-CID flag
--        (uin_registry.cid_mismatch_flag). See repo/postgres/form_121.go.
--
--   A.2  UIN is allotted per QUARTER of the tax year (Note 8: the person
--        responsible for paying "shall allot a unique identification number
--        to all Form No. 121 received by him during a quarter of the tax year
--        and report the same in TDS statement furnished for the same
--        quarter"). A `quarter` column is added to both the declaration and
--        the registry, derived from the date the declaration was RECEIVED
--        (Part B field 18) — not from NOW(), because a paper form received at
--        a counter can be indexed in a later quarter.
--
--        IMPORTANT — the sequence deliberately does NOT reset per quarter.
--        The notified 26-character UIN encodes only the tax year, so a
--        per-quarter reset would compose Q1 seq #7 and Q2 seq #7 into the
--        SAME 26-character string (same year, same TAN) — a primary key
--        collision. The sequence stays annual (customer_core.uin_sequence,
--        keyed on tax_year); `quarter` is a reporting attribute only.
--        The UIN format itself is UNCHANGED.
--
-- ----------------------------------------------------------------------------
-- B. FIELD CAPTURE
-- ----------------------------------------------------------------------------
--   Part A  1, 2, 4, 5, 5(a), 6, 7, 9, 11(a), 11(b), 12, 14 + declaration block
--   Part B  1-7 (deductor, new table), 11, 18 + verification block
--
--   Deprecated by this migration (15G/15H fields with no Form 121 equivalent;
--   superseded by Part A field 14 / the prior-ITR table):
--     - form_121_declaration.assessed_to_tax
--     - form_121_declaration.last_assessment_year
--   Both are left in place, nullable, for existing rows. Stop populating them.
--
-- Schema:      customer_core (matches 035).
--
-- Transactions: this migration is fully transactional — no ALTER TYPE ... ADD
--               VALUE is used (enumerations are CHECK constraints, matching
--               035's declarant_type convention).
--
-- Depends on:  035_form121_uin.sql
-- ============================================================================

BEGIN;

SET search_path TO customer_core, public;


-- ===========================================================================
-- SECTION 1 — UIN REGISTRY: uniqueness change + quarter
-- ===========================================================================

-- 1.1  Drop the two partial unique indexes from 035 (see A.1 above).
--      The plain lookup indexes idx_uin_registry_customer / _pan / _taxyear
--      created by 035 are retained — only the UNIQUEness goes away.
DROP INDEX IF EXISTS customer_core.uq_uin_registry_customer_taxyear;
DROP INDEX IF EXISTS customer_core.uq_uin_registry_pan_taxyear;

-- 1.2  One UIN per declaration request. request_id is nullable in 035, so the
--      index is partial; in practice every issued row carries one.
--
--      PRE-FLIGHT — run this on every target database BEFORE the migration.
--      If it returns any row, this CREATE UNIQUE INDEX aborts the migration:
--        SELECT request_id, count(*)
--          FROM customer_core.uin_registry
--         WHERE request_id IS NOT NULL
--         GROUP BY request_id HAVING count(*) > 1;
--      Duplicates can only exist where a UIN was deactivated and re-issued
--      against the same request. If that is a workflow you need to keep, add
--      "AND is_active" to the predicate below and accept that re-issuance
--      stays possible; otherwise resolve the rows first.
CREATE UNIQUE INDEX IF NOT EXISTS uq_uin_registry_request
    ON customer_core.uin_registry (request_id)
    WHERE request_id IS NOT NULL;

-- 1.3  Quarter of the tax year in which the declaration was RECEIVED
--      (Note 8). Q1 = Apr-Jun, Q2 = Jul-Sep, Q3 = Oct-Dec, Q4 = Jan-Mar.
ALTER TABLE customer_core.uin_registry
    ADD COLUMN IF NOT EXISTS quarter CHAR(2);

ALTER TABLE customer_core.uin_registry
    ADD COLUMN IF NOT EXISTS declaration_received_date DATE;

-- Advisory duplicate-CID marker (A.1). TRUE when the customer_id and PAN on
-- this declaration disagree with an existing active row — recorded rather
-- than rejected, so the CID-merge journey can pick it up.
ALTER TABLE customer_core.uin_registry
    ADD COLUMN IF NOT EXISTS cid_mismatch_flag BOOLEAN NOT NULL DEFAULT FALSE;

-- Backfill existing rows from issued_at, then constrain.
-- issued_at is TIMESTAMPTZ, so EXTRACT on it alone would depend on the
-- session TimeZone GUC and could assign a different quarter on a different
-- connection. Pin it to IST — the tax year and its quarters are Indian.
UPDATE customer_core.uin_registry
   SET quarter = CASE
           WHEN EXTRACT(MONTH FROM (issued_at AT TIME ZONE 'Asia/Kolkata'))::INT BETWEEN 4  AND 6  THEN 'Q1'
           WHEN EXTRACT(MONTH FROM (issued_at AT TIME ZONE 'Asia/Kolkata'))::INT BETWEEN 7  AND 9  THEN 'Q2'
           WHEN EXTRACT(MONTH FROM (issued_at AT TIME ZONE 'Asia/Kolkata'))::INT BETWEEN 10 AND 12 THEN 'Q3'
           ELSE 'Q4'
       END,
       declaration_received_date = COALESCE(declaration_received_date,
                                            (issued_at AT TIME ZONE 'Asia/Kolkata')::DATE)
 WHERE quarter IS NULL;

ALTER TABLE customer_core.uin_registry
    ALTER COLUMN quarter SET NOT NULL;

ALTER TABLE customer_core.uin_registry
    DROP CONSTRAINT IF EXISTS chk_uin_quarter;
ALTER TABLE customer_core.uin_registry
    ADD  CONSTRAINT chk_uin_quarter CHECK (quarter IN ('Q1','Q2','Q3','Q4'));

-- Drives the quarterly TDS-statement extract (Note 8).
CREATE INDEX IF NOT EXISTS idx_uin_registry_taxyear_quarter
    ON customer_core.uin_registry (tax_year, quarter, is_active);


-- ===========================================================================
-- SECTION 2 — DECLARATION: Part A fields
-- ===========================================================================

ALTER TABLE customer_core.form_121_declaration
    -- Part A.1 — full name, no abbreviations (Note 1).
    ADD COLUMN IF NOT EXISTS declarant_name            VARCHAR(200),

    -- Part A.2 — address, the eight components mandated by Note 2.
    ADD COLUMN IF NOT EXISTS addr_country              VARCHAR(100),
    ADD COLUMN IF NOT EXISTS addr_flat_door_building   VARCHAR(200),
    ADD COLUMN IF NOT EXISTS addr_road_street_block    VARCHAR(200),
    ADD COLUMN IF NOT EXISTS addr_pin_code             VARCHAR(10),
    ADD COLUMN IF NOT EXISTS addr_post_office          VARCHAR(100),
    ADD COLUMN IF NOT EXISTS addr_area_locality        VARCHAR(100),
    ADD COLUMN IF NOT EXISTS addr_district             VARCHAR(100),
    ADD COLUMN IF NOT EXISTS addr_state                VARCHAR(100),

    -- Part A.4 — Status (Note 3). Two-valued: an individual resident falling
    -- under section 393(6) [Table Sl. No. 1], or any other person (not a
    -- company / firm / such individual) under [Table Sl. No. 2].
    -- NOTE: this is NOT the same thing as declarant_type
    -- (POLICY_HOLDER/AGENT), which is a business-channel concept.
    ADD COLUMN IF NOT EXISTS declarant_status          VARCHAR(20),

    -- Part A.5 — Residential status (Note 4).
    ADD COLUMN IF NOT EXISTS residential_status        VARCHAR(35),

    -- Part A.5(a) — age 60 or more at any time during the tax year.
    -- Derived server-side from date_of_birth vs the tax year; the flag is
    -- persisted because it drives the Note 11 threshold exemption.
    ADD COLUMN IF NOT EXISTS date_of_birth             DATE,
    ADD COLUMN IF NOT EXISTS is_senior_citizen         BOOLEAN NOT NULL DEFAULT FALSE,

    -- Part A.6 / A.7 — contact details.
    ADD COLUMN IF NOT EXISTS email_id                  VARCHAR(255),
    ADD COLUMN IF NOT EXISTS contact_country_code      VARCHAR(5),
    ADD COLUMN IF NOT EXISTS contact_number            VARCHAR(15),

    -- Part A.9 — Nature of income, one of the seven heads in Note 5:
    --   A payment of accumulated balance due to an employee participating in
    --     a recognized provident fund
    --   B insurance commission (soliciting/procuring insurance business,
    --     incl. continuance, renewal or revival of policies)
    --   C rent from a specified person
    --   D income in respect of units of a mutual fund / units from the
    --     Administrator of the specified undertaking / the specified company
    --   E interest on securities; interest other than on securities from a
    --     banking company or co-operative bank; post office deposit interest
    --     under a notified scheme; or from a specified person
    --   F payment in respect of a life insurance policy, including sums
    --     allocated as bonus
    --   G dividend (incl. on preference shares) declared by a domestic company
    ADD COLUMN IF NOT EXISTS nature_of_income          CHAR(1),

    -- Part A.11(a) / 11(b) — other Form 121s filed earlier this tax year.
    ADD COLUMN IF NOT EXISTS prior_form121_count       INT           NOT NULL DEFAULT 0,
    ADD COLUMN IF NOT EXISTS prior_form121_amount      NUMERIC(15,2) NOT NULL DEFAULT 0,

    -- Declaration block (foot of Part A).
    ADD COLUMN IF NOT EXISTS declaration_place         VARCHAR(100),
    ADD COLUMN IF NOT EXISTS declaration_date          DATE,

    -- Part B.18 — date on which the declaration was received. Drives
    -- `quarter` (Note 8); distinct from created_at, because a paper form can
    -- be received in one quarter and indexed in the next.
    ADD COLUMN IF NOT EXISTS declaration_received_date DATE;

-- Part A.12 — "Aggregate amount of income for which declaration is made
-- during the tax year [sum of column 10 and 11(b)]". A hard identity from the
-- form, so it is a generated column rather than client input. Part B.17
-- renders this same value.
-- NOTE FOR THE REPO LAYER: generated columns cannot appear in an INSERT or
-- UPDATE column list.
-- Both generated columns are added in ONE statement: each ADD COLUMN ... STORED
-- rewrites the whole table, so two statements would rewrite it twice.
--
-- declaration_received_date must stay DATE. If it were ever changed to
-- TIMESTAMPTZ, EXTRACT over it becomes STABLE rather than IMMUTABLE and
-- PostgreSQL would reject the `quarter` generation expression outright.
ALTER TABLE customer_core.form_121_declaration
    ADD COLUMN IF NOT EXISTS aggregate_declared_income NUMERIC(15,2)
        GENERATED ALWAYS AS (COALESCE(estimated_income_of_decl, 0) + prior_form121_amount) STORED,
    ADD COLUMN IF NOT EXISTS quarter CHAR(2)
        GENERATED ALWAYS AS (
            -- Every branch is cast explicitly: an uncast literal in a CASE is
            -- of unknown type, and a generation expression must be
            -- assignment-castable to the column type without ambiguity.
            CASE
                WHEN declaration_received_date IS NULL THEN NULL::CHAR(2)
                WHEN EXTRACT(MONTH FROM declaration_received_date)::INT BETWEEN 4  AND 6  THEN 'Q1'::CHAR(2)
                WHEN EXTRACT(MONTH FROM declaration_received_date)::INT BETWEEN 7  AND 9  THEN 'Q2'::CHAR(2)
                WHEN EXTRACT(MONTH FROM declaration_received_date)::INT BETWEEN 10 AND 12 THEN 'Q3'::CHAR(2)
                ELSE 'Q4'::CHAR(2)
            END
        ) STORED;

-- ---------------------------------------------------------------------------
-- 2.1  CHECK constraints for the new enumerations.
--      All are written to tolerate NULL so that rows created before this
--      migration remain valid; NOT NULL is enforced at the application layer
--      on the submit path (see handler/request.go).
-- ---------------------------------------------------------------------------
ALTER TABLE customer_core.form_121_declaration
    DROP CONSTRAINT IF EXISTS chk_form121_declarant_status;
ALTER TABLE customer_core.form_121_declaration
    ADD  CONSTRAINT chk_form121_declarant_status
         CHECK (declarant_status IS NULL OR declarant_status IN ('INDIVIDUAL_RESIDENT','OTHER'));

ALTER TABLE customer_core.form_121_declaration
    DROP CONSTRAINT IF EXISTS chk_form121_residential_status;
ALTER TABLE customer_core.form_121_declaration
    ADD  CONSTRAINT chk_form121_residential_status
         CHECK (residential_status IS NULL OR residential_status IN
                ('RESIDENT','NON_RESIDENT','RESIDENT_NOT_ORDINARILY_RESIDENT'));

-- Note 3 + Note 4 coherence: a declarant claiming Sl. No. 1 status must
-- actually be a resident.
ALTER TABLE customer_core.form_121_declaration
    DROP CONSTRAINT IF EXISTS chk_form121_status_residency_coherent;
ALTER TABLE customer_core.form_121_declaration
    ADD  CONSTRAINT chk_form121_status_residency_coherent
         CHECK (
             declarant_status IS DISTINCT FROM 'INDIVIDUAL_RESIDENT'
             OR residential_status IS NULL
             OR residential_status = 'RESIDENT'
         );

ALTER TABLE customer_core.form_121_declaration
    DROP CONSTRAINT IF EXISTS chk_form121_nature_of_income;
ALTER TABLE customer_core.form_121_declaration
    ADD  CONSTRAINT chk_form121_nature_of_income
         CHECK (nature_of_income IS NULL OR nature_of_income IN ('A','B','C','D','E','F','G'));

ALTER TABLE customer_core.form_121_declaration
    DROP CONSTRAINT IF EXISTS chk_form121_pin_code;
ALTER TABLE customer_core.form_121_declaration
    ADD  CONSTRAINT chk_form121_pin_code
         CHECK (
             addr_pin_code IS NULL
             OR addr_country IS DISTINCT FROM 'INDIA'
             OR addr_pin_code ~ '^[0-9]{6}$'
         );

ALTER TABLE customer_core.form_121_declaration
    DROP CONSTRAINT IF EXISTS chk_form121_prior_form_counts;
ALTER TABLE customer_core.form_121_declaration
    ADD  CONSTRAINT chk_form121_prior_form_counts
         CHECK (
             prior_form121_count >= 0
             AND prior_form121_amount >= 0
             -- If earlier forms were filed, an aggregate amount must be given,
             -- and vice versa (Note 6).
             AND (prior_form121_count = 0) = (prior_form121_amount = 0)
         );

-- Note 12 — the declarant must have signed the verification.
-- NOT VALID: pre-037 rows were accepted with declaration_accepted = TRUE and
-- no declaration_date (the column did not exist), so validating retroactively
-- would abort the migration. The constraint is enforced on all new and
-- updated rows. Run
--   ALTER TABLE customer_core.form_121_declaration
--       VALIDATE CONSTRAINT chk_form121_declaration_signed;
-- once the legacy rows have been backfilled.
ALTER TABLE customer_core.form_121_declaration
    DROP CONSTRAINT IF EXISTS chk_form121_declaration_signed;
ALTER TABLE customer_core.form_121_declaration
    ADD  CONSTRAINT chk_form121_declaration_signed
         CHECK (declaration_accepted = FALSE OR declaration_date IS NOT NULL)
         NOT VALID;

CREATE INDEX IF NOT EXISTS idx_form121_taxyear_quarter
    ON customer_core.form_121_declaration (tax_year, quarter);
CREATE INDEX IF NOT EXISTS idx_form121_received_date
    ON customer_core.form_121_declaration (declaration_received_date);


-- ===========================================================================
-- SECTION 3 — PART A.14: ITR filed for the previous two tax years
-- ===========================================================================
-- A repeating group of at most two rows (Sl. No. 1 and 2), so it cannot live
-- as columns on the declaration. Replaces the 15G/15H
-- assessed_to_tax / last_assessment_year pair.
-- ---------------------------------------------------------------------------
CREATE TABLE IF NOT EXISTS customer_core.form_121_prior_itr (
    prior_itr_id           UUID          NOT NULL PRIMARY KEY DEFAULT gen_random_uuid(),
    declaration_id         UUID          NOT NULL,
    sl_no                  SMALLINT      NOT NULL,
    tax_year               VARCHAR(6)    NOT NULL,
    acknowledgment_number  VARCHAR(20),
    returned_income        NUMERIC(15,2),

    created_at             TIMESTAMPTZ   NOT NULL DEFAULT NOW(),
    updated_at             TIMESTAMPTZ   NOT NULL DEFAULT NOW(),
    created_by             VARCHAR(64)   NOT NULL,
    updated_by             VARCHAR(64),

    CONSTRAINT chk_prior_itr_sl_no    CHECK (sl_no IN (1, 2)),
    CONSTRAINT chk_prior_itr_tax_year CHECK (tax_year ~ '^[0-9]{6}$'),
    -- ITR acknowledgment numbers are 15 numeric digits.
    CONSTRAINT chk_prior_itr_ack      CHECK (acknowledgment_number IS NULL
                                             OR acknowledgment_number ~ '^[0-9]{15}$'),
    CONSTRAINT chk_prior_itr_income   CHECK (returned_income IS NULL OR returned_income >= 0),
    CONSTRAINT uk_prior_itr_decl_slno UNIQUE (declaration_id, sl_no)
);

ALTER TABLE customer_core.form_121_prior_itr
    DROP CONSTRAINT IF EXISTS fk_prior_itr_declaration;
ALTER TABLE customer_core.form_121_prior_itr
    ADD  CONSTRAINT fk_prior_itr_declaration
    FOREIGN KEY (declaration_id)
    REFERENCES customer_core.form_121_declaration (declaration_id)
    ON DELETE CASCADE;

CREATE INDEX IF NOT EXISTS idx_prior_itr_declaration
    ON customer_core.form_121_prior_itr (declaration_id);

DROP TRIGGER IF EXISTS tr_prior_itr_timestamp ON customer_core.form_121_prior_itr;
CREATE TRIGGER tr_prior_itr_timestamp
    BEFORE UPDATE ON customer_core.form_121_prior_itr
    FOR EACH ROW EXECUTE FUNCTION customer_core.update_timestamp();


-- ===========================================================================
-- SECTION 4 — PART B: the person responsible for paying the income
-- ===========================================================================
-- Part B fields 1-7 plus the verification block describe the DEDUCTOR (DOP),
-- not the declarant, so they are reference data keyed on TAN rather than
-- per-request columns. One row per TAN in tds.allowedtans.
--
-- Part B fields 8, 9, 12, 13, 14, 15, 16, 17 are copies of Part A / the UIN
-- registry and are deliberately NOT stored again — they are rendered at
-- print time from form_121_declaration and uin_registry.
-- ---------------------------------------------------------------------------
CREATE TABLE IF NOT EXISTS customer_core.form_121_deductor (
    tan                       VARCHAR(10)  NOT NULL PRIMARY KEY,   -- Part B.3

    deductor_name             VARCHAR(200) NOT NULL,               -- Part B.1
    -- Part B.2 — address, same eight components as Note 2.
    addr_country              VARCHAR(100),
    addr_flat_door_building   VARCHAR(200),
    addr_road_street_block    VARCHAR(200),
    addr_pin_code             VARCHAR(10),
    addr_post_office          VARCHAR(100),
    addr_area_locality        VARCHAR(100),
    addr_district             VARCHAR(100),
    addr_state                VARCHAR(100),

    deductor_pan              VARCHAR(10),                         -- Part B.4
    email_id                  VARCHAR(255),                        -- Part B.5
    contact_country_code      VARCHAR(5),                          -- Part B.6
    contact_number            VARCHAR(15),                         -- Part B.6

    -- Verification block at the foot of Part B.
    authorized_person_name    VARCHAR(200),
    authorized_person_pan     VARCHAR(10),

    is_active                 BOOLEAN      NOT NULL DEFAULT TRUE,
    created_at                TIMESTAMPTZ  NOT NULL DEFAULT NOW(),
    updated_at                TIMESTAMPTZ  NOT NULL DEFAULT NOW(),
    created_by                VARCHAR(64)  NOT NULL DEFAULT 'SYSTEM',
    updated_by                VARCHAR(64),

    CONSTRAINT chk_deductor_tan_format CHECK (tan ~ '^[A-Z]{4}[0-9]{5}[A-Z]$'),
    CONSTRAINT chk_deductor_pan_format CHECK (deductor_pan IS NULL
                                              OR deductor_pan ~ '^[A-Z]{5}[0-9]{4}[A-Z]$'),
    CONSTRAINT chk_deductor_auth_pan   CHECK (authorized_person_pan IS NULL
                                              OR authorized_person_pan ~ '^[A-Z]{5}[0-9]{4}[A-Z]$')
);

DROP TRIGGER IF EXISTS tr_form121_deductor_timestamp ON customer_core.form_121_deductor;
CREATE TRIGGER tr_form121_deductor_timestamp
    BEFORE UPDATE ON customer_core.form_121_deductor
    FOR EACH ROW EXECUTE FUNCTION customer_core.update_timestamp();

-- Per-request snapshot of who verified Part B. The deductor's own details
-- come from form_121_deductor via the TAN already on the declaration.
ALTER TABLE customer_core.form_121_declaration
    ADD COLUMN IF NOT EXISTS verified_by_name  VARCHAR(200),
    ADD COLUMN IF NOT EXISTS verified_by_pan   VARCHAR(10),
    ADD COLUMN IF NOT EXISTS verification_place VARCHAR(100),
    ADD COLUMN IF NOT EXISTS verification_date  DATE;

ALTER TABLE customer_core.form_121_declaration
    DROP CONSTRAINT IF EXISTS chk_form121_verified_by_pan;
ALTER TABLE customer_core.form_121_declaration
    ADD  CONSTRAINT chk_form121_verified_by_pan
         CHECK (verified_by_pan IS NULL OR verified_by_pan ~ '^[A-Z]{5}[0-9]{4}[A-Z]$');


-- ===========================================================================
-- SECTION 5 — DOCUMENTATION
-- ===========================================================================
-- 035 left COMMENTs on uin_registry asserting the old two-key uniqueness.
-- Overwrite them, otherwise the table's own documentation contradicts its
-- indexes.
COMMENT ON TABLE customer_core.uin_registry IS
    'System of record for issued UINs. Since 037: ONE ACTIVE ROW PER DECLARATION (unique on request_id). The 035 rule of one row per customer_id per tax_year and one per pan_number per tax_year was dropped — the notified Form 121 permits a declarant to file several declarations in one tax year (Part A fields 11, 11(a), 11(b)). This service is the sole issuer — no McCamish integration.';
COMMENT ON COLUMN customer_core.uin_registry.pan_number IS
    'The declarant PAN the UIN was issued against. No longer a uniqueness key (see the table comment). A PAN whose active UINs belong to another customer_id is a duplicate-CID signal, recorded in cid_mismatch_flag.';
COMMENT ON COLUMN customer_core.uin_registry.quarter IS
    'Quarter of the tax year in which the declaration was received (Note 8). Reporting attribute only — the UIN sequence does NOT reset per quarter, because the 26-character format encodes only the tax year and a quarterly reset would collide.';
COMMENT ON COLUMN customer_core.uin_registry.cid_mismatch_flag IS
    'Advisory duplicate-CID marker. Since 037 a customer_id/PAN disagreement no longer blocks issuance (multiple Form 121s per tax year are legitimate — Part A field 11); it is flagged here for the CID-merge journey.';
COMMENT ON COLUMN customer_core.form_121_declaration.declarant_status IS
    'Part A field 4 (Note 3). INDIVIDUAL_RESIDENT = resident individual under s.393(6) [Table Sl. No. 1]; OTHER = any person, not being a company/firm/such individual, under [Table Sl. No. 2]. Distinct from declarant_type (POLICY_HOLDER/AGENT), which is a business channel, not a tax status.';
COMMENT ON COLUMN customer_core.form_121_declaration.aggregate_declared_income IS
    'Part A field 12 = field 10 (estimated_income_of_decl) + field 11(b) (prior_form121_amount). Generated column — never insert or update directly. Note 11 threshold test runs against this value.';
COMMENT ON COLUMN customer_core.form_121_declaration.is_senior_citizen IS
    'Part A field 5(a). Derived from date_of_birth against the tax year, not taken from the client. When TRUE (and declarant is a resident individual), the Note 11 maximum-amount-not-chargeable-to-tax ceiling does not apply.';
COMMENT ON COLUMN customer_core.form_121_declaration.declaration_received_date IS
    'Part B field 18. Source of `quarter` (Note 8). Distinct from created_at: a paper form received at a counter can be indexed in a later quarter.';
COMMENT ON COLUMN customer_core.form_121_declaration.assessed_to_tax IS
    'DEPRECATED as of 037 — a 15G/15H field with no Form 121 equivalent. Superseded by customer_core.form_121_prior_itr (Part A field 14). Retained nullable for pre-037 rows; do not populate.';
COMMENT ON COLUMN customer_core.form_121_declaration.last_assessment_year IS
    'DEPRECATED as of 037 — see assessed_to_tax. Superseded by customer_core.form_121_prior_itr (Part A field 14).';
COMMENT ON TABLE customer_core.form_121_prior_itr IS
    'Part A field 14 — ITR details for the previous two tax years. At most two rows per declaration (sl_no 1, 2).';
COMMENT ON TABLE customer_core.form_121_deductor IS
    'Part B fields 1-7 and the verification block — reference data for the person responsible for paying the income, keyed on TAN. One row per TAN listed in tds.allowedtans.';

COMMIT;


-- ============================================================================
-- ROLLBACK (manual; run OUTSIDE a transaction as needed):
--
--   DROP TABLE  IF EXISTS customer_core.form_121_prior_itr;
--   DROP TABLE  IF EXISTS customer_core.form_121_deductor;
--   ALTER TABLE customer_core.form_121_declaration
--       DROP COLUMN IF EXISTS quarter,
--       DROP COLUMN IF EXISTS aggregate_declared_income,
--       DROP COLUMN IF EXISTS declarant_name, ... ;
--   DROP INDEX  IF EXISTS customer_core.uq_uin_registry_request;
--   CREATE UNIQUE INDEX uq_uin_registry_customer_taxyear
--       ON customer_core.uin_registry (customer_id, tax_year) WHERE is_active;
--   CREATE UNIQUE INDEX uq_uin_registry_pan_taxyear
--       ON customer_core.uin_registry (pan_number, tax_year) WHERE is_active;
--
-- NOTE: the two unique indexes can only be recreated if no declarant has
-- since filed more than one Form 121 in a tax year.
-- ============================================================================
