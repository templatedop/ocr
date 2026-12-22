package domain

import (
	"errors"
	"fmt"
	"strings"
	"time"
)

// This file holds the Form 121 enumerations, the repeating-group and address
// value objects, and the pure business rules from the Notes to the notified
// form. It sits alongside form_121.go / uin_validation.go in core/domain for
// the same reason those do: both repo/postgres and handler need them, and
// repo/postgres cannot import activities.
//
// Migration: 037_form121_full_fields.sql.

// ---------------------------------------------------------------------------
// Part A field 4 — Status (Note 3)
// ---------------------------------------------------------------------------

// Declarant status. The form is two-valued: a resident individual falling
// under section 393(6) [Table Sl. No. 1], or any other person — not being a
// company, a firm, or such an individual — under [Table Sl. No. 2].
//
// This is NOT the same axis as Form121Declaration.DeclarantType
// (POLICY_HOLDER / AGENT), which describes the business relationship, not the
// tax status. Both are captured.
const (
	DeclarantStatusIndividualResident = "INDIVIDUAL_RESIDENT"
	DeclarantStatusOther              = "OTHER"
)

// ValidDeclarantStatuses is the closed set for Part A field 4.
var ValidDeclarantStatuses = []string{
	DeclarantStatusIndividualResident,
	DeclarantStatusOther,
}

// ---------------------------------------------------------------------------
// Part A field 5 — Residential status (Note 4)
// ---------------------------------------------------------------------------

// Residential status: (i) Resident (ii) Non-resident (iii) Resident but not
// ordinarily resident.
const (
	ResidentialStatusResident                      = "RESIDENT"
	ResidentialStatusNonResident                   = "NON_RESIDENT"
	ResidentialStatusResidentNotOrdinarilyResident = "RESIDENT_NOT_ORDINARILY_RESIDENT"
)

// ValidResidentialStatuses is the closed set for Part A field 5.
var ValidResidentialStatuses = []string{
	ResidentialStatusResident,
	ResidentialStatusNonResident,
	ResidentialStatusResidentNotOrdinarilyResident,
}

// ---------------------------------------------------------------------------
// Part A field 9 — Nature of income (Note 5)
// ---------------------------------------------------------------------------

// The seven heads of income for which a Form 121 declaration may be made.
// Stored as a single character so the code is stable even if the descriptive
// text is reworded.
const (
	NatureOfIncomePFAccumulatedBalance = "A" // accumulated balance due to an employee in a recognized provident fund
	NatureOfIncomeInsuranceCommission  = "B" // commission for soliciting/procuring insurance business, incl. continuance, renewal or revival
	NatureOfIncomeRentSpecifiedPerson  = "C" // rent from a specified person
	NatureOfIncomeMutualFundUnits      = "D" // units of a mutual fund / the Administrator of the specified undertaking / the specified company
	NatureOfIncomeInterest             = "E" // interest on securities; other interest from a bank/co-op bank/post office notified scheme; or from a specified person
	NatureOfIncomeLifeInsurancePolicy  = "F" // payment in respect of a life insurance policy, incl. sums allocated as bonus
	NatureOfIncomeDividend             = "G" // dividend (incl. on preference shares) declared by a domestic company
)

// NatureOfIncomeLabels maps each code to the text printed on the form.
var NatureOfIncomeLabels = map[string]string{
	NatureOfIncomePFAccumulatedBalance: "Payment of accumulated balance due to an employee participating in recognized provident fund",
	NatureOfIncomeInsuranceCommission:  "Insurance commission for soliciting or procuring insurance business including business related to continuance, renewal, or revival of the insurance policies",
	NatureOfIncomeRentSpecifiedPerson:  "Rent from a specified person",
	NatureOfIncomeMutualFundUnits:      "Income in respect of (i) units of a mutual fund, or (ii) units from the Administrator of the specified undertaking, or (iii) units from the specified company",
	NatureOfIncomeInterest:             "Interest on securities, interest other than interest on securities by a banking company or a co-operative society carrying on the business of banking or interest by a post office for a deposit made under a scheme notified by the Central Government or by Specified person",
	NatureOfIncomeLifeInsurancePolicy:  "Payment in respect of life insurance policy including the sum allocated as bonus on such policy",
	NatureOfIncomeDividend:             "Dividend (including dividend on preference shares) declared by domestic company",
}

