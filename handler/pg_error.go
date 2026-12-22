// Postgres error translation for the handler package.
//
// WHY THIS EXISTS.
//
// n-api-errors maps an unhandled *pgconn.PgError onto the SQLSTATE CLASS name
// and nothing else, so every distinct database failure reaches the client as
// one of a handful of useless strings:
//
//	class 22 (data exception)            -> 422 {"message":"Data Exception"}
//	class 23 (integrity constraint viol) -> 409 {"message":"Duplicate Record"}
//
// "Duplicate Record" is emitted for foreign-key and CHECK violations that have
// nothing to do with duplication, and "Data Exception" is emitted for a value
// that simply failed to cast. Both are unactionable: the caller cannot tell
// which field was wrong, and the on-call engineer has to read pod logs to find
// out. Worse, these are client-input errors being reported as if they were
// server faults.
//
// TranslatePGError converts the PgError into an *apierrors.AppError that names
// the offending field and says what the rule is, BEFORE the generic mapper
// ever sees it. Anything it does not recognise is returned unchanged, so the
// existing behaviour remains the fallback.
//
// The right long-term fix is to reject these values in validation (see
// validateForm121Fields / parsePriorITRs in request.go) so the database is
// never asked to store them. This is the safety net for the cases validation
// misses.

package handler

import (
	"errors"
	"fmt"
	"strings"

	"github.com/jackc/pgx/v5/pgconn"

	apierrors "gitlab.cept.gov.in/it-2.0-common/n-api-errors"
)

// constraintMessages maps a database constraint name to the client-facing
// explanation of the rule it enforces. Keyed on constraint name because that
// is the only stable identifier PgError carries for CHECK/UNIQUE/FK failures.
//
// Keep this in step with migrations 018, 035 and 037.
var constraintMessages = map[string]string{
	// --- migration 035: form_121_declaration -----------------------------
	"chk_form121_pan_format":  "pan_number must be 5 letters, 4 digits, 1 letter (e.g. ABCDE1234F)",
	"chk_form121_tan_format":  "tan must be 4 letters, 5 digits, 1 letter (e.g. ABCD12345E)",
	"uk_form121_declaration_request": "a Form 121 declaration already exists for this request",

	// --- migrations 040 / 052: form_121_declaration declarant -------------
	"chk_form_121_declarant_type":  "declarant_type must be POLICY_HOLDER, AGENT or EMPLOYEE",
	"chk_form_121_declarant_owner": "customer_id is required for POLICY_HOLDER, agent_code for AGENT and employee_id for EMPLOYEE",

	// --- migration 037: form_121_declaration -----------------------------
	"chk_form121_declarant_status":   "declarant_status must be INDIVIDUAL_RESIDENT or OTHER (Part A field 4, Note 3)",
	"chk_form121_residential_status": "residential_status must be RESIDENT, NON_RESIDENT or RESIDENT_NOT_ORDINARILY_RESIDENT (Part A field 5, Note 4)",
	"chk_form121_status_residency_coherent": "declarant_status INDIVIDUAL_RESIDENT requires residential_status RESIDENT (Note 3 / Note 4)",
	"chk_form121_nature_of_income":          "nature_of_income must be one of the seven heads A-G (Part A field 9, Note 5)",
	"chk_form121_pin_code":                  "addr_pin_code must be exactly 6 digits for an Indian address (Note 2)",
	"chk_form121_prior_form_counts":         "prior_form121_count and prior_form121_amount must both be zero or both be non-zero (Part A fields 11(a)/11(b), Note 6)",
	"chk_form121_declaration_signed":        "declaration_date is required when the declaration is accepted (Note 12)",
	"chk_form121_verified_by_pan":           "verified_by_pan must be 5 letters, 4 digits, 1 letter (e.g. ABCDE1234F)",

	// --- migration 037: form_121_prior_itr -------------------------------
	"chk_prior_itr_sl_no":    "prior_itrs[].sl_no must be 1 or 2 (Part A field 14)",
	"chk_prior_itr_tax_year": "prior_itrs[].tax_year must be 6 digits, e.g. \"202526\"",
	"chk_prior_itr_ack":      "prior_itrs[].acknowledgment_number must be exactly 15 digits",
	"chk_prior_itr_income":   "prior_itrs[].returned_income cannot be negative",
	"uk_prior_itr_decl_slno": "prior_itrs contains two entries with the same sl_no",
	"fk_prior_itr_declaration": "prior ITR rows reference a declaration that does not exist",

	// --- migration 018: service_request ----------------------------------
	// Not a client error. The ticket sequence in customer_core.ticket_sequence
	// has fallen behind the ticket numbers already in service_request — the
	// usual cause is a restore or seed that repopulated service_request
	// without resetting the sequence row. Reported as 500 because retrying the
	// same request will keep failing until an operator resyncs the sequence.
	"uk_ticket_number": "ticket number collision: customer_core.ticket_sequence is out of sync with customer_core.service_request for today",

	"fk_form121_declaration_request": "the declaration references a service request that does not exist",
}

// nonClientConstraints are constraint names whose violation indicates a server
// or data-state problem rather than bad input, so they must not be reported as
// 4xx. See uk_ticket_number above.
var nonClientConstraints = map[string]bool{
	"uk_ticket_number": true,
}

