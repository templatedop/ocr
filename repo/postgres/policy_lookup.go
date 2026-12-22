package postgres

import (
	"context"
	"customer-service/core/domain"
	"customer-service/core/dto"
	"fmt"
	"strings"

	sq "github.com/Masterminds/squirrel"
	"github.com/jackc/pgx/v5"
	config "gitlab.cept.gov.in/it-2.0-common/api-config"
	dblib "gitlab.cept.gov.in/it-2.0-common/n-api-db"
)

// PolicyLookupRepository implements port.PolicyLookupRepository.
type PolicyLookupRepository struct {
	db  *dblib.DB
	cfg *config.Config
}

// NewPolicyLookupRepository creates a new PolicyLookupRepository.
func NewPolicyLookupRepository(db *dblib.DB, cfg *config.Config) *PolicyLookupRepository {
	return &PolicyLookupRepository{
		db:  db,
		cfg: cfg,
	}
}

// PolicyMappingInput is the input struct for batch upsert.
type PolicyMappingInput struct {
	PolicyNumber     string
	CustomerID       int64
	IsActive         bool
	ProductType      string
	ProductName      string
	SumAssured       float64
	Premium          float64
	PolicyStatus     string
	MaturityDate     string
	PaymentMode      string
	PaymentFrequency string
	AgentCode        *string
	ProductCategory  string
	CreatedBy        string
	UpdatedBy        string
}

// GetActivePoliciesByCustomerID returns all active policy numbers for a customer.
func (r *PolicyLookupRepository) GetActivePoliciesByCustomerID(
	ctx context.Context,
	customerID int64,
) ([]string, error) {
	query := `
		SELECT policy_number
		FROM customer_core.policy_customer_mapping
		WHERE customer_id = $1
		  AND is_active = true
		ORDER BY policy_number
	`
	rows, err := r.db.Query(ctx, query, customerID)
	if err != nil {
		return nil, fmt.Errorf("GetActivePoliciesByCustomerID: %w", err)
	}
	defer rows.Close()

	var policies []string
	for rows.Next() {
		var pn string
		if err := rows.Scan(&pn); err != nil {
			return nil, fmt.Errorf("GetActivePoliciesByCustomerID scan: %w", err)
		}
		policies = append(policies, pn)
	}
	return policies, rows.Err()
}

// GetPoliciesByCustomerID returns every policy number mapped to a customer,
// active or inactive. NotifyPolicyManagement uses it so an approved NFS change
// is signalled to the customer's inactive policies as well.
func (r *PolicyLookupRepository) GetPoliciesByCustomerID(
	ctx context.Context,
	customerID int64,
) ([]string, error) {
	query := `
		SELECT DISTINCT policy_number
		FROM customer_core.policy_customer_mapping
		WHERE customer_id = $1
		ORDER BY policy_number
	`
	rows, err := r.db.Query(ctx, query, customerID)
	if err != nil {
		return nil, fmt.Errorf("GetPoliciesByCustomerID: %w", err)
	}
	defer rows.Close()

	var policies []string
	for rows.Next() {
		var pn string
		if err := rows.Scan(&pn); err != nil {
			return nil, fmt.Errorf("GetPoliciesByCustomerID scan: %w", err)
		}
		policies = append(policies, pn)
	}
	return policies, rows.Err()
}

// UpsertPolicyCustomerMapping stores a single policy-customer mapping.
// Kept for port.PolicyLookupRepository interface compatibility.
// func (r *PolicyLookupRepository) UpsertPolicyCustomerMapping(
// 	ctx context.Context,
// 	policyNumber string,
// 	customerID int64,
// 	isActive bool,
// ) error {
// 	policyNumber = strings.TrimSpace(policyNumber)
// 	if policyNumber == "" {
// 		return fmt.Errorf("UpsertPolicyCustomerMapping: policy number is required")
// 	}
// 	if customerID <= 0 {
// 		return fmt.Errorf("UpsertPolicyCustomerMapping: valid customer id is required")
// 	}

// 	query := `
// 		INSERT INTO customer_core.policy_customer_mapping (
// 			policy_number, customer_id, is_active
// 		)
// 		VALUES ($1, $2, $3)
// 		ON CONFLICT (policy_number, customer_id)
// 		DO UPDATE SET is_active = EXCLUDED.is_active
// 	`

