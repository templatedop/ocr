// Package postgres — Form 121 / UIN journey (migrations 035_form121_uin.sql
// and 037_form121_full_fields.sql).
//
// This service is the UIN system of record: sequence allocation, composition,
// and persistence all live here. Nothing is synced from McCamish.
//
// The uniqueness rule (as amended by 037 and 051) has two parts:
//
//   - ONE UIN PER DECLARATION, keyed on request_id (uq_uin_registry_request,
//     since 037). 035 enforced one active UIN per customer_id per tax year
//     AND one per pan_number per tax year, and IssueUIN refused to issue when
//     the two disagreed. The notified Form 121 contradicts that — Part A
//     fields 11, 11(a) and 11(b) exist because a declarant may file several
//     declarations in a tax year — so 037 dropped both indexes. The
//     customer_id/PAN cross-check survives as uin_registry.cid_mismatch_flag,
//     recorded rather than raised. See IssueUIN.
//
//   - ONE ACTIVE UIN PER (pan_number, tax_year, tan)
//     (uq_uin_registry_pan_taxyear_tan, since 051). A declarant may hold one
//     UIN per deductor TAN per tax year — which is the multiplicity 037
//     opened up — but the same PAN filing twice against the SAME TAN in the
//     same tax year is a duplicate. Enforced at initiation by the handler via
//     GetExistingByPANTaxYearAndTAN (409), and again inside IssueUIN as a
//     locking pre-check (ErrUINExistsForPANTAN) backed by the index, so a race
//     between two in-flight declarations cannot issue two UINs.
//
// Consequence for Part A fields 11(a)/11(b): a non-zero prior count refers to
// Form 121s filed with OTHER deductors (other TANs) during the tax year,
// which is exactly what Note 6 contemplates ("In case any declaration(s) in
// Form No. 121 is filed before filing this declaration during the tax
// year"). It is not a count of prior filings against this TAN, of which
// there can be at most one.
package postgres

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"time"

	sq "github.com/Masterminds/squirrel"
	"github.com/jackc/pgx/v5"

	config "gitlab.cept.gov.in/it-2.0-common/api-config"
	dblib "gitlab.cept.gov.in/it-2.0-common/n-api-db"
	log "gitlab.cept.gov.in/it-2.0-common/n-api-log"

	"customer-service/core/domain"
)

// Form121Repository handles DB operations for customer_core.uin_sequence,
// customer_core.uin_registry and customer_core.form_121_declaration.
type Form121Repository struct {
	db  *dblib.DB
	cfg *config.Config
}

// NewForm121Repository constructs the repository.
func NewForm121Repository(db *dblib.DB, cfg *config.Config) *Form121Repository {
	return &Form121Repository{db: db, cfg: cfg}
}

// ErrDuplicateCID indicates customer_id and pan_number disagree about which
// UIN applies for a tax year — a duplicate-CID signal (two customer_id
// records for the same person), not a technical failure. Non-retryable: the
// customer_id records must be merged via the existing /nfs/cid-merge/*
// journey (handler/customer_merge.go) before Form 121 can be completed. See
// docs/Form121_UIN_Customer_Portal_Implementation.md §6.4/§6.5.
//
// UNREACHABLE SINCE MIGRATION 037. IssueUIN no longer constructs this: a
// customer_id/PAN disagreement is recorded as uin_registry.cid_mismatch_flag
// instead of aborting issuance (see IssueUIN). The blocking check moved to
// initiation time in handler.detectDuplicateCID, which returns a 409 directly
// rather than this error. The type, the errors.As branch in IssueUIN, and
// activities' non-retryable DuplicateCID path are all kept so the behaviour
// can be restored without re-plumbing, but nothing triggers them today —
// do not document the workflow as capable of a duplicate-CID FAILED outcome.
type ErrDuplicateCID struct {
	CustomerID            int64
	PANNumber             string
	TaxYear               string
	ByCustomerUIN         string // UIN currently on file for CustomerID (empty if none)
	ByPANUIN              string // UIN currently on file for PANNumber (empty if none)
	ConflictingCustomerID int64  // the OTHER customer_id that PANNumber's active UIN belongs to (0 if the PAN has no active UIN)
}

func (e *ErrDuplicateCID) Error() string {
	switch {
	case e.ByPANUIN != "" && e.ConflictingCustomerID != 0:
		// The PAN already has an active UIN, and it belongs to a different
		// customer_id than the one on this request — the common case: two
		// customer_id records for the same person.
		return fmt.Sprintf(
			"duplicate CID: PAN %s is already linked to customer_id %d (existing UIN %s) for tax year %s, "+
				"but this request was submitted for customer_id %d. Merge customer_id %d and customer_id %d "+
				"via the CID merge journey (/nfs/cid-merge/*) before resubmitting Form 121.",
			e.PANNumber, e.ConflictingCustomerID, e.ByPANUIN, e.TaxYear, e.CustomerID, e.CustomerID, e.ConflictingCustomerID,
		)
	case e.ByCustomerUIN != "":
		// The customer already has an active UIN this tax year, but it was
		// issued against a different PAN than the one on this request.
		return fmt.Sprintf(
			"duplicate CID: customer_id %d already has an active UIN %s for tax year %s, issued against a "+
				"different PAN than the one submitted now (%s). Verify the PAN, or if this is a duplicate "+
				"customer profile, merge the records via the CID merge journey (/nfs/cid-merge/*) before "+
				"resubmitting Form 121.",
			e.CustomerID, e.ByCustomerUIN, e.TaxYear, e.PANNumber,
		)
	default:
		return fmt.Sprintf(
			"duplicate CID: customer_id %d and PAN %s disagree on the UIN for tax year %s — merge the duplicate customer_id records before resubmitting Form 121.",
			e.CustomerID, e.PANNumber, e.TaxYear,
		)
	}
}

// ErrUINExistsForPANTAN indicates an active UIN already exists for the same
// (pan_number, tax_year, tan) as the declaration being issued — the 051
// uniqueness rule. Non-retryable: the declaration is a duplicate of one that
// has already been allotted a UIN against this TAN, which retrying cannot
// change. Normally unreachable, because the handler rejects the second
// declaration at initiation (409) while the first is still in flight; it is
// hit only when two declarations for the same key were initiated
// concurrently and both reached approval.
type ErrUINExistsForPANTAN struct {
	RequestID   string
	PANNumber   string
	TaxYear     string
	TAN         string
	ExistingUIN string
	ExistingReq string // request_id the existing UIN was issued for (empty if unknown)
}

