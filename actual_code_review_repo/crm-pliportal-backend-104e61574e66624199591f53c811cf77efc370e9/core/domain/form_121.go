package domain

import (
	"fmt"
	"time"
)

// UINRegistry is an issued UIN.
//
// Uniqueness (migrations 037 + 051): ONE UIN PER DECLARATION, keyed on
// request_id, AND ONE ACTIVE UIN PER (pan_number, tax_year, tan). 035
// enforced one active row per customer_id per tax year AND one per
// pan_number per tax year; the notified form contradicts that — Part A
// fields 11, 11(a) and 11(b) exist precisely because a declarant may file
// more than one Form 121 in a tax year (one per deductor TAN). 051 scopes
// the PAN-level rule to the TAN accordingly. The customer_id/PAN cross-check
// survives as an advisory duplicate-CID flag (CIDMismatchFlag), not as a
// uniqueness constraint.
//
// This service is the system of record; UINs are generated here — nothing is
// synced from McCamish.
//
// See migrations 035_form121_uin.sql, 037_form121_full_fields.sql and
// repo/postgres/form_121.go.
type UINRegistry struct {
	UIN            string    `json:"uin"             db:"uin"`
	CustomerID     *int64    `json:"customer_id,omitempty" db:"customer_id"`
	AgentCode      *string   `json:"agent_code,omitempty"  db:"agent_code"`
	EmployeeID     *int64    `json:"employee_id,omitempty" db:"employee_id"` // EMPLOYEE declarant (052)
	PANNumber      string    `json:"pan_number"      db:"pan_number"`
	TaxYear        string    `json:"tax_year"        db:"tax_year"`
	SequenceNumber string    `json:"sequence_number" db:"sequence_number"`
	TAN            string    `json:"tan"             db:"tan"`
	// DDOOfficeID is the deductor's own office (betaxation "office_id"),
	// copied from the declaration at issuance (056). Nil before 056.
	DDOOfficeID    *int64    `json:"ddo_office_id,omitempty" db:"ddo_office_id"`
	RequestID      *string   `json:"request_id,omitempty" db:"request_id"`
	IssuedAt       time.Time `json:"issued_at"       db:"issued_at"`
	ValidFrom      time.Time `json:"valid_from"      db:"valid_from"`
	ValidTo        time.Time `json:"valid_to"        db:"valid_to"`
	IsActive       bool      `json:"is_active"       db:"is_active"`

	// Quarter of the tax year in which the declaration was received (Note 8).
	// Reporting attribute only — the sequence does NOT reset per quarter, see
	// 037 section A.2. Derived from DeclarationReceivedDate.
	Quarter                 string     `json:"quarter"                   db:"quarter"`
	DeclarationReceivedDate *time.Time `json:"declaration_received_date,omitempty" db:"declaration_received_date"`

	// CIDMismatchFlag records that customer_id and PAN disagreed with an
	// existing active row at issuance time. Advisory: it no longer blocks
	// issuance (see the type comment), it feeds the CID-merge journey.
	CIDMismatchFlag bool `json:"cid_mismatch_flag" db:"cid_mismatch_flag"`

	CreatedAt time.Time `json:"created_at" db:"created_at"`
	UpdatedAt time.Time `json:"updated_at" db:"updated_at"`
	CreatedBy string    `json:"created_by" db:"created_by"`
	UpdatedBy *string   `json:"updated_by,omitempty" db:"updated_by"`
	Version   int       `json:"version" db:"version"`
}