// 	if _, err := r.db.Exec(ctx, query, policyNumber, customerID, isActive); err != nil {
// 		return fmt.Errorf("UpsertPolicyCustomerMapping: %w", err)
// 	}
// 	return nil
// }

// ValidateCustomerExists checks if the customer_id exists and is ACTIVE in customer_master.
func (r *PolicyLookupRepository) ValidateCustomerExists(
	ctx context.Context,
	customerID int64,
) error {
	query := `
		SELECT customer_status
		FROM customer_core.customer_master
		WHERE customer_id = $1
		LIMIT 1
	`
	var status string
	err := r.db.QueryRow(ctx, query, customerID).Scan(&status)
	if err != nil {
		if err.Error() == "no rows in result set" {
			return fmt.Errorf("customer %d not found", customerID)
		}
		return fmt.Errorf("ValidateCustomerExists: %w", err)
	}
	if status != "ACTIVE" {
		return fmt.Errorf("customer %d is not active (status: %s)", customerID, status)
	}
	return nil
}

// BatchUpsertPolicyCustomerMapping upserts multiple policy-customer mappings in one TX.
// func (r *PolicyLookupRepository) BatchUpsertPolicyCustomerMapping(
// 	ctx context.Context,
// 	inputs []PolicyMappingInput,
// ) error {
// 	if len(inputs) == 0 {
// 		return nil
// 	}

// 	valueStrings := make([]string, 0, len(inputs))
// 	valueArgs := make([]interface{}, 0, len(inputs)*8)

// 	for i, inp := range inputs {
// 		base := i * 8
// 		valueStrings = append(valueStrings, fmt.Sprintf(
// 			"($%d, $%d, $%d, $%d, $%d, $%d, $%d, $%d)",
// 			base+1, base+2, base+3, base+4, base+5, base+6, base+7, base+8,
// 		))
// 		valueArgs = append(valueArgs,
// 			strings.TrimSpace(inp.PolicyNumber),
// 			inp.CustomerID,
// 			inp.IsActive,
// 			inp.ProductType,
// 			inp.ProductName,
// 			inp.SumAssured,
// 			inp.Premium,
// 			strings.ToUpper(strings.TrimSpace(inp.PolicyStatus)),
// 		)
// 	}

// 	query := fmt.Sprintf(`
// 		INSERT INTO customer_core.policy_customer_mapping (
// 			policy_number, customer_id, is_active,
// 			product_type, product_name, sum_assured, premium, policy_status
// 		)
// 		VALUES %s
// 		ON CONFLICT (policy_number)
// 		DO UPDATE SET
// 			customer_id   = EXCLUDED.customer_id,
// 			is_active     = EXCLUDED.is_active,
// 			product_type  = EXCLUDED.product_type,
// 			product_name  = EXCLUDED.product_name,
// 			sum_assured   = EXCLUDED.sum_assured,
// 			premium       = EXCLUDED.premium,
// 			policy_status = EXCLUDED.policy_status
// 	`, strings.Join(valueStrings, ","))

// 	if _, err := r.db.Exec(ctx, query, valueArgs...); err != nil {
// 		return fmt.Errorf("BatchUpsertPolicyCustomerMapping: %w", err)
// 	}
// 	return nil
// }

// closedPolicyValues are the Policy Management signals, and the equivalent
// policy statuses, that end a policy. Any of them stores the mapping as
// policy_status = 'CLOSED' with is_active = false.
var closedPolicyValues = map[string]bool{
	"CLOSED":               true,
	"SURRENDERED":          true,
	"MATURED":              true,
	"TERMINATED_SURRENDER": true,
	"DEATH_CLAIM_SETTLED":  true,
	"FLC_CANCELLED":        true,
	"DEATH_CLAIM_REJECTED": true,
	"TERMINATED_RECISSION": true,
}

// isClosingSignal reports whether a signal (or policy status) ends the policy.
func isClosingSignal(v string) bool {
	return closedPolicyValues[strings.ToUpper(strings.TrimSpace(v))]
}