func (e *ErrUINExistsForPANTAN) Error() string {
	return fmt.Sprintf(
		"uin already issued: PAN %s already holds active UIN %s for tax year %s against TAN %s (request %s); "+
			"request %s is a duplicate declaration and cannot be allotted a second UIN",
		e.PANNumber, e.ExistingUIN, e.TaxYear, e.TAN, e.ExistingReq, e.RequestID,
	)
}

// form121Columns is the canonical SELECT column list for
// form_121_declaration (migration 037). Includes the two generated columns
// aggregate_declared_income and quarter — see form121WritableColumns.
var form121Columns = []string{
	"declaration_id", "request_id", "customer_id", "agent_code", "employee_id", "tax_year", "pan_number", "tan",
	"ddo_office_id", // 056
	"declarant_type",

	// Part A — declarant (fields 1, 2, 4, 5, 5(a), 6, 7).
	"declarant_name",
	"addr_country", "addr_flat_door_building", "addr_road_street_block",
	"addr_pin_code", "addr_post_office", "addr_area_locality",
	"addr_district", "addr_state",
	"declarant_status", "residential_status",
	"date_of_birth", "is_senior_citizen",
	"email_id", "contact_country_code", "contact_number",

	// Part A — income (fields 9, 10, 11(a), 11(b), 12, 13).
	"nature_of_income", "estimated_income_of_decl",
	"prior_form121_count", "prior_form121_amount",
	"aggregate_declared_income", // GENERATED
	"estimated_total_income",

	// Declaration block.
	"declaration_accepted", "declaration_place", "declaration_date",

	// Part B (field 18 + verification block).
	"declaration_received_date",
	"quarter", // GENERATED
	"verified_by_name", "verified_by_pan", "verification_place", "verification_date",

	// assessed_to_tax and last_assessment_year are deliberately NOT selected.
	// They are 15G/15H columns with no Form 121 equivalent (superseded by
	// field 14 / form_121_prior_itr) and have no corresponding field on
	// domain.Form121Declaration — selecting them would break
	// pgx.RowToStructByName, which needs a struct field per returned column.
	// 037 leaves the columns in the table so pre-037 data survives.

	"uin", "submitted_at",
	"created_at", "updated_at", "created_by", "updated_by", "version",
	// deleted_at is selected because domain.Form121Declaration.DeletedAt is
	// db-tagged; pgx.RowToStructByName requires a column for every mapped
	// field it scans into.
	"deleted_at",
}

// form121WritableColumns is form121Columns minus the GENERATED columns.
// PostgreSQL rejects any INSERT or UPDATE that names a generated column, so
// every write path must use this list, never form121Columns.
var form121WritableColumns = []string{
	"declaration_id", "request_id", "customer_id", "agent_code", "employee_id", "tax_year", "pan_number", "tan",
	"ddo_office_id",
	"declarant_type",
	"declarant_name",
	"addr_country", "addr_flat_door_building", "addr_road_street_block",
	"addr_pin_code", "addr_post_office", "addr_area_locality",
	"addr_district", "addr_state",
	"declarant_status", "residential_status",
	"date_of_birth", "is_senior_citizen",
	"email_id", "contact_country_code", "contact_number",
	"nature_of_income", "estimated_income_of_decl",
	"prior_form121_count", "prior_form121_amount",
	"estimated_total_income",
	"declaration_accepted", "declaration_place", "declaration_date",
	"declaration_received_date",
	"verified_by_name", "verified_by_pan", "verification_place", "verification_date",
	"created_by",
}

// uinRegistryColumns is the canonical column list for uin_registry.
var uinRegistryColumns = []string{
	"uin", "customer_id", "agent_code", "employee_id", "pan_number", "tax_year", "sequence_number", "tan",
	"ddo_office_id", // 056
	"request_id", "issued_at", "valid_from", "valid_to", "is_active",
	"quarter", "declaration_received_date", "cid_mismatch_flag",
	"created_at", "updated_at", "created_by", "updated_by", "version",
}

// ---------------------------------------------------------------------------
// GetByRequestID returns the Form 121 declaration for a service request.
// ---------------------------------------------------------------------------
func (r *Form121Repository) GetByRequestID(ctx context.Context, requestID string) (*domain.Form121Declaration, error) {
	timeout := r.cfg.GetDuration("db.QueryTimeoutLow")
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	builder := dblib.Psql.Select(form121Columns...).
		From("customer_core.form_121_declaration").
		Where(sq.And{
			sq.Eq{"request_id": requestID},
			sq.Eq{"deleted_at": nil},
		})

	result, err := dblib.SelectOne(ctx, r.db, builder, pgx.RowToStructByName[domain.Form121Declaration])
	if err != nil {
		log.Error(ctx, "Form121.GetByRequestID [%s]: %v", requestID, err)
		return nil, err
	}

	// Part A field 14 lives in its own table (a repeating group of up to two
	// rows), so it cannot come back on the declaration SELECT. Loading it here
	// rather than leaving it to callers is deliberate: without it the field 14
	// rows are write-only, and every caller would have to remember the second
	// query.
	itrs, err := r.listPriorITRs(ctx, result.DeclarationID)
	if err != nil {
		log.Error(ctx, "Form121.GetByRequestID [%s]: prior ITRs: %v", requestID, err)
		return nil, err
	}
	result.PriorITRs = itrs

	return &result, nil
}

// priorITRColumns is the canonical column list for form_121_prior_itr
// (Part A field 14).
var priorITRColumns = []string{
	"prior_itr_id", "declaration_id", "sl_no", "tax_year",
	"acknowledgment_number", "returned_income",
	"created_at", "updated_at", "created_by", "updated_by",
}

// ---------------------------------------------------------------------------
// listPriorITRs returns the Part A field 14 rows for a declaration, ordered by
// Sl. No. so they render in the order printed on the form. Returns nil (not an
// error) when the declarant filed no ITR — the form does not require one.
// ---------------------------------------------------------------------------
func (r *Form121Repository) listPriorITRs(ctx context.Context, declarationID string) ([]domain.Form121PriorITR, error) {
	builder := dblib.Psql.Select(priorITRColumns...).
		From("customer_core.form_121_prior_itr").
		Where(sq.Eq{"declaration_id": declarationID}).
		OrderBy("sl_no ASC")

	sqlStr, args, err := builder.ToSql()
	if err != nil {
		return nil, fmt.Errorf("build prior ITR query: %w", err)
	}
	rows, err := r.db.Query(ctx, sqlStr, args...)
	if err != nil {
		return nil, fmt.Errorf("query prior ITRs for %s: %w", declarationID, err)
	}
	defer rows.Close()

	out, err := pgx.CollectRows(rows, pgx.RowToStructByName[domain.Form121PriorITR])
	if err != nil {
		return nil, fmt.Errorf("scan prior ITRs for %s: %w", declarationID, err)
	}
	if len(out) == 0 {
		return nil, nil
	}
	return out, nil
}