// Form121Declaration is the per-request Form 121 declaration detail.
// Exactly one row per customer_core.service_request (UNIQUE on request_id).
type Form121Declaration struct {
	DeclarationID string  `json:"declaration_id" db:"declaration_id"`
	RequestID     string  `json:"request_id"     db:"request_id"`
	CustomerID    *int64  `json:"customer_id,omitempty" db:"customer_id"`
	AgentCode     *string `json:"agent_code,omitempty"  db:"agent_code"`
	EmployeeID    *int64  `json:"employee_id,omitempty" db:"employee_id"` // EMPLOYEE declarant (052)
	TaxYear       string `json:"tax_year"       db:"tax_year"`
	PANNumber     string `json:"pan_number"     db:"pan_number"`
	// TAN captured (and allowlist-validated) at initiation. Persisted because
	// the UIN is not composed until approval — see IssueUIN.
	TAN string `json:"tan" db:"tan"`
	// DDOOfficeID is the "office_id" of the betaxation deductor record the
	// TAN came from — the DDO's own office, not the servicing office queried
	// with. Client-supplied and optional (056); copied to uin_registry by
	// IssueUIN.
	DDOOfficeID *int64 `json:"ddo_office_id,omitempty" db:"ddo_office_id"`

	// DeclarantType is the business relationship (POLICY_HOLDER / AGENT /
	// EMPLOYEE).
	// It is NOT Part A field 4 — see DeclarantStatus below.
	DeclarantType string `json:"declarant_type" db:"declarant_type"`

	// ─── Part A: details of the declarant ───────────────────────────────────

	// Field 1 — full name, no abbreviations (Note 1).
	DeclarantName *string `json:"declarant_name,omitempty" db:"declarant_name"`

	// Field 2 — the eight address components required by Note 2. Embedded
	// (anonymous) so pgx's RowToStructByName flattens the addr_* columns.
	Address

	// Field 4 — Status (Note 3): INDIVIDUAL_RESIDENT | OTHER.
	DeclarantStatus *string `json:"declarant_status,omitempty" db:"declarant_status"`

	// Field 5 — Residential status (Note 4):
	// RESIDENT | NON_RESIDENT | RESIDENT_NOT_ORDINARILY_RESIDENT.
	ResidentialStatus *string `json:"residential_status,omitempty" db:"residential_status"`

	// Field 5(a) — age 60 or more at any time during the tax year. Derived
	// server-side from DateOfBirth via IsSeniorCitizenForTaxYear; never taken
	// from the client, because it gates the Note 11 threshold exemption.
	DateOfBirth     *time.Time `json:"date_of_birth,omitempty" db:"date_of_birth"`
	IsSeniorCitizen bool       `json:"is_senior_citizen"       db:"is_senior_citizen"`

	// Fields 6 and 7 — contact details.
	EmailID            *string `json:"email_id,omitempty"             db:"email_id"`
	ContactCountryCode *string `json:"contact_country_code,omitempty" db:"contact_country_code"`
	ContactNumber      *string `json:"contact_number,omitempty"       db:"contact_number"`

	// ─── Part A: details of income ──────────────────────────────────────────

	// Field 9 — one of the seven heads in Note 5 (codes A–G).
	NatureOfIncome *string `json:"nature_of_income,omitempty" db:"nature_of_income"`

	// Field 10 — estimated income for which this declaration is made.
	EstimatedIncomeOfDecl *float64 `json:"estimated_income_of_decl,omitempty" db:"estimated_income_of_decl"`

	// Fields 11(a) and 11(b) — other Form 121s filed earlier this tax year
	// (Note 6).
	PriorForm121Count  int     `json:"prior_form121_count"  db:"prior_form121_count"`
	PriorForm121Amount float64 `json:"prior_form121_amount" db:"prior_form121_amount"`

	// Field 12 — aggregate = field 10 + field 11(b). Read-only: a GENERATED
	// column in the database, so it must never appear in an INSERT or UPDATE
	// column list. Part B field 17 renders this same value.
	AggregateDeclaredIncome float64 `json:"aggregate_declared_income" db:"aggregate_declared_income"`

	// Field 13 — estimated total income of the tax year, including field 12.
	// Computed after Chapter VIII deductions, house-property loss set-off and
	// the section 156 rebate (Note 10).
	EstimatedTotalIncome *float64 `json:"estimated_total_income,omitempty" db:"estimated_total_income"`

	// Field 14 lives in customer_core.form_121_prior_itr — see
	// Form121PriorITR. Not loaded by GetByRequestID; fetch separately.
	PriorITRs []Form121PriorITR `json:"prior_itrs,omitempty" db:"-"`

	// ─── Declaration block (foot of Part A) ─────────────────────────────────
	DeclarationAccepted bool       `json:"declaration_accepted"           db:"declaration_accepted"`
	DeclarationPlace    *string    `json:"declaration_place,omitempty"    db:"declaration_place"`
	DeclarationDate     *time.Time `json:"declaration_date,omitempty"     db:"declaration_date"`

	// ─── Part B ─────────────────────────────────────────────────────────────

	// Field 18 — date the declaration was received. Source of Quarter
	// (Note 8); distinct from CreatedAt, because a paper form received at a
	// counter can be indexed in a later quarter.
	DeclarationReceivedDate *time.Time `json:"declaration_received_date,omitempty" db:"declaration_received_date"`

	// Quarter is a GENERATED column derived from DeclarationReceivedDate —
	// read-only, never in an INSERT/UPDATE column list.
	Quarter *string `json:"quarter,omitempty" db:"quarter"`

	// Verification block at the foot of Part B.
	VerifiedByName    *string    `json:"verified_by_name,omitempty"   db:"verified_by_name"`
	VerifiedByPAN     *string    `json:"verified_by_pan,omitempty"    db:"verified_by_pan"`
	VerificationPlace *string    `json:"verification_place,omitempty" db:"verification_place"`
	VerificationDate  *time.Time `json:"verification_date,omitempty"  db:"verification_date"`

	// NOTE: assessed_to_tax and last_assessment_year are NOT modelled here.
	// They are 15G/15H fields with no equivalent anywhere in Form 121 —
	// superseded by Part A field 14 (PriorITRs above), which asks a strictly
	// richer question. Migration 037 leaves the two columns in place so
	// pre-037 rows keep their data, but nothing reads or writes them: they are
	// absent from form121Columns and form121WritableColumns, so a new
	// declaration gets assessed_to_tax = FALSE by column default and
	// last_assessment_year = NULL. Drop the columns in a later cleanup
	// migration once the legacy rows no longer matter.

	// UIN is NULL until approval (§6.4); once set it never changes.
	UIN         *string    `json:"uin,omitempty" db:"uin"`
	SubmittedAt *time.Time `json:"submitted_at,omitempty" db:"submitted_at"`

	CreatedAt time.Time  `json:"created_at" db:"created_at"`
	UpdatedAt time.Time  `json:"updated_at" db:"updated_at"`
	CreatedBy string     `json:"created_by" db:"created_by"`
	UpdatedBy *string    `json:"updated_by,omitempty" db:"updated_by"`
	Version   int        `json:"version" db:"version"`
	DeletedAt *time.Time `json:"-" db:"deleted_at"`
}