// ValidNatureOfIncome reports whether code is one of the seven notified heads.
func ValidNatureOfIncome(code string) bool {
	_, ok := NatureOfIncomeLabels[strings.ToUpper(strings.TrimSpace(code))]
	return ok
}

// ---------------------------------------------------------------------------
// Quarter (Note 8)
// ---------------------------------------------------------------------------

// Quarter constants for the tax year. Q1 = Apr-Jun, Q2 = Jul-Sep,
// Q3 = Oct-Dec, Q4 = Jan-Mar.
const (
	QuarterQ1 = "Q1"
	QuarterQ2 = "Q2"
	QuarterQ3 = "Q3"
	QuarterQ4 = "Q4"
)

// QuarterFor returns the tax-year quarter for a date. Note 8 requires the
// deductor to allot a UIN to every Form 121 received during a quarter and
// report it in the TDS statement for that same quarter — so this must be
// called with the date the declaration was RECEIVED (Part B field 18), never
// with time.Now(). A paper form received at a counter on 28 June and indexed
// on 3 July belongs to Q1, not Q2.
//
// This mirrors the generated `quarter` column in 037; the two must agree.
func QuarterFor(t time.Time) string {
	switch m := t.Month(); {
	case m >= time.April && m <= time.June:
		return QuarterQ1
	case m >= time.July && m <= time.September:
		return QuarterQ2
	case m >= time.October && m <= time.December:
		return QuarterQ3
	default: // Jan, Feb, Mar
		return QuarterQ4
	}
}

// ---------------------------------------------------------------------------
// Part A field 2 / Part B field 2 — Address (Note 2)
// ---------------------------------------------------------------------------

// Address is the eight-component address mandated by Note 2. Flattened onto
// form_121_declaration as addr_* columns (and onto form_121_deductor) rather
// than stored as JSON, because the print layout addresses each line
// individually.
type Address struct {
	Country          string `json:"country"            db:"addr_country"`
	FlatDoorBuilding string `json:"flat_door_building" db:"addr_flat_door_building"`
	RoadStreetBlock  string `json:"road_street_block"  db:"addr_road_street_block"`
	PINCode          string `json:"pin_code"           db:"addr_pin_code"`
	PostOffice       string `json:"post_office"        db:"addr_post_office"`
	AreaLocality     string `json:"area_locality"      db:"addr_area_locality"`
	District         string `json:"district"           db:"addr_district"`
	State            string `json:"state"              db:"addr_state"`
}

// Validate checks that every component required by Note 2 is present, and
// that an Indian PIN is six digits.
func (a Address) Validate() error {
	missing := make([]string, 0, 8)
	for label, v := range map[string]string{
		"country":            a.Country,
		"flat_door_building": a.FlatDoorBuilding,
		"road_street_block":  a.RoadStreetBlock,
		"pin_code":           a.PINCode,
		"post_office":        a.PostOffice,
		"area_locality":      a.AreaLocality,
		"district":           a.District,
		"state":              a.State,
	} {
		if strings.TrimSpace(v) == "" {
			missing = append(missing, label)
		}
	}
	if len(missing) > 0 {
		return fmt.Errorf("address is incomplete (Note 2), missing: %s", strings.Join(missing, ", "))
	}
	if strings.EqualFold(strings.TrimSpace(a.Country), "INDIA") {
		pin := strings.TrimSpace(a.PINCode)
		if len(pin) != 6 {
			return fmt.Errorf("pin_code must be 6 digits for an Indian address, got %q", a.PINCode)
		}
		for _, c := range pin {
			if c < '0' || c > '9' {
				return fmt.Errorf("pin_code must be numeric for an Indian address, got %q", a.PINCode)
			}
		}
	}
	return nil
}