// ---------------------------------------------------------------------------
// GetActiveUINByCustomer is the reuse lookup by customer_id. Returns
// (nil, nil) when no active UIN exists for the customer in the tax year.
// Non-locking (plain SELECT) — used for the advisory check at initiation
// (§8). The authoritative, locking check lives in IssueUIN (§6.4).
// ---------------------------------------------------------------------------
func (r *Form121Repository) GetActiveUINByCustomer(ctx context.Context, customerID int64, taxYear string) (*domain.UINRegistry, error) {
	timeout := r.cfg.GetDuration("db.QueryTimeoutLow")
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	builder := dblib.Psql.Select(uinRegistryColumns...).
		From("customer_core.uin_registry").
		Where(sq.And{
			sq.Eq{"customer_id": customerID},
			sq.Eq{"tax_year": taxYear},
			sq.Eq{"is_active": true},
		}).
		// Since 037 a customer may hold more than one UIN in a tax year
		// (Part A field 11), so this is no longer a single-row lookup by
		// construction. Return the most recent; a caller needing the full
		// set must query uin_registry directly (no list accessor exists yet).
		OrderBy("issued_at DESC").
		Limit(1)

	result, err := dblib.SelectOne(ctx, r.db, builder, pgx.RowToStructByName[domain.UINRegistry])
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, nil
		}
		log.Error(ctx, "Form121.GetActiveUINByCustomer [%d/%s]: %v", customerID, taxYear, err)
		return nil, err
	}
	return &result, nil
}

// ---------------------------------------------------------------------------
// GetActiveUINsByCustomer returns all active UINs for a customer in a tax year
// (e.g. across multiple deductor TANs).
// ---------------------------------------------------------------------------
func (r *Form121Repository) GetActiveUINsByCustomer(ctx context.Context, customerID int64, taxYear string) ([]domain.UINRegistry, error) {
	timeout := r.cfg.GetDuration("db.QueryTimeoutLow")
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	builder := dblib.Psql.Select(uinRegistryColumns...).
		From("customer_core.uin_registry").
		Where(sq.And{
			sq.Eq{"customer_id": customerID},
			sq.Eq{"tax_year": taxYear},
			sq.Eq{"is_active": true},
		}).
		OrderBy("issued_at DESC")

	results, err := dblib.SelectRows(ctx, r.db, builder, pgx.RowToStructByName[domain.UINRegistry])
	if err != nil {
		log.Error(ctx, "Form121.GetActiveUINsByCustomer [%d/%s]: %v", customerID, taxYear, err)
		return nil, err
	}
	return results, nil
}

// ---------------------------------------------------------------------------
// GetActiveUINByAgent returns the active UIN for an agent in a tax year.
// (nil, nil) when no active UIN exists for the agent in the tax year.
// ---------------------------------------------------------------------------
func (r *Form121Repository) GetActiveUINByAgent(ctx context.Context, agentCode string, taxYear string) (*domain.UINRegistry, error) {
	timeout := r.cfg.GetDuration("db.QueryTimeoutLow")
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	builder := dblib.Psql.Select(uinRegistryColumns...).
		From("customer_core.uin_registry").
		Where(sq.And{
			sq.Eq{"agent_code": agentCode},
			sq.Eq{"tax_year": taxYear},
			sq.Eq{"is_active": true},
		}).
		OrderBy("issued_at DESC").
		Limit(1)

	result, err := dblib.SelectOne(ctx, r.db, builder, pgx.RowToStructByName[domain.UINRegistry])
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, nil
		}
		log.Error(ctx, "Form121.GetActiveUINByAgent [%s/%s]: %v", agentCode, taxYear, err)
		return nil, err
	}
	return &result, nil
}

// ---------------------------------------------------------------------------
// GetActiveUINByPAN is the reuse lookup by pan_number. Returns (nil, nil)
// when no active UIN exists for the PAN in the tax year. Non-locking — see
// GetActiveUINByCustomer.
// ---------------------------------------------------------------------------
func (r *Form121Repository) GetActiveUINByPAN(ctx context.Context, pan, taxYear string) (*domain.UINRegistry, error) {
	timeout := r.cfg.GetDuration("db.QueryTimeoutLow")
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	builder := dblib.Psql.Select(uinRegistryColumns...).
		From("customer_core.uin_registry").
		Where(sq.And{
			sq.Eq{"pan_number": pan},
			sq.Eq{"tax_year": taxYear},
			sq.Eq{"is_active": true},
		}).
		// See GetActiveUINByCustomer — multiple rows are legitimate since 037.
		OrderBy("issued_at DESC").
		Limit(1)

	result, err := dblib.SelectOne(ctx, r.db, builder, pgx.RowToStructByName[domain.UINRegistry])
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, nil
		}
		log.Error(ctx, "Form121.GetActiveUINByPAN [%s/%s]: %v", pan, taxYear, err)
		return nil, err
	}
	return &result, nil
}

// GetActiveUINByPANTAN returns the active UIN record for a given PAN, TAN, and tax year.
// Returns (nil, nil) if no active UIN exists for the combination.
func (r *Form121Repository) GetActiveUINByPANTAN(ctx context.Context, pan, tan, taxYear string) (*domain.UINRegistry, error) {
	timeout := r.cfg.GetDuration("db.QueryTimeoutLow")
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	whereClause := sq.And{
		sq.Eq{"pan_number": pan},
		sq.Eq{"tan": tan},
		sq.Eq{"is_active": true},
	}
	if taxYear != "" {
		whereClause = append(whereClause, sq.Eq{"tax_year": taxYear})
	}

	builder := dblib.Psql.Select(uinRegistryColumns...).
		From("customer_core.uin_registry").
		Where(whereClause).
		OrderBy("issued_at DESC").
		Limit(1)

	result, err := dblib.SelectOne(ctx, r.db, builder, pgx.RowToStructByName[domain.UINRegistry])
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, nil
		}
		log.Error(ctx, "Form121.GetActiveUINByPANTAN [%s/%s/%s]: %v", pan, tan, taxYear, err)
		return nil, err
	}
	return &result, nil
}