// mappingPolicyStatus is the only value ever written to
// policy_customer_mapping.policy_status: CLOSED when the signal or the status
// Policy Management sent ends the policy, ACTIVE for everything else (ISSUED,
// LAPSED, PAID_UP, an empty status, ...). The table tracks only whether the
// mapping is live; the detailed lifecycle status is read from Policy
// Management.
func mappingPolicyStatus(policyStatus, signal string) string {
	if isClosingSignal(signal) || isClosingSignal(policyStatus) {
		return "CLOSED"
	}
	return "ACTIVE"
}

func (r *PolicyLookupRepository) UpsertPolicyCustomerMapping(
	ctx context.Context,
	input PolicyMappingInput,
) error {

	// ISSUED -> active, persisted as ACTIVE.
	if strings.EqualFold(strings.TrimSpace(input.PolicyStatus), "ISSUED") {
		input.IsActive = true
	}
	status := mappingPolicyStatus(input.PolicyStatus, "")
	if status == "CLOSED" {
		input.IsActive = false
	}

	// A mapping that is already CLOSED stays CLOSED (and inactive): a later
	// upsert carrying no or a non-closing status must not reopen it.
	query := `
		INSERT INTO customer_core.policy_customer_mapping AS pcm (
			policy_number,
			customer_id,
			is_active,
			product_type,
			product_name,
			sum_assured,
			premium,
			policy_status,
			maturity_date,
			payment_mode,
			payment_frequency,
			product_category,
			created_by,
			updated_by
		)
		VALUES (
			$1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14
		)
		ON CONFLICT (policy_number)
		DO UPDATE SET
			customer_id   = EXCLUDED.customer_id,
			is_active     = CASE WHEN pcm.policy_status = 'CLOSED' THEN false ELSE EXCLUDED.is_active END,
			product_type  = EXCLUDED.product_type,
			product_name  = EXCLUDED.product_name,
			sum_assured   = EXCLUDED.sum_assured,
			premium       = EXCLUDED.premium,
			policy_status = CASE WHEN pcm.policy_status = 'CLOSED' THEN 'CLOSED' ELSE EXCLUDED.policy_status END,
			updated_at    = NOW(),
			maturity_date= EXCLUDED.maturity_date,
			payment_mode= EXCLUDED.payment_mode,
			payment_frequency= EXCLUDED.payment_frequency,
			product_category= EXCLUDED.product_category,
			created_by= EXCLUDED.created_by,
			updated_by= EXCLUDED.updated_by
	`

	_, err := r.db.Exec(
		ctx,
		query,
		strings.TrimSpace(input.PolicyNumber),
		input.CustomerID,
		input.IsActive,
		input.ProductType,
		input.ProductName,
		input.SumAssured,
		input.Premium,
		status,
		input.MaturityDate,
		input.PaymentMode,
		input.PaymentFrequency,
		input.ProductCategory,
		input.CreatedBy,
		input.UpdatedBy,
	)

	if err != nil {
		return fmt.Errorf("UpsertPolicyCustomerMapping: %w", err)
	}

	return nil
}

// GetPolicyCustomerMapping returns active policy mappings for a customer.
func (r *PolicyLookupRepository) GetPolicyCustomerMapping(ctx context.Context, customerID int64,
) ([]domain.PolicyMapping, error) {
	return r.getPolicyCustomerMapping(ctx, customerID, true)
}

// GetAllPolicyCustomerMapping returns all policy mappings (active and inactive) for a customer.
func (r *PolicyLookupRepository) GetAllPolicyCustomerMapping(ctx context.Context, customerID int64,
) ([]domain.PolicyMapping, error) {
	return r.getPolicyCustomerMapping(ctx, customerID, false)
}

func (r *PolicyLookupRepository) getPolicyCustomerMapping(ctx context.Context, customerID int64, activeOnly bool,
) ([]domain.PolicyMapping, error) {
	timeout := r.cfg.GetDuration("db.QueryTimeoutLow")
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	where := sq.Eq{"customer_id": customerID}
	if activeOnly {
		where["is_active"] = true
	}

	query := dblib.Psql.
		Select(
			"customer_id,policy_number,is_active,created_at,product_type",
			"product_name,sum_assured,premium,policy_status",
			"maturity_date,old_customer_id,payment_mode,payment_frequency,agent_code,product_category",
			"created_by,updated_by,last_signal_received",
		).
		From("customer_core.policy_customer_mapping").
		Where(where)

	if !activeOnly {
		query = query.OrderBy("is_active DESC, policy_number ASC")
	}

	row, err := dblib.SelectRows(ctx, r.db, query, pgx.RowToStructByName[domain.PolicyMapping])
	if err != nil {
		return nil, err
	}
	return row, nil
}