// ---------------------------------------------------------------------------
// Part A field 14 — ITR filed for the previous two tax years
// ---------------------------------------------------------------------------

// Form121PriorITR is one row of Part A field 14. At most two rows per
// declaration (Sl. No. 1 and 2). Replaces the 15G/15H assessed_to_tax /
// last_assessment_year pair, which Form 121 does not have.
type Form121PriorITR struct {
	PriorITRID           string   `json:"prior_itr_id"           db:"prior_itr_id"`
	DeclarationID        string   `json:"declaration_id"         db:"declaration_id"`
	SlNo                 int      `json:"sl_no"                  db:"sl_no"`
	TaxYear              string   `json:"tax_year"               db:"tax_year"`
	AcknowledgmentNumber *string  `json:"acknowledgment_number,omitempty" db:"acknowledgment_number"`
	ReturnedIncome       *float64 `json:"returned_income,omitempty"       db:"returned_income"`

	CreatedAt time.Time `json:"created_at" db:"created_at"`
	UpdatedAt time.Time `json:"updated_at" db:"updated_at"`
	CreatedBy string    `json:"created_by" db:"created_by"`
	UpdatedBy *string   `json:"updated_by,omitempty" db:"updated_by"`
}

// PreviousTwoTaxYears returns the two tax years immediately preceding
// taxYear, most recent first: "202627" -> ["202526", "202425"].
func PreviousTwoTaxYears(taxYear string) ([]string, error) {
	if len(taxYear) != 6 {
		return nil, fmt.Errorf("tax_year must be 6 characters, got %q", taxYear)
	}
	var startYear int
	if _, err := fmt.Sscanf(taxYear[:4], "%d", &startYear); err != nil {
		return nil, fmt.Errorf("invalid tax_year %q: %w", taxYear, err)
	}
	out := make([]string, 0, 2)
	for i := 1; i <= 2; i++ {
		y := startYear - i
		out = append(out, fmt.Sprintf("%d%02d", y, (y+1)%100))
	}
	return out, nil
}

// ValidatePriorITRs checks the Part A field 14 rows against the declaration's
// tax year.
//
// The rows are OPTIONAL — the form does not require the declarant to have
// filed an ITR, so zero, one or two rows are all acceptable. But a row that IS
// supplied must be for one of the two tax years immediately preceding the
// declaration's, because that is the only thing field 14 asks for. A row for
// any other year is wrong data, not a partial answer, and is rejected.
func ValidatePriorITRs(rows []Form121PriorITR, taxYear string) error {
	if len(rows) > 2 {
		return fmt.Errorf("at most 2 prior ITR rows are permitted (Part A field 14), got %d", len(rows))
	}
	expected, err := PreviousTwoTaxYears(taxYear)
	if err != nil {
		return err
	}
	seen := map[int]bool{}
	for _, r := range rows {
		if r.SlNo != 1 && r.SlNo != 2 {
			return fmt.Errorf("prior ITR sl_no must be 1 or 2, got %d", r.SlNo)
		}
		if seen[r.SlNo] {
			return fmt.Errorf("duplicate prior ITR sl_no %d", r.SlNo)
		}
		seen[r.SlNo] = true

		if r.TaxYear != expected[0] && r.TaxYear != expected[1] {
			return fmt.Errorf(
				"prior ITR row %d is for tax year %s; Part A field 14 covers only the two tax years preceding %s (%s, %s)",
				r.SlNo, r.TaxYear, taxYear, expected[0], expected[1])
		}
	}
	return nil
}

// ---------------------------------------------------------------------------
// Part B fields 1-7 + verification block — the deductor
// ---------------------------------------------------------------------------