// GetExistingByPANTaxYearAndTAN returns the live or completed Form 121
// declaration already on file for (pan, taxYear, tan), or (nil, nil).
func (r *Form121Repository) GetExistingByPANTaxYearAndTAN(
	ctx context.Context,
	pan string,
	taxYear string,
	tan string,
) (*domain.Form121Declaration, error) {
	timeout := r.cfg.GetDuration("db.QueryTimeoutLow")
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	// Uniqueness (051): ONE Form 121 per PAN per tax year PER DEDUCTOR TAN.
	// The same PAN may file against a different TAN in the same tax year
	// (Part A field 11). Enforced here at initiation so the duplicate is
	// refused before data entry / QC; uq_uin_registry_pan_taxyear_tan and
	// the IssueUIN pre-check are the backstop at issuance.
	//
	// Terminal FAILURES must not block: a declaration that was rejected,
	// withdrawn, expired or errored is not an accepted declaration, and the
	// declarant has to be able to correct and refile. Only a live or completed
	// one counts, which mirrors ServiceRequestRepository.CheckDuplicateRequest.
	// Without this join a single rejection would lock the PAN out for the rest
	// of the tax year.
	cols := make([]string, 0, len(form121Columns))
	for _, c := range form121Columns {
		cols = append(cols, "d."+c)
	}

	builder := dblib.Psql.
		Select(cols...).
		From("customer_core.form_121_declaration d").
		Join("customer_core.service_request s ON s.request_id = d.request_id").
		Where(sq.And{
			sq.Eq{"d.pan_number": pan},
			sq.Eq{"d.tax_year": taxYear},
			sq.Eq{"d.tan": tan},
			sq.Eq{"d.deleted_at": nil},
			sq.Eq{"s.deleted_at": nil},
			sq.Expr("s.status NOT IN ('REJECTED','WITHDRAWN','FAILED','DOCUMENTS_EXPIRED')"),
		}).
		// A completed declaration outranks an in-flight one for the error
		// message, and this makes the single row deterministic.
		OrderBy("d.created_at DESC").
		Limit(1)

	result, err := dblib.SelectOne(
		ctx,
		r.db,
		builder,
		pgx.RowToStructByName[domain.Form121Declaration],
	)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, nil
		}

		log.Error(
			ctx,
			"Form121.GetExistingByPANTaxYearAndTAN [%s/%s/%s]: %v",
			pan,
			taxYear,
			tan,
			err,
		)
		return nil, err
	}

	return &result, nil
}

// ---------------------------------------------------------------------------
// GetUINByPolicy resolves a policy to its holding customer's active UIN for a
// tax year, via policy_customer_mapping. This is what PSWD calls to populate
// the UIN placeholder on sanctioned letters.
// ---------------------------------------------------------------------------
func (r *Form121Repository) GetUINByPolicy(ctx context.Context, policyNumber, taxYear string) (*domain.UINRegistry, error) {
	timeout := r.cfg.GetDuration("db.QueryTimeoutLow")
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	cols := make([]string, 0, len(uinRegistryColumns))
	for _, c := range uinRegistryColumns {
		cols = append(cols, "u."+c)
	}

	builder := dblib.Psql.Select(cols...).
		From("customer_core.uin_registry u").
		Join("customer_core.policy_customer_mapping m ON m.customer_id = u.customer_id").
		Where(sq.And{
			sq.Eq{"m.policy_number": policyNumber},
			sq.Eq{"m.is_active": true},
			sq.Eq{"u.is_active": true},
			sq.Eq{"u.tax_year": taxYear},
		}).
		// Since 037 a customer may hold several active UINs in one tax year
		// (Part A field 11), so this join can match more than one row and
		// CollectOneRow would fail. PSWD wants the current one for the
		// sanctioned letter — take the most recent.
		OrderBy("u.issued_at DESC").
		Limit(1)

	result, err := dblib.SelectOne(ctx, r.db, builder, pgx.RowToStructByName[domain.UINRegistry])
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, nil
		}
		log.Error(ctx, "Form121.GetUINByPolicy [%s/%s]: %v", policyNumber, taxYear, err)
		return nil, err
	}
	return &result, nil
}