func (r *PolicyLookupRepository) GetCustomerByPolicyNumber(
	ctx context.Context,
	policyNumber string,
) (*domain.PolicyCustomerLookup, error) {
	timeout := r.cfg.GetDuration("db.QueryTimeoutLow")
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	query := dblib.Psql.
		Select("policy_number", "customer_id", "is_active",
			"product_type", "product_name", "sum_assured", "premium", "policy_status", "product_category").
		From("customer_core.policy_customer_mapping").
		Where(sq.Eq{"policy_number": strings.TrimSpace(policyNumber)})

	row, err := dblib.SelectOne(ctx, r.db, query, pgx.RowToStructByName[domain.PolicyCustomerLookup])
	if err != nil {
		return nil, err
	}
	return &row, nil
}

func (r *PolicyLookupRepository) GetPolicyCustomerMappingByPolicyNumber(
	ctx context.Context,
	policyNumber string,
) (*domain.PolicyMapping, error) {
	timeout := r.cfg.GetDuration("db.QueryTimeoutLow")
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	query := dblib.Psql.
		Select(
			"customer_id,policy_number,is_active,created_at,product_type",
			"product_name,sum_assured,premium,policy_status",
			"maturity_date,old_customer_id,payment_mode,payment_frequency,agent_code,product_category",
			"created_by,updated_by,last_signal_received",
		).
		From("customer_core.policy_customer_mapping").
		Where(sq.Eq{"policy_number": strings.TrimSpace(policyNumber)})

	row, err := dblib.SelectOne(ctx, r.db, query, pgx.RowToStructByName[domain.PolicyMapping])
	if err != nil {
		return nil, err
	}
	return &row, nil
}

func (r *PolicyLookupRepository) InsertPolicyCustomerMapping(
	ctx context.Context,
	input dto.PolicyOut,
	signal string,
) error {
	if strings.EqualFold(strings.TrimSpace(input.PolicyStatus), "ISSUED") {
		input.IsActive = true
	}

	// Only ACTIVE or CLOSED is stored; a closing signal also deactivates the
	// mapping.
	status := mappingPolicyStatus(input.PolicyStatus, signal)
	if status == "CLOSED" {
		input.IsActive = false
	}

	insertQuery := `
		INSERT INTO customer_core.policy_customer_mapping (
			policy_number,
			customer_id,
			is_active,
			product_type,
			product_name,
			sum_assured,
			premium,
			policy_status,
			maturity_date,
			old_customer_id,
			payment_mode,
			payment_frequency,
			product_category,
			created_by,
			updated_by,
			last_signal_received
		)
		VALUES (
			$1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15, $16
		)
	`

	var oldCustID interface{}
	if input.OldCustomerID != 0 {
		oldCustID = input.OldCustomerID
	}

	_, err := r.db.Pool.Exec(
		ctx,
		insertQuery,
		strings.TrimSpace(input.PolicyNumber),
		input.CustomerID,
		input.IsActive,
		input.ProductType,
		input.ProductName,
		input.SumAssured,
		input.Premium,
		status,
		input.MaturityDate,
		oldCustID,
		input.PaymentMode,
		input.PaymentFrequency,
		input.ProductCategory,
		input.CreatedBy,
		input.UpdatedBy,
		strings.ToUpper(signal),
	)

	if err != nil {
		return fmt.Errorf("insert policy mapping: %w", err)
	}

	return nil
}

