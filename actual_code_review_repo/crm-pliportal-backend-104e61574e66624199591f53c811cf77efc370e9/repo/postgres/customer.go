package postgres

import (
	"context"
	"customer-service/core/workflowdto"
	"customer-service/utils"
	"fmt"
	"strconv"
	"strings"
	"time"

	sq "github.com/Masterminds/squirrel"
	"github.com/jackc/pgx/v5"
	config "gitlab.cept.gov.in/it-2.0-common/api-config"
	dblib "gitlab.cept.gov.in/it-2.0-common/n-api-db"
)

type CustomerCPCRepository struct {
	db  *dblib.DB
	cfg *config.Config
}

func NewCustomerCPCRepository(db *dblib.DB, cfg *config.Config) *CustomerCPCRepository {
	return &CustomerCPCRepository{db: db, cfg: cfg}
}

const customerMasterTable = "customer_core.customer_master"

// ═════════════════════════════════════════════════════════════════
// CreateMaster — inserts a row in customer_master and returns customer_id
// ═════════════════════════════════════════════════════════════════

func (r *CustomerCPCRepository) CreateMaster(
	ctx context.Context,
	input workflowdto.CustomerCreateInput,
) (int64, error) {

	ctx, cancel := context.WithTimeout(ctx, r.cfg.GetDuration("db.QueryTimeoutMed"))
	defer cancel()

	dob, err := time.Parse("2006-01-02", input.Identity.DOB)
	if err != nil {
		return 0, fmt.Errorf("parse dob: %w", err)
	}

	query := sq.Insert(customerMasterTable).
		Columns(
			"idempotency_key", "product_type",
			"first_name", "middle_name", "last_name",
			"date_of_birth", "gender", "nationality",
			"marital_status", "salutation",
			"father_name", "husband_name",
			"is_insured_proposer_same",
			"eia_id", "ckyc_number", "gcif_id",
			"customer_status",
		).
		Values(
			input.IdempotencyKey, input.ProductType,
			input.Identity.FirstName,
			dblib.NullString(input.Identity.MiddleName),
			dblib.NullString(input.Identity.LastName),
			dob, input.Identity.Gender,
			defaultStr(input.Identity.Nationality, "INDIAN"),
			dblib.NullString(input.Identity.MaritalStatus),
			dblib.NullString(input.Identity.Salutation),
			dblib.NullString(input.Identity.FatherName),
			dblib.NullString(input.Identity.HusbandName),
			input.Identity.IsInsuredProposerSame,
			dblib.NullString(input.Identity.EIAID),
			dblib.NullString(input.Identity.CKYCNumber),
			dblib.NullString(input.Identity.GCIFId),
			"ACTIVE",
		).
		Suffix("RETURNING customer_id").
		PlaceholderFormat(sq.Dollar)

	sql, args, err := query.ToSql()
	if err != nil {
		return 0, err
	}

	var customerID int64
	if err := r.db.Pool.QueryRow(ctx, sql, args...).Scan(&customerID); err != nil {
		return 0, fmt.Errorf("insert master: %w", err)
	}
	return customerID, nil
}

// ═════════════════════════════════════════════════════════════════
// CreateDetails — addresses, contacts, customer_number, identity (Aadhaar/PAN)
// ═════════════════════════════════════════════════════════════════