// ---------------------------------------------------------------------------
// CreateForm121RequestWithDocs creates the service_request, form_121_declaration,
// audit_log AND any uploaded document rows in a SINGLE transaction (mirrors
// BankDetailChangeRepository.CreateBankDetailRequestWithDocs). docs may be
// empty. Returns the generated document IDs.
// ---------------------------------------------------------------------------
func (r *Form121Repository) CreateForm121RequestWithDocs(
	ctx context.Context,
	sr *domain.ServiceRequest,
	decl *domain.Form121Declaration,
	audit *domain.AuditLog,
	docs []domain.DocumentUpload,
) ([]string, error) {
	timeout := r.cfg.GetDuration("db.QueryTimeoutMed")
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	var documentIDs []string
	err := r.db.WithTx(ctx, func(tx pgx.Tx) error {
		batch := &pgx.Batch{}

		var custID *int64
		if sr.CustomerID > 0 {
			custID = &sr.CustomerID
		}

		var srCreatedBy int64
		if cb, err := strconv.ParseInt(sr.CreatedBy, 10, 64); err == nil {
			srCreatedBy = cb
		} else if sr.CustomerID > 0 {
			srCreatedBy = sr.CustomerID
		}

		// 1. INSERT service_request.
		srSQL, srArgs, err := dblib.Psql.Insert("customer_core.service_request").
			Columns(
				"request_id", "ticket_number", "customer_id", "agent_code", "policy_number",
				"request_type", "auth_method", "status", "channel", "office_id", "ho_office_id",
				"initiated_by", "sla_deadline", "created_by", "metadata",
			).
			Values(
				sr.RequestID, sr.TicketNumber, custID, sr.AgentCode, sr.PolicyNumber,
				sr.RequestType, sr.AuthMethod, sr.Status, sr.Channel, sr.OfficeID, sr.HOOfficeID,
				sr.InitiatedBy, sr.SLADeadline, srCreatedBy, nil,
			).
			Suffix("RETURNING request_id, ticket_number, status, created_at, version").
			ToSql()
		if err != nil {
			return fmt.Errorf("build service_request insert: %w", err)
		}
		batch.Queue(srSQL, srArgs...)

		declCustID := decl.CustomerID
		if declCustID != nil && *declCustID <= 0 {
			declCustID = nil
		}

		// 2. INSERT form_121_declaration.
		//
		// Uses form121WritableColumns — aggregate_declared_income (Part A
		// field 12) and quarter are GENERATED columns and must not be named
		// here. The RETURNING clause reads them back so the caller sees the
		// values the database computed, not a client guess.
		declSQL, declArgs, err := dblib.Psql.Insert("customer_core.form_121_declaration").
			Columns(form121WritableColumns...).
			Values(
				decl.DeclarationID, decl.RequestID, declCustID, decl.AgentCode, decl.EmployeeID, decl.TaxYear, decl.PANNumber, decl.TAN,
				decl.DDOOfficeID,
				decl.DeclarantType,
				decl.DeclarantName,
				decl.Country, decl.FlatDoorBuilding, decl.RoadStreetBlock,
				decl.PINCode, decl.PostOffice, decl.AreaLocality,
				decl.District, decl.State,
				decl.DeclarantStatus, decl.ResidentialStatus,
				decl.DateOfBirth, decl.IsSeniorCitizen,
				decl.EmailID, decl.ContactCountryCode, decl.ContactNumber,
				decl.NatureOfIncome, decl.EstimatedIncomeOfDecl,
				decl.PriorForm121Count, decl.PriorForm121Amount,
				decl.EstimatedTotalIncome,
				decl.DeclarationAccepted, decl.DeclarationPlace, decl.DeclarationDate,
				decl.DeclarationReceivedDate,
				decl.VerifiedByName, decl.VerifiedByPAN, decl.VerificationPlace, decl.VerificationDate,
				decl.CreatedBy,
			).
			Suffix("RETURNING declaration_id, created_at, aggregate_declared_income, quarter").
			ToSql()
		if err != nil {
			return fmt.Errorf("build form_121_declaration insert: %w", err)
		}
		batch.Queue(declSQL, declArgs...)

		// 2a. INSERT the Part A field 14 rows (ITR for the previous two tax
		// years). At most two; skipped entirely when the declarant filed none.
		for i := range decl.PriorITRs {
			itr := &decl.PriorITRs[i]
			itrSQL, itrArgs, err := dblib.Psql.Insert("customer_core.form_121_prior_itr").
				Columns("declaration_id", "sl_no", "tax_year", "acknowledgment_number", "returned_income", "created_by").
				Values(decl.DeclarationID, itr.SlNo, itr.TaxYear, itr.AcknowledgmentNumber, itr.ReturnedIncome, decl.CreatedBy).
				Suffix("RETURNING prior_itr_id").
				ToSql()
			if err != nil {
				return fmt.Errorf("build form_121_prior_itr insert [sl_no %d]: %w", itr.SlNo, err)
			}
			batch.Queue(itrSQL, itrArgs...)
		}

		// 3. INSERT audit_log (BR-NFS-016 — every operation is audited).
		var auditPerformedBy int64
		if apb, err := strconv.ParseInt(audit.PerformedByID, 10, 64); err == nil {
			auditPerformedBy = apb
		} else if sr.CustomerID > 0 {
			auditPerformedBy = sr.CustomerID
		}
		auditSQL, auditArgs, err := dblib.Psql.Insert("customer_core.audit_log").
			Columns("audit_id", "request_id", "action_type", "new_value", "performed_by", "channel", "office_id").
			Values(audit.AuditID, audit.RequestID, audit.ActionType, audit.NewValueJSON, auditPerformedBy, audit.Channel, audit.OfficeID).
			ToSql()
		if err != nil {
			return fmt.Errorf("build audit_log insert: %w", err)
		}
		batch.Queue(auditSQL, auditArgs...)

		// 4. INSERT any documents supplied at initiation.
		for i := range docs {
			var docUploadedBy int64
			if ub, err := strconv.ParseInt(docs[i].UploadedBy, 10, 64); err == nil {
				docUploadedBy = ub
			} else if sr.CustomerID > 0 {
				docUploadedBy = sr.CustomerID
			}
			var docCreatedBy int64
			if cb, err := strconv.ParseInt(docs[i].CreatedBy, 10, 64); err == nil {
				docCreatedBy = cb
			} else if sr.CustomerID > 0 {
				docCreatedBy = sr.CustomerID
			}
			docSQL, docArgs, err := dblib.Psql.Insert("customer_core.document_upload").
				Columns(
					"request_id", "document_type",
					"file_name", "file_url", "file_size_bytes", "mime_type",
					"uploaded_by", "upload_channel", "verification_status", "created_by",
				).
				Values(
					docs[i].RequestID, docs[i].DocumentType,
					docs[i].FileName, docs[i].FileURL, docs[i].FileSizeBytes, docs[i].MimeType,
					docUploadedBy, docs[i].UploadChannel, docs[i].VerificationStatus, docCreatedBy,
				).
				Suffix("RETURNING document_id, uploaded_at").
				ToSql()
			if err != nil {
				return fmt.Errorf("build document_upload insert: %w", err)
			}
			batch.Queue(docSQL, docArgs...)
		}

		br := tx.SendBatch(ctx, batch)
		defer br.Close()

		if err := br.QueryRow().Scan(&sr.RequestID, &sr.TicketNumber, &sr.Status, &sr.CreatedAt, &sr.Version); err != nil {
			return fmt.Errorf("scan service_request result: %w", err)
		}
		if err := br.QueryRow().Scan(
			&decl.DeclarationID, &decl.CreatedAt,
			&decl.AggregateDeclaredIncome, &decl.Quarter,
		); err != nil {
			return fmt.Errorf("scan form_121_declaration result: %w", err)
		}
		for i := range decl.PriorITRs {
			if err := br.QueryRow().Scan(&decl.PriorITRs[i].PriorITRID); err != nil {
				return fmt.Errorf("scan form_121_prior_itr[%d] result: %w", i, err)
			}
		}
		if _, err := br.Exec(); err != nil {
			return fmt.Errorf("exec audit_log insert: %w", err)
		}
		for i := range docs {
			var documentID string
			if err := br.QueryRow().Scan(&documentID, &docs[i].UploadedAt); err != nil {
				return fmt.Errorf("scan document[%d] result: %w", i, err)
			}
			docs[i].DocumentID = documentID
			documentIDs = append(documentIDs, documentID)
		}
		return nil
	})
	return documentIDs, err
}