func (r *PolicyLookupRepository) UpdatePolicyMapping(
	ctx context.Context,
	input dto.PolicyOut,
	signal string,
) error {

	ctx, cancel := context.WithTimeout(
		ctx,
		r.cfg.GetDuration("db.QueryTimeoutMed"),
	)
	defer cancel()

	// Check if policy exists
	var count int
	checkQuery := `SELECT count(1) FROM customer_core.policy_customer_mapping WHERE policy_number = $1`
	err := r.db.Pool.QueryRow(ctx, checkQuery, input.PolicyNumber).Scan(&count)
	if err != nil {
		return fmt.Errorf("check policy mapping exists: %w", err)
	}

	if count == 0 {
		// Policy doesn't exist, insert it
		return r.InsertPolicyCustomerMapping(ctx, input, signal)
	} else {
		// Policy exists, update based on signal
		query := sq.Update("customer_core.policy_customer_mapping")

		switch strings.ToUpper(signal) {

		case "REDUCED_PAID_UP":
			query = query.
				Set("sum_assured", input.SumAssured)

		case "COMMUTATION":
			query = query.
				Set("sum_assured", input.SumAssured).
				Set("premium", input.Premium)

		case "CONVERTED":
			query = query.
				Set("sum_assured", input.SumAssured).
				Set("premium", input.Premium).
				Set("maturity_date", input.MaturityDate)

		case "NFS-OTHERS":
			query = query.
				Set("premium", input.Premium).
				Set("payment_frequency", input.PaymentFrequency)

		case "SURRENDERED",
			"MATURED",
			"TERMINATED_SURRENDER",
			"DEATH_CLAIM_SETTLED",
			"FLC_CANCELLED",
			"DEATH_CLAIM_REJECTED",
			"TERMINATED_RECISSION":
			query = query.
				Set("policy_status", "CLOSED").
				Set("is_active", false)

		default:
			return fmt.Errorf("unsupported signal: %s", signal)
		}

		query = query.
			Set("last_signal_received", strings.ToUpper(signal)).
			Set("updated_at", sq.Expr("NOW()")).
			Set("updated_by", input.UpdatedBy).
			Where(sq.Eq{
				"customer_id":   input.CustomerID,
				"policy_number": input.PolicyNumber,
				"policy_status": "ACTIVE",
			}).
			PlaceholderFormat(sq.Dollar)

		sql, args, err := query.ToSql()
		if err != nil {
			return err
		}

		_, err = r.db.Pool.Exec(ctx, sql, args...)
		if err != nil {
			return fmt.Errorf("update policy mapping: %w", err)
		}
	}

	sig := strings.ToUpper(signal)
	if sig == "DEATH_CLAIM_SETTLED" || sig == "DEATH_CLAIM_REJECTED" {
		updateCustomerQuery := sq.Update("customer_core.customer_master").
			Set("customer_status", "INACTIVE").
			Set("updated_at", sq.Expr("NOW()")).
			Set("updated_by", input.UpdatedBy).
			Where(sq.Eq{"customer_id": input.CustomerID}).
			PlaceholderFormat(sq.Dollar)

		cSql, cArgs, cErr := updateCustomerQuery.ToSql()
		if cErr != nil {
			return fmt.Errorf("build update customer query: %w", cErr)
		}

		_, cErr = r.db.Pool.Exec(ctx, cSql, cArgs...)
		if cErr != nil {
			return fmt.Errorf("update customer master: %w", cErr)
		}
	}

	return nil
}

// MarkKeycloakRegistered flags the customer as registered in Keycloak.
func (r *PolicyLookupRepository) MarkKeycloakRegistered(ctx context.Context, customerID int64) error {
	const query = `
		UPDATE customer_core.customer_master
		   SET is_keycloak_registered = TRUE, registered_at = COALESCE(registered_at, NOW()), updated_at = NOW()
		 WHERE customer_id = $1
	`
	_, err := r.db.Exec(ctx, query, customerID)
	return err
}