func (r *CustomerCPCRepository) CreateDetails(
	ctx context.Context,
	customerID int64,
	input workflowdto.CustomerCreateInput,
) error {

	ctx, cancel := context.WithTimeout(ctx, r.cfg.GetDuration("db.QueryTimeoutMed"))
	defer cancel()

	batch := &pgx.Batch{}

	// Addresses
	for _, addr := range input.Addresses {
		insertAddr := sq.Insert("customer_core.customer_address").
			Columns(
				"customer_id", "address_type",
				"address_line1", "address_line2",
				"village", "mandal",
				"city", "district", "state", "country", "pincode",
				"isactive", "version_id", "effective_from", "change_reason",
			).
			Values(
				customerID, addr.AddressType,
				addr.Line1, dblib.NullString(addr.Line2),
				dblib.NullString(addr.Village),
				dblib.NullString(addr.Mandal),
				addr.City, addr.District, addr.State,
				defaultStr(addr.Country, "INDIA"),
				addr.PinCode,
				true, 1, time.Now(),
				dblib.NullString(addr.ChangeReason),
			).
			PlaceholderFormat(sq.Dollar)
		dblib.QueueExecRow(batch, insertAddr)
	}

	// Contacts
	for _, contact := range input.Contacts {
		insertContact := sq.Insert("customer_core.customer_contact").
			Columns("customer_id", "contact_type", "contact_value", "is_primary").
			Values(customerID, contact.ContactType, contact.ContactValue, contact.IsPrimary).
			PlaceholderFormat(sq.Dollar)
		dblib.QueueExecRow(batch, insertContact)
	}

	// Customer number = "C" + customer_id
	updateCustNumb := sq.Update(customerMasterTable).
		Set("customer_number", "C"+strconv.FormatInt(customerID, 10)).
		Where(sq.Eq{"customer_id": customerID}).
		PlaceholderFormat(sq.Dollar)
	dblib.QueueExecRow(batch, updateCustNumb)

	// Identity (Aadhaar/PAN)
	if input.Documents != nil {
		doc := input.Documents
		var aadhaarHash, panHash *string
		var aadhaarMasked, panMasked *string

		if doc.AadhaarHash != "" {
			if len(doc.AadhaarHash) == 64 {
				aadhaarHash = &doc.AadhaarHash
			} else {
				clean := strings.ReplaceAll(strings.ReplaceAll(strings.TrimSpace(doc.AadhaarHash), "-", ""), " ", "")
				h := utils.HashValue(clean)
				aadhaarHash = &h
				if doc.Aadhaar == "" && IsValidAadhaarValue(clean) && doc.AadhaarMasked == "" {
					m := maskAadhaar(clean)
					aadhaarMasked = &m
				}
			}
		}
		if doc.AadhaarMasked != "" {
			aadhaarMasked = &doc.AadhaarMasked
		}
		if doc.Aadhaar != "" {
			clean := strings.ReplaceAll(strings.ReplaceAll(strings.TrimSpace(doc.Aadhaar), "-", ""), " ", "")
			h := utils.HashValue(clean)
			aadhaarHash = &h
			m := maskAadhaar(clean)
			aadhaarMasked = &m
		}
		if doc.PANHash != "" {
			if len(doc.PANHash) == 64 {
				panHash = &doc.PANHash
			} else {
				cleanPAN := strings.ToUpper(strings.TrimSpace(doc.PANHash))
				h := utils.HashValue(cleanPAN)
				panHash = &h
				if doc.PAN == "" && IsValidPANValue(cleanPAN) && doc.PANNumber == "" {
					m := maskPAN(cleanPAN)
					panMasked = &m
				}
			}
		}
		if doc.PANNumber != "" {
			panMasked = &doc.PANNumber
		}
		if doc.PAN != "" {
			cleanPAN := strings.ToUpper(strings.TrimSpace(doc.PAN))
			h := utils.HashValue(cleanPAN)
			panHash = &h
			m := maskPAN(cleanPAN)
			panMasked = &m
		}

		if aadhaarHash != nil || panHash != nil {
			insertIdentity := sq.Insert("customer_core.customer_identity").
				Columns(
					"customer_id",
					"aadhaar_hash", "aadhaar_masked",
					"pan_hash", "pan_masked",
				).
				Values(
					customerID,
					aadhaarHash, aadhaarMasked,
					panHash, panMasked,
				).
				PlaceholderFormat(sq.Dollar)
			dblib.QueueExecRow(batch, insertIdentity)
		}
	}

	br := r.db.SendBatch(ctx, batch)
	defer br.Close()

	for i := 0; i < batch.Len(); i++ {
		if _, err := br.Exec(); err != nil {
			return fmt.Errorf("batch exec %d: %w", i, err)
		}
	}
	return nil
}

// ═════════════════════════════════════════════════════════════════
// DeleteMasterByID — compensation for failed details insert
// ═════════════════════════════════════════════════════════════════