// ---------------------------------------------------------------------------
// LinkUINToDeclaration sets form_121_declaration.uin + submitted_at, batched
// with the audit_log write. tx is optional: when nil, runs in its own
// transaction; when supplied (from IssueUIN), participates in the caller's
// transaction so the UIN row and the link happen atomically.
// ---------------------------------------------------------------------------
// UNREFERENCED SINCE MIGRATION 037: IssueUIN uses the private linkAndAudit
// instead, which does the same UPDATE + audit write inside the issuance
// transaction. Kept only because it is exported; if nothing outside this
// package adopts it, delete it rather than let the two copies drift.
func (r *Form121Repository) LinkUINToDeclaration(ctx context.Context, tx pgx.Tx, requestID, uin string, audit *domain.AuditLog) error {
	linkSQL, linkArgs, err := dblib.Psql.Update("customer_core.form_121_declaration").
		Set("uin", uin).
		Set("submitted_at", sq.Expr("NOW()")).
		Where(sq.And{
			sq.Eq{"request_id": requestID},
			sq.Eq{"deleted_at": nil},
		}).
		ToSql()
	if err != nil {
		return fmt.Errorf("build form_121_declaration link: %w", err)
	}

	var auditPerformedBy int64
	if apb, err := strconv.ParseInt(audit.PerformedByID, 10, 64); err == nil {
		auditPerformedBy = apb
	}

	auditSQL, auditArgs, err := dblib.Psql.Insert("customer_core.audit_log").
		Columns("audit_id", "request_id", "action_type", "new_value", "performed_by", "channel", "office_id").
		Values(audit.AuditID, audit.RequestID, audit.ActionType, audit.NewValueJSON, auditPerformedBy, audit.Channel, audit.OfficeID).
		ToSql()
	if err != nil {
		return fmt.Errorf("build audit_log insert: %w", err)
	}

	exec := func(tx pgx.Tx) error {
		batch := &pgx.Batch{}
		batch.Queue(linkSQL, linkArgs...)
		batch.Queue(auditSQL, auditArgs...)
		br := tx.SendBatch(ctx, batch)
		defer br.Close()
		if _, err := br.Exec(); err != nil {
			return fmt.Errorf("exec form_121_declaration link: %w", err)
		}
		if _, err := br.Exec(); err != nil {
			return fmt.Errorf("exec audit_log insert: %w", err)
		}
		return nil
	}

	if tx != nil {
		return exec(tx)
	}
	timeout := r.cfg.GetDuration("db.QueryTimeoutMed")
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	return r.db.WithTx(ctx, exec)
}

// ---------------------------------------------------------------------------
// nextSequence atomically increments customer_core.uin_sequence for a tax
// year and returns the new value. Runs inside the caller's transaction (tx)
// so it participates in the IssueUIN transaction boundary. Mirrors
// ServiceRequestRepository.GenerateTicketNumber.
// ---------------------------------------------------------------------------
func (r *Form121Repository) nextSequence(ctx context.Context, tx pgx.Tx, taxYear string) (int64, error) {
	upsertSQL := `
		INSERT INTO customer_core.uin_sequence (tax_year, sequence_value)
		VALUES ($1, 1)
		ON CONFLICT (tax_year)
		DO UPDATE SET sequence_value = customer_core.uin_sequence.sequence_value + 1, updated_at = NOW()
		RETURNING sequence_value`

	var seq int64
	row := tx.QueryRow(ctx, upsertSQL, taxYear)
	if err := row.Scan(&seq); err != nil {
		return 0, fmt.Errorf("allocate uin sequence for %s: %w", taxYear, err)
	}
	if seq > 999999999 {
		return 0, fmt.Errorf("uin sequence for tax year %s exhausted (%d)", taxYear, seq)
	}
	return seq, nil
}

// lockActiveUIN loads the most recent active uin_registry row matching pred
// FOR UPDATE, or (nil, nil) if none exists.
//
// The ORDER BY / LIMIT 1 is required since 037: customer_id and pan_number
// are no longer unique per tax year (a declarant may file more than one
// Form 121 — Part A field 11), so these predicates can legitimately match
// several rows and CollectOneRow would otherwise fail.
func lockActiveUIN(ctx context.Context, tx pgx.Tx, pred sq.Sqlizer) (*domain.UINRegistry, error) {
	builder := dblib.Psql.Select(uinRegistryColumns...).
		From("customer_core.uin_registry").
		Where(pred).
		OrderBy("issued_at DESC").
		Limit(1).
		Suffix("FOR UPDATE")

	sqlStr, args, err := builder.ToSql()
	if err != nil {
		return nil, fmt.Errorf("build lockActiveUIN query: %w", err)
	}
	rows, err := tx.Query(ctx, sqlStr, args...)
	if err != nil {
		return nil, fmt.Errorf("lockActiveUIN query: %w", err)
	}
	defer rows.Close()

	reg, err := pgx.CollectOneRow(rows, pgx.RowToStructByName[domain.UINRegistry])
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, nil
		}
		return nil, fmt.Errorf("scan lockActiveUIN: %w", err)
	}
	return &reg, nil
}