// TranslatePGError converts a Postgres error into an *apierrors.AppError with
// a message that names the field and the rule. err is returned unchanged when
// it is not a *pgconn.PgError or when the SQLSTATE is not one this function
// knows how to explain.
//
// Call it at every repository boundary in the handler, e.g.
//
//	if err != nil {
//	    log.Error(ctx, "InitiateForm121: create failed: %v", err)
//	    return nil, TranslatePGError(err)
//	}
//
// so the log keeps the full driver error while the client gets the explanation.
func TranslatePGError(err error) error {
	var pgErr *pgconn.PgError
	if !errors.As(err, &pgErr) {
		return err
	}

	switch pgErr.Code {

	// ---- class 22 — data exception ------------------------------------
	// A value the database could not accept for the column's type. Always a
	// client error: the request carried the wrong kind of value.

	case "22P02": // invalid_text_representation
		// The common case here is a non-numeric string sent for a column that
		// migration 020 converted to bigint — uploaded_by, created_by,
		// performed_by. pgErr.Message reads
		//   invalid input syntax for type bigint: "khubmku@gmail.com"
		// which already names the type and the value, so pass it through with
		// the column context the driver omits.
		return &apierrors.AppError{
			Code:    422,
			Message: fmt.Sprintf("invalid value for a database field: %s%s", pgErr.Message, columnHint(pgErr)),
		}

	case "22001": // string_data_right_truncation
		return &apierrors.AppError{
			Code:    422,
			Message: fmt.Sprintf("a supplied value is too long for its field%s: %s", columnHint(pgErr), pgErr.Message),
		}

	case "22003": // numeric_value_out_of_range
		return &apierrors.AppError{
			Code:    422,
			Message: fmt.Sprintf("a supplied amount is out of the permitted range%s: %s", columnHint(pgErr), pgErr.Message),
		}

	case "22007", "22008": // invalid_datetime_format, datetime_field_overflow
		return &apierrors.AppError{
			Code:    422,
			Message: fmt.Sprintf("invalid date value%s: %s. Dates must be YYYY-MM-DD", columnHint(pgErr), pgErr.Message),
		}

	// ---- class 23 — integrity constraint violation ---------------------

	case "23502": // not_null_violation
		return &apierrors.AppError{
			Code:    422,
			Message: fmt.Sprintf("%s is required and was not supplied", fieldName(pgErr)),
		}

	case "23503": // foreign_key_violation — NOT a duplicate
		if msg, ok := constraintMessages[pgErr.ConstraintName]; ok {
			return &apierrors.AppError{Code: 422, Message: msg}
		}
		return &apierrors.AppError{
			Code: 422,
			Message: fmt.Sprintf(
				"a referenced record does not exist (constraint %s on %s)",
				pgErr.ConstraintName, relationName(pgErr)),
		}

	case "23505": // unique_violation — the only genuine "duplicate"
		if nonClientConstraints[pgErr.ConstraintName] {
			return &apierrors.AppError{
				Code:    500,
				Message: constraintMessages[pgErr.ConstraintName],
			}
		}
		if msg, ok := constraintMessages[pgErr.ConstraintName]; ok {
			return &apierrors.AppError{Code: 409, Message: msg}
		}
		return &apierrors.AppError{
			Code: 409,
			Message: fmt.Sprintf(
				"a record with the same key already exists (constraint %s on %s)",
				pgErr.ConstraintName, relationName(pgErr)),
		}

	case "23514": // check_violation — NOT a duplicate
		if msg, ok := constraintMessages[pgErr.ConstraintName]; ok {
			return &apierrors.AppError{Code: 422, Message: msg}
		}
		return &apierrors.AppError{
			Code: 422,
			Message: fmt.Sprintf(
				"a supplied value breaks a business rule (constraint %s on %s)",
				pgErr.ConstraintName, relationName(pgErr)),
		}

	// A row whose partition key falls outside every declared partition also
	// arrives as 23514, but with no constraint name — that is an operational
	// gap, not bad input.
	case "23P01": // exclusion_violation
		return &apierrors.AppError{
			Code:    409,
			Message: fmt.Sprintf("the record conflicts with an existing one (constraint %s)", pgErr.ConstraintName),
		}
	}

	return err
}

// fieldName returns the request-facing name of the column in the error,
// falling back to the column name itself.
func fieldName(pgErr *pgconn.PgError) string {
	if pgErr.ColumnName == "" {
		return "a required field"
	}
	return pgErr.ColumnName
}

// columnHint renders " (column <name>)" when the driver told us which column
// failed, and an empty string otherwise. 22P02 in particular usually does not
// populate ColumnName, which is precisely why the raw message is unhelpful.
func columnHint(pgErr *pgconn.PgError) string {
	if pgErr.ColumnName == "" {
		return ""
	}
	return fmt.Sprintf(" (column %s)", pgErr.ColumnName)
}

// relationName renders schema-qualified table name, or "the table" when the
// driver did not supply one.
func relationName(pgErr *pgconn.PgError) string {
	switch {
	case pgErr.SchemaName != "" && pgErr.TableName != "":
		return strings.Join([]string{pgErr.SchemaName, pgErr.TableName}, ".")
	case pgErr.TableName != "":
		return pgErr.TableName
	default:
		return "the table"
	}
}

// ecmsAppError maps an ECMS upload or token error to a clean AppError.
// When ECMS is unreachable, timed out, or connection refused, it returns a 503 Service Unavailable.
func ecmsAppError(err error) *apierrors.AppError {
	if err == nil {
		return nil
	}
	errStr := strings.ToLower(err.Error())
	if isUpstreamUnavailable(err) ||
		strings.Contains(errStr, "context canceled") ||
		strings.Contains(errStr, "timeout") ||
		strings.Contains(errStr, "deadline exceeded") ||
		strings.Contains(errStr, "connection refused") ||
		strings.Contains(errStr, "no such host") ||
		strings.Contains(errStr, "failed to get ecms token") {
		return &apierrors.AppError{
			Code:    503,
			Message: "ECMS document storage service is currently unavailable; please retry later",
		}
	}
	return &apierrors.AppError{
		Code:    400,
		Message: fmt.Sprintf("failed to upload documents to ECMS: %v", err),
	}
}