func (r *CustomerCPCRepository) DeleteMasterByID(ctx context.Context, customerID int64) error {
	ctx, cancel := context.WithTimeout(ctx, r.cfg.GetDuration("db.QueryTimeoutMed"))
	defer cancel()

	tag, err := r.db.Pool.Exec(ctx, `DELETE FROM customer_core.customer_master WHERE customer_id = $1`, customerID)
	if err != nil {
		return fmt.Errorf("delete master: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return fmt.Errorf("no customer found with id %d", customerID)
	}
	return nil
}

// ═════════════════════════════════════════════════════════════════
// FindDuplicates — search by aadhaar_hash, pan_hash, or name+DOB
// ═════════════════════════════════════════════════════════════════

func (r *CustomerCPCRepository) FindDuplicates(
	ctx context.Context,
	input workflowdto.DedupInput,
) (workflowdto.DedupOutput, error) {

	ctx, cancel := context.WithTimeout(ctx, r.cfg.GetDuration("db.QueryTimeoutLow"))
	defer cancel()

	// Compute hashes if raw values provided but hashes not, or auto-hash if plain value passed in hash field
	aadhaarHash := input.AadhaarHash
	rawAadhaar := strings.TrimSpace(input.Aadhaar)
	if aadhaarHash != "" {
		if len(aadhaarHash) != 64 {
			clean := strings.ReplaceAll(strings.ReplaceAll(strings.TrimSpace(aadhaarHash), "-", ""), " ", "")
			if rawAadhaar == "" {
				rawAadhaar = clean
			}
			aadhaarHash = utils.HashValue(clean)
		}
	} else if rawAadhaar != "" {
		clean := strings.ReplaceAll(strings.ReplaceAll(rawAadhaar, "-", ""), " ", "")
		aadhaarHash = utils.HashValue(clean)
	}

	panHash := input.PANHash
	rawPAN := strings.ToUpper(strings.TrimSpace(input.PAN))
	if panHash != "" {
		if len(panHash) != 64 {
			clean := strings.ToUpper(strings.TrimSpace(panHash))
			if rawPAN == "" {
				rawPAN = clean
			}
			panHash = utils.HashValue(clean)
		}
	} else if rawPAN != "" {
		panHash = utils.HashValue(rawPAN)
	}

	if aadhaarHash == "" && panHash == "" && rawAadhaar == "" && rawPAN == "" {
		// No identity hashes — skip dedup
		return workflowdto.DedupOutput{MatchesFound: 0}, nil
	}

	query := `
		SELECT
			cm.customer_id,
			COALESCE(cm.customer_number, '') AS customer_number,
			cm.first_name,
			COALESCE(cm.last_name, '') AS last_name,
			cm.date_of_birth,
			CASE WHEN ci.aadhaar_hash IS NOT NULL AND (ci.aadhaar_hash = $1 OR ($3 <> '' AND ci.aadhaar_hash = $3)) THEN 'aadhaar' END AS aadhaar_match,
			CASE WHEN ci.pan_hash     IS NOT NULL AND (ci.pan_hash     = $2 OR ($4 <> '' AND ci.pan_hash = $4)) THEN 'pan'     END AS pan_match
		FROM customer_core.customer_master cm
		JOIN customer_core.customer_identity ci ON ci.customer_id = cm.customer_id
		WHERE ($1 <> '' AND ci.aadhaar_hash = $1)
		   OR ($3 <> '' AND ci.aadhaar_hash = $3)
		   OR ($2 <> '' AND ci.pan_hash     = $2)
		   OR ($4 <> '' AND ci.pan_hash     = $4)
		LIMIT 50
	`

	rows, err := r.db.Pool.Query(ctx, query, aadhaarHash, panHash, rawAadhaar, rawPAN)
	if err != nil {
		return workflowdto.DedupOutput{}, fmt.Errorf("dedup query: %w", err)
	}
	defer rows.Close()

	var matches []workflowdto.DedupMatch
	for rows.Next() {
		var (
			m            workflowdto.DedupMatch
			dob          time.Time
			aadhaarMatch *string
			panMatch     *string
		)
		if err := rows.Scan(
			&m.CustomerID, &m.CustomerNumber, &m.FirstName, &m.LastName,
			&dob, &aadhaarMatch, &panMatch,
		); err != nil {
			return workflowdto.DedupOutput{}, err
		}
		m.DOB = dob.Format("2006-01-02")
		if aadhaarMatch != nil {
			m.MatchedFields = append(m.MatchedFields, *aadhaarMatch)
		}
		if panMatch != nil {
			m.MatchedFields = append(m.MatchedFields, *panMatch)
		}
		matches = append(matches, m)
	}

	return workflowdto.DedupOutput{
		MatchesFound: len(matches),
		Matches:      matches,
	}, nil
}

// normalize — used by squirrel building
var _ = strings.ToUpper // keep import