// ---------------------------------------------------------------------------
// IssueUIN is the whole issuance transaction. Takes only the request id —
// customer_id, pan_number, tax_year, tan and the received date are read from
// the form_121_declaration row inside the transaction, so a caller cannot
// invoke this with parameters that disagree with the stored declaration.
//
// UNIQUENESS MODEL (changed by migration 037)
//
// The unit of uniqueness is the DECLARATION, not the customer or the PAN.
// 035 enforced one active UIN per customer_id per tax year and one per
// pan_number per tax year, and refused to issue when the two lookups
// disagreed. The notified Form 121 contradicts that: Part A fields 11, 11(a)
// and 11(b) ("Details of Form No. 121 other than this form filed during the
// tax year") exist precisely because a declarant may file several
// declarations in one tax year — typically one per nature of income (field 9)
// or one per deductor. Under 035 the second one could never be issued.
//
// So: one UIN per request_id, enforced by uq_uin_registry_request.
//
// ADDED BY 051: one active UIN per (pan_number, tax_year, tan). The handler
// already refuses a second declaration for the same key at initiation; this
// transaction re-checks under lock before allocating a sequence number, and
// returns ErrUINExistsForPANTAN if a UIN was issued for the key in the
// meantime. The check runs BEFORE nextSequence so a refused issuance does
// not burn a sequence number. uq_uin_registry_pan_taxyear_tan is the last
// line of defence; see the INSERT for why a conflict there is left to abort.
//
// The customer_id/PAN cross-check is NOT discarded — a PAN whose existing
// UINs belong to a DIFFERENT customer_id is still a duplicate-CID signal
// (two customer records for one person). It is now recorded on the issued row
// as cid_mismatch_flag rather than raised as an error, because refusing to
// issue would block a legitimate filing on the strength of a data-quality
// problem elsewhere. The blocking check remains at initiation time in the
// handler, where the operator can still act on it before doing the work.
//
// Outcomes:
//   - No UIN yet for this request_id → allocate + insert, return (uin, true, nil).
//   - A UIN already exists for this request_id → return it unchanged,
//     (uin, false, nil). This is the idempotent-retry path: a Temporal retry
//     of this activity hits this branch and returns the same UIN.
//
// QUARTER (Note 8)
//
// The deductor must allot a UIN to every Form 121 received during a quarter
// and report it in the TDS statement for that same quarter. The quarter is
// taken from the declaration's received date (Part B field 18), never from
// NOW() — a form received at a counter on 28 June and approved on 3 July
// belongs to Q1. The sequence itself stays ANNUAL: the 26-character format
// encodes only the tax year, so resetting per quarter would compose two
// identical UINs in the same year.
//
// This is the only place UINs are created; there is no other write path into
// uin_registry.
// ---------------------------------------------------------------------------
func (r *Form121Repository) IssueUIN(ctx context.Context, requestID string) (*domain.UINRegistry, bool, error) {
	timeout := r.cfg.GetDuration("db.QueryTimeoutMed")
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	var result domain.UINRegistry
	var created bool

	err := r.db.WithTx(ctx, func(tx pgx.Tx) error {
		// Load the declaration from inside the transaction — the single
		// source of truth for what gets issued, not whatever the caller
		// happens to pass in.
		var customerID *int64
		var agentCode *string
		var employeeID *int64
		var ddoOfficeID *int64
		var pan, taxYear, tan string
		var receivedDate *time.Time
		declRow := tx.QueryRow(ctx,
			`SELECT customer_id, agent_code, employee_id, pan_number, tax_year, tan, ddo_office_id, declaration_received_date
			   FROM customer_core.form_121_declaration
			  WHERE request_id = $1 AND deleted_at IS NULL`,
			requestID,
		)
		if err := declRow.Scan(&customerID, &agentCode, &employeeID, &pan, &taxYear, &tan, &ddoOfficeID, &receivedDate); err != nil {
			return fmt.Errorf("load form_121_declaration for %s: %w", requestID, err)
		}

		// Idempotency: one UIN per declaration. A retry finds the row it
		// wrote last time and returns it untouched.
		existing, err := lockActiveUIN(ctx, tx, sq.Eq{"request_id": requestID})
		if err != nil {
			return fmt.Errorf("lock existing UIN for request %s: %w", requestID, err)
		}
		if existing != nil {
			result = *existing
			created = false
			return r.linkAndAudit(ctx, tx, requestID, existing.UIN, customerID, agentCode, employeeID)
		}

		// Note 8 — the quarter comes from the received date. Fall back to the
		// current date only when the received date was never captured (pre-037
		// declarations); log-visible via the audit trail, not silently wrong
		// for new rows, which validate declaration_received_date at intake.
		effectiveReceived := time.Now().UTC()
		if receivedDate != nil {
			effectiveReceived = *receivedDate
		}
		quarter := domain.QuarterFor(effectiveReceived)

		// 051 uniqueness: one active UIN per (pan_number, tax_year, tan).
		// Locking read so two concurrent issuances for different requests
		// with the same key serialise on the existing row; if neither has a
		// row yet, uq_uin_registry_pan_taxyear_tan decides the loser at
		// INSERT (23505 → transaction error → activity retry → this branch).
		conflict, err := lockActiveUIN(ctx, tx, sq.And{
			sq.Eq{"pan_number": pan},
			sq.Eq{"tax_year": taxYear},
			sq.Eq{"tan": tan},
			sq.Eq{"is_active": true},
		})
		if err != nil {
			return fmt.Errorf("lock existing UIN for PAN/TAN %s/%s/%s: %w", pan, taxYear, tan, err)
		}
		if conflict != nil {
			existingReq := ""
			if conflict.RequestID != nil {
				existingReq = *conflict.RequestID
			}
			return &ErrUINExistsForPANTAN{
				RequestID:   requestID,
				PANNumber:   pan,
				TaxYear:     taxYear,
				TAN:         tan,
				ExistingUIN: conflict.UIN,
				ExistingReq: existingReq,
			}
		}

		// Advisory duplicate-CID detection. Does NOT block issuance — see the
		// uniqueness note above. We look for an active UIN on this PAN that
		// belongs to some OTHER customer_id.
		var cidMismatch bool
		if customerID != nil && *customerID > 0 {
			cidMismatch, err = panBelongsToAnotherCustomer(ctx, tx, pan, taxYear, *customerID)
			if err != nil {
				return fmt.Errorf("cid mismatch check for %s: %w", requestID, err)
			}
		}

		seq, err := r.nextSequence(ctx, tx, taxYear)
		if err != nil {
			return err
		}
		uinStr, err := domain.ComposeUIN(seq, taxYear, tan)
		if err != nil {
			return fmt.Errorf("compose uin for %s: %w", requestID, err)
		}
		validFrom, validTo, err := domain.TaxYearBounds(taxYear)
		if err != nil {
			return fmt.Errorf("tax year bounds for %s: %w", requestID, err)
		}
		seqStr := fmt.Sprintf("D%09d", seq)
		var createdBy string
		if customerID != nil && *customerID > 0 {
			createdBy = fmt.Sprintf("%d", *customerID)
		} else if employeeID != nil && *employeeID > 0 {
			createdBy = fmt.Sprintf("%d", *employeeID)
		} else if agentCode != nil && *agentCode != "" {
			createdBy = *agentCode
		}

		insSQL, insArgs, err := dblib.Psql.Insert("customer_core.uin_registry").
			Columns(
				"uin", "customer_id", "agent_code", "employee_id", "pan_number", "tax_year", "sequence_number", "tan",
				"ddo_office_id",
				"request_id", "valid_from", "valid_to",
				"quarter", "declaration_received_date", "cid_mismatch_flag",
				"created_by",
			).
			Values(
				uinStr, customerID, agentCode, employeeID, pan, taxYear, seqStr, tan,
				ddoOfficeID,
				requestID, validFrom, validTo,
				quarter, receivedDate, cidMismatch,
				createdBy,
			).
			// Concurrency: the lockActiveUIN(request_id) probe above cannot
			// serialise two callers, because FOR UPDATE on a row that does not
			// exist yet locks nothing (PostgreSQL has no gap locks in READ
			// COMMITTED). Two concurrent issuances for the same request are
			// therefore both able to reach this INSERT.
			//
			// ON CONFLICT DO NOTHING rather than catching the 23505:
			// a unique violation raised by tx.Exec aborts the entire
			// transaction (SQLSTATE 25P02), so every subsequent statement on
			// this same tx — the re-read, the link, the audit — would fail
			// with "current transaction is aborted". Recovering from the error
			// would need an explicit SAVEPOINT; declaring the conflict up
			// front avoids the abort altogether.
			//
			// The arbiter must repeat uq_uin_registry_request's predicate for
			// PostgreSQL to infer the partial index. A conflict on the `uin`
			// primary key is deliberately NOT covered here: that would mean
			// the sequence produced a duplicate, which is a real bug and must
			// surface as an error. Likewise uq_uin_registry_pan_taxyear_tan
			// (051) is not an arbiter: the locking pre-check above already
			// handles the committed-row case, and a 23505 from the index only
			// happens when two first-time issuances for the same key race —
			// the transaction aborts, Temporal retries, and the retry takes
			// the ErrUINExistsForPANTAN branch above.
			Suffix("ON CONFLICT (request_id) WHERE request_id IS NOT NULL DO NOTHING").
			ToSql()
		if err != nil {
			return fmt.Errorf("build uin_registry insert: %w", err)
		}
		tag, err := tx.Exec(ctx, insSQL, insArgs...)
		if err != nil {
			return fmt.Errorf("insert uin_registry for %s: %w", requestID, err)
		}
		if tag.RowsAffected() == 0 {
			// A concurrent call for the same request won. Its row is already
			// committed-or-locked; re-read and return it, which is the same
			// answer this call would have produced.
			winner, rerr := lockActiveUIN(ctx, tx, sq.Eq{"request_id": requestID})
			if rerr != nil {
				return fmt.Errorf("re-read after insert conflict for %s: %w", requestID, rerr)
			}
			if winner == nil {
				return fmt.Errorf("insert for %s was skipped by ON CONFLICT but no row is present", requestID)
			}
			result = *winner
			created = false
			return r.linkAndAudit(ctx, tx, requestID, winner.UIN, customerID, agentCode, employeeID)
		}

		reg, err := lockActiveUIN(ctx, tx, sq.Eq{"request_id": requestID})
		if err != nil || reg == nil {
			return fmt.Errorf("re-read newly issued uin for %s: %w", requestID, err)
		}
		result = *reg
		created = true
		return r.linkAndAudit(ctx, tx, requestID, reg.UIN, customerID, agentCode, employeeID)
	})

	if err != nil {
		var dup *ErrDuplicateCID
		if errors.As(err, &dup) {
			return nil, false, dup
		}
		var exists *ErrUINExistsForPANTAN
		if errors.As(err, &exists) {
			return nil, false, exists
		}
		log.Error(ctx, "Form121.IssueUIN [%s]: %v", requestID, err)
		return nil, false, err
	}
	return &result, created, nil
}