// TaxYearFor returns the Indian tax year string for a date: FY 2026-27 → "202627".
// The financial year starts 1 April, so Jan–Mar belongs to the FY that began
// the previous April. This is the classic bug in Indian FY code — getting it
// wrong issues a UIN against the wrong year, which cannot be corrected by
// reissuing (the unique index reuses the bad row).
func TaxYearFor(t time.Time) string {
	y := t.Year()
	if int(t.Month()) < 4 {
		y--
	}
	return fmt.Sprintf("%d%02d", y, (y+1)%100)
}

// TaxYearBounds returns valid_from (1 Apr) and valid_to (31 Mar) for a tax
// year string of the form "202627". Both dates are UTC midnight.
func TaxYearBounds(taxYear string) (time.Time, time.Time, error) {
	if len(taxYear) != 6 {
		return time.Time{}, time.Time{}, fmt.Errorf("tax_year must be 6 characters, got %q", taxYear)
	}
	startYearStr := taxYear[:4]
	var startYear int
	if _, err := fmt.Sscanf(startYearStr, "%d", &startYear); err != nil {
		return time.Time{}, time.Time{}, fmt.Errorf("invalid tax_year %q: %w", taxYear, err)
	}
	validFrom := time.Date(startYear, time.April, 1, 0, 0, 0, 0, time.UTC)
	validTo := time.Date(startYear+1, time.March, 31, 0, 0, 0, 0, time.UTC)
	return validFrom, validTo, nil
}