// Form121Deductor is the person responsible for paying the income (Part B
// fields 1-7 and the verification block). Reference data keyed on TAN, not
// per-request data — one row per TAN in tds.allowedtans.
// Address is embedded (anonymous), not a named field: pgx's
// RowToStructByName flattens embedded structs into the column mapping but
// does not descend into named ones.
type Form121Deductor struct {
	TAN  string `json:"tan"  db:"tan"`
	Name string `json:"name" db:"deductor_name"`
	Address

	PANNumber          *string `json:"pan_number,omitempty"           db:"deductor_pan"`
	EmailID            *string `json:"email_id,omitempty"             db:"email_id"`
	ContactCountryCode *string `json:"contact_country_code,omitempty" db:"contact_country_code"`
	ContactNumber      *string `json:"contact_number,omitempty"       db:"contact_number"`

	AuthorizedPersonName *string `json:"authorized_person_name,omitempty" db:"authorized_person_name"`
	AuthorizedPersonPAN  *string `json:"authorized_person_pan,omitempty"  db:"authorized_person_pan"`

	IsActive  bool      `json:"is_active"  db:"is_active"`
	CreatedAt time.Time `json:"created_at" db:"created_at"`
	UpdatedAt time.Time `json:"updated_at" db:"updated_at"`
	CreatedBy string    `json:"created_by" db:"created_by"`
	UpdatedBy *string   `json:"updated_by,omitempty" db:"updated_by"`
}

// ---------------------------------------------------------------------------
// Part A field 5(a) — senior citizen
// ---------------------------------------------------------------------------

// IsSeniorCitizenForTaxYear reports whether someone born on dob turns 60 at
// any time during the given tax year. "At any time during the tax year" means
// the test is against the LAST day of the year (31 March), not the first —
// getting this backwards wrongly denies the Note 11 exemption to anyone whose
// 60th birthday falls inside the year.
func IsSeniorCitizenForTaxYear(dob time.Time, taxYear string) (bool, error) {
	_, validTo, err := TaxYearBounds(taxYear)
	if err != nil {
		return false, err
	}
	sixtieth := dob.AddDate(60, 0, 0)
	return !sixtieth.After(validTo), nil
}

// ---------------------------------------------------------------------------
// Acceptance rules (Notes 9 and 11)
// ---------------------------------------------------------------------------

// Form121AcceptanceInput is everything the acceptance rules need. Kept as an
// explicit struct so the rules can be unit-tested without a Form121Declaration
// and without a database.
type Form121AcceptanceInput struct {
	DeclarantStatus         string   // Part A field 4
	ResidentialStatus       string   // Part A field 5
	IsSeniorCitizen         bool     // Part A field 5(a)
	EstimatedTotalIncome    *float64 // Part A field 13
	AggregateDeclaredIncome float64  // Part A field 12 (= field 10 + field 11(b))
	TaxOnTotalIncome        *float64 // computed tax on field 13; nil = not yet computed
	BasicExemptionLimit     float64  // maximum amount not chargeable to tax for the tax year
}

// ErrNote9NotComputable is returned when the Note 11 threshold test passed but
// Note 9 could not be applied because no tax figure was supplied for the
// declarant's estimated total income.
//
// This is a distinct sentinel rather than a plain error because the two Notes
// have different operational readiness: Note 11 is a pure comparison this
// service can make today, whereas Note 9 needs a slab computation that is not
// yet implemented here (it belongs with whoever owns the tax engine). Callers
// should treat this as "accepted, Note 9 unverified" and log it, not as a
// rejection — otherwise no declaration could ever be approved.
var ErrNote9NotComputable = errors.New("tax on estimated total income was not supplied; Note 9 could not be applied")