// panBelongsToAnotherCustomer reports whether pan already has an active UIN in
// taxYear issued against a customer_id other than customerID — the
// duplicate-CID signal. Advisory since 037: it sets
// uin_registry.cid_mismatch_flag rather than aborting issuance.
func panBelongsToAnotherCustomer(ctx context.Context, tx pgx.Tx, pan, taxYear string, customerID int64) (bool, error) {
	var exists bool
	err := tx.QueryRow(ctx,
		`SELECT EXISTS (
		     SELECT 1 FROM customer_core.uin_registry
		      WHERE pan_number = $1 AND tax_year = $2
		        AND is_active = TRUE AND customer_id <> $3
		 )`,
		pan, taxYear, customerID,
	).Scan(&exists)
	if err != nil {
		return false, err
	}
	return exists, nil
}

// linkAndAudit sets form_121_declaration.uin + submitted_at and writes the
// audit_log entry, inside the caller's (IssueUIN) transaction.
//
// IDEMPOTENT. IssueUIN reaches this from three paths — first issuance, the
// already-issued retry, and the lost-race branch — and Temporal will retry the
// activity freely. Without the `uin IS NULL` guard a retry would rewrite
// submitted_at to the retry's timestamp (losing the real submission time) and
// append a second UIN_ISSUED audit row for the same UIN. The UPDATE therefore
// only fires on the transition, and the audit row is written only when the
// UPDATE actually changed something.
func (r *Form121Repository) linkAndAudit(ctx context.Context, tx pgx.Tx, requestID, uin string, customerID *int64, agentCode *string, employeeID *int64) error {
	linkSQL, linkArgs, err := dblib.Psql.Update("customer_core.form_121_declaration").
		Set("uin", uin).
		Set("submitted_at", sq.Expr("NOW()")).
		Where(sq.And{
			sq.Eq{"request_id": requestID},
			sq.Eq{"deleted_at": nil},
			// Only link once. A row already carrying a UIN is left untouched —
			// §6.4: once set, the UIN never changes for a declaration.
			sq.Eq{"uin": nil},
		}).
		ToSql()
	if err != nil {
		return fmt.Errorf("build form_121_declaration link: %w", err)
	}
	tag, err := tx.Exec(ctx, linkSQL, linkArgs...)
	if err != nil {
		return fmt.Errorf("exec form_121_declaration link: %w", err)
	}
	if tag.RowsAffected() == 0 {
		// Already linked by an earlier attempt — nothing to do, and no second
		// audit row.
		return nil
	}

	var performedBy int64
	if customerID != nil && *customerID > 0 {
		performedBy = *customerID
	} else if employeeID != nil && *employeeID > 0 {
		performedBy = *employeeID
	} else if agentCode != nil && *agentCode != "" {
		if pb, err := strconv.ParseInt(*agentCode, 10, 64); err == nil {
			performedBy = pb
		}
	}

	auditSQL, auditArgs, err := dblib.Psql.Insert("customer_core.audit_log").
		Columns("audit_id", "request_id", "action_type", "new_value", "performed_by").
		Values(newUUID(), requestID, "UIN_ISSUED", fmt.Sprintf(`{"uin":"%s"}`, uin), performedBy).
		ToSql()
	if err != nil {
		return fmt.Errorf("build audit_log insert: %w", err)
	}
	if _, err := tx.Exec(ctx, auditSQL, auditArgs...); err != nil {
		return fmt.Errorf("exec audit_log insert: %w", err)
	}
	return nil
}