// MarkContactRegistered flags the customer's contact rows used for the portal
// registration: the EMAIL row matching the e-mail the login was created for and
// the MOBILE row matching the mobile the OTP was sent to (compared on the last
// 10 digits). The flag is cleared on the customer's other EMAIL/MOBILE rows so
// it always points at the contacts currently registered.
func (r *PolicyLookupRepository) MarkContactRegistered(ctx context.Context, customerID int64, email, mobile string) error {
	const query = `
		UPDATE customer_core.customer_contact
		   SET is_customer_registered = (
		           (contact_type = 'EMAIL'  AND LOWER(TRIM(contact_value)) = LOWER($2))
		        OR (contact_type = 'MOBILE' AND $3 <> ''
		            AND RIGHT(REGEXP_REPLACE(contact_value, '\D', '', 'g'), 10)
		              = RIGHT(REGEXP_REPLACE($3, '\D', '', 'g'), 10))
		       )
		 WHERE customer_id = $1
		   AND contact_type IN ('EMAIL', 'MOBILE')
		   AND is_customer_registered IS DISTINCT FROM (
		           (contact_type = 'EMAIL'  AND LOWER(TRIM(contact_value)) = LOWER($2))
		        OR (contact_type = 'MOBILE' AND $3 <> ''
		            AND RIGHT(REGEXP_REPLACE(contact_value, '\D', '', 'g'), 10)
		              = RIGHT(REGEXP_REPLACE($3, '\D', '', 'g'), 10))
		       )
	`
	_, err := r.db.Exec(ctx, query, customerID, strings.TrimSpace(email), strings.TrimSpace(mobile))
	return err
}

// MarkAddressRegistered flags every address row of the customer as registered
// on the portal.
func (r *PolicyLookupRepository) MarkAddressRegistered(ctx context.Context, customerID int64) error {
	const query = `
		UPDATE customer_core.customer_address
		   SET is_customer_registered = TRUE
		 WHERE customer_id = $1
		   AND is_customer_registered = FALSE
	`
	_, err := r.db.Exec(ctx, query, customerID)
	return err
}

// IsCustomerEmailRegistered reports whether the given email is one of the
// customer's EMAIL contacts in customer_core.customer_contact (case-insensitive).
// The entered address is checked against the table; the table's own values are
// never fetched and used as a delivery address.
func (r *PolicyLookupRepository) IsCustomerEmailRegistered(
	ctx context.Context,
	customerID int64,
	email string,
) (bool, error) {
	email = strings.TrimSpace(email)
	if email == "" {
		return false, nil
	}
	const query = `
		SELECT EXISTS (
			SELECT 1 FROM customer_core.customer_contact cc
			WHERE cc.customer_id = $1
			  AND cc.contact_type = 'EMAIL'
			  AND LOWER(TRIM(cc.contact_value)) = LOWER($2)
		)
	`
	var ok bool
	if err := r.db.QueryRow(ctx, query, customerID, email).Scan(&ok); err != nil {
		return false, err
	}
	return ok, nil
}

// VerifyCustomerDetails resolves the name and registered email of a customer
// for the portal-registration OTP step.
//
// It takes nothing but the customer id: policy number, DOB, mobile and email
// are matched upstream by beimspolicymgmt (POST /v1/common/policies/verify),
// and re-declaring them here only invited callers to believe this function
// re-checked them. A customer id with no row yields a placeholder result, not
// an error, so OTP delivery still works against the caller-supplied contact.
func (r *PolicyLookupRepository) VerifyCustomerDetails(
	ctx context.Context,
	customerID int64,
) (*dto.VerifyCustomerDetailsResult, error) {
	query := `
		SELECT cm.customer_id, COALESCE(cm.first_name, ''), COALESCE(cm.last_name, ''), 
			COALESCE((SELECT contact_value FROM customer_core.customer_contact cc WHERE cc.customer_id = cm.customer_id AND cc.contact_type = 'EMAIL' LIMIT 1), '') as customer_email
		FROM customer_core.customer_master cm
		WHERE cm.customer_id = $1
	`
	var res dto.VerifyCustomerDetailsResult
	var firstName string
	var lastName string
	var email string

	err := r.db.QueryRow(ctx, query, customerID).Scan(
		&res.CustomerID,
		&firstName,
		&lastName,
		&email,
	)
	if err != nil {
		res.CustomerID = customerID
		res.CustomerName = fmt.Sprintf("Customer %d", customerID)
		return &res, nil
	}

	res.CustomerName = strings.TrimSpace(firstName + " " + lastName)
	if res.CustomerName == "" {
		res.CustomerName = fmt.Sprintf("Customer %d", customerID)
	}
	res.CustomerEmail = email

	return &res, nil
}