// ErrNote11NotConfigured is returned when the Note 11 ceiling could not be
// applied because tds.basicexemptionlimit is unset (or zero).
//
// Same rationale as ErrNote9NotComputable: the figure is an open item with DOP
// and differs by tax year. Treating an unset limit as a hard refusal would
// reject every declaration in every environment where the key has not yet been
// populated, which is worse than proceeding with the gap logged. Callers must
// log this, not swallow it.
var ErrNote11NotConfigured = errors.New("tds.basicexemptionlimit is not configured; Note 11 ceiling could not be applied")

// CheckForm121Acceptance applies the two Notes that govern whether the person
// responsible for paying may accept the declaration:
//
//	Note 9  — accept only where the tax on the declarant's estimated total
//	          income (field 13) for the tax year will be nil.
//	Note 11 — for a declarant OTHER than a resident individual aged 60 or more
//	          at any time during the tax year, do not accept where the
//	          aggregate income of the nature referred to in s.393(6)
//	          (field 12) exceeds the maximum amount not chargeable to tax.
//
// A REFUSAL always wins over a not-evaluated sentinel. The two Notes are
// independent grounds, so an unevaluatable Note 11 must not stop Note 9 from
// running (and vice versa) — otherwise, with tds.basicexemptionlimit unset,
// a declaration that Note 9 requires be refused would be silently accepted.
// Both checks therefore always run; the sentinels are only returned once
// neither Note has produced a refusal.
//
// Returns nil when the declaration may be accepted, a sentinel (wrapping the
// other, if both applied) when it passed every Note that could be evaluated
// but at least one could not be, and a descriptive error when it must be
// refused.
func CheckForm121Acceptance(in Form121AcceptanceInput) error {
	// ── Note 11 ──
	// The exemption applies only to a resident individual who is a senior
	// citizen — all three conditions, not just the age flag.
	seniorResidentIndividual := in.IsSeniorCitizen &&
		in.DeclarantStatus == DeclarantStatusIndividualResident &&
		in.ResidentialStatus == ResidentialStatusResident

	var note11Deferred error
	if !seniorResidentIndividual {
		switch {
		case in.BasicExemptionLimit <= 0:
			note11Deferred = ErrNote11NotConfigured
		case in.AggregateDeclaredIncome > in.BasicExemptionLimit:
			return fmt.Errorf(
				"declaration cannot be accepted (Note 11): aggregate declared income %.2f exceeds the maximum amount not chargeable to tax %.2f, and the declarant is not a resident individual aged 60 or more during the tax year",
				in.AggregateDeclaredIncome, in.BasicExemptionLimit)
		}
	}

	// ── Note 9 ──
	// The refusal branch runs even when Note 11 could not be evaluated.
	if in.TaxOnTotalIncome != nil && *in.TaxOnTotalIncome > 0 {
		return fmt.Errorf(
			"declaration cannot be accepted (Note 9): tax on the estimated total income of %.2f is %.2f, not nil",
			derefFloat(in.EstimatedTotalIncome), *in.TaxOnTotalIncome)
	}
	if in.TaxOnTotalIncome == nil {
		if note11Deferred != nil {
			// %w keeps errors.Is(err, ErrNote9NotComputable) working; the
			// Note 11 gap rides along in the message.
			return fmt.Errorf("%w (and %v)", ErrNote9NotComputable, note11Deferred)
		}
		return ErrNote9NotComputable
	}

	// Note 9 satisfied. note11Deferred is nil unless the ceiling was unset.
	return note11Deferred
}

func derefFloat(f *float64) float64 {
	if f == nil {
		return 0
	}
	return *f
}

// ---------------------------------------------------------------------------
// Field-12 identity
// ---------------------------------------------------------------------------

// AggregateDeclaredIncome computes Part A field 12 = field 10 + field 11(b).
// The database holds this as a generated column; this mirror exists so the
// handler can reject an inconsistent client-supplied value before the insert.
func AggregateDeclaredIncome(estimatedIncomeOfDecl *float64, priorAmount float64) float64 {
	return derefFloat(estimatedIncomeOfDecl) + priorAmount
}
