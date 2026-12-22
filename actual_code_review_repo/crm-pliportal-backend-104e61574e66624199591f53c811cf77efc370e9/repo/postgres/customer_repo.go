package postgres

import (
	"context"
	"crypto/sha256"
	"customer-service/core/constants"
	"customer-service/core/domain"
	"customer-service/core/dto"
	"customer-service/utils"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"strconv"
	"strings"
	"time"

	sq "github.com/Masterminds/squirrel"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	config "gitlab.cept.gov.in/it-2.0-common/api-config"
	dblib "gitlab.cept.gov.in/it-2.0-common/n-api-db"
	"go.temporal.io/sdk/temporal"
)

type CustomerRepository struct {
	db  *dblib.DB
	cfg *config.Config
}

func NewCustomerRepository(db *dblib.DB, cfg *config.Config) *CustomerRepository {
	return &CustomerRepository{db: db, cfg: cfg}
}

// [BR-CUST-001] Create inserts customer data into multiple tables in single batch
// [FR-CUST-003] Validates required identity fields before insertion
func (r *CustomerRepository) Create(ctx context.Context, input dto.CustomerCreateInput) error {
	cCtx, cancel := context.WithTimeout(ctx, r.cfg.GetDuration("db.QueryTimeoutMed"))
	defer cancel()

	// batch1 := &pgx.Batch{}

	dob, _ := time.Parse("2006-01-02", input.Identity.DOB)
	insertMaster := dblib.Psql.Insert("customer_core.customer_master").
		Columns("first_name", "middle_name", "last_name",
			"date_of_birth", "gender", "nationality", "marital_status",
			"salutation", "father_name", "husband_name", "is_insured_proposer_same",
			"eia_id", "ckyc_number", "gcif_id").
		Values(
			input.Identity.FirstName,
			dblib.NullString(input.Identity.MiddleName),
			dblib.NullString(input.Identity.LastName),
			dob,
			input.Identity.Gender,
			defaultStr(input.Identity.Nationality, "INDIAN"),
			dblib.NullString(input.Identity.MaritalStatus),
			dblib.NullString(input.Identity.Salutation),
			dblib.NullString(input.Identity.FatherName),
			dblib.NullString(input.Identity.HusbandName),
			input.Identity.InsuredProposerSame,
			dblib.NullString(input.Identity.EIAID),
			dblib.NullString(input.Identity.CKYCNumber),
			dblib.NullString(input.Identity.GCIFId),
		)

	if input.Documents != nil {
		panMasked := input.Documents.PANMasked
		if panMasked == "" {
			panMasked = input.Documents.PANNumber
		}
		insertMaster = insertMaster.
			Columns("aadhaar_masked", "pan_number").
			Values(dblib.NullString(input.Documents.AadhaarMasked),
				dblib.NullString(panMasked))
	}

	insertMaster = insertMaster.Suffix("RETURNING customer_id")

	// dblib.QueueExecRow(batch1, insertMaster)

	// br := r.db.SendBatch(cCtx, batch1)

	log.Printf("Creating customer: %s %s", input.Identity.FirstName, input.Identity.LastName)
	sql, args, _ := insertMaster.ToSql()

	var customerID int64
	err := r.db.QueryRow(cCtx, sql, args...).Scan(&customerID)
	if err != nil {
		return fmt.Errorf("failed to insert customer: %w", err)
	}
	// var customerID int64
	// if err := br.QueryRow().Scan(&customerID); err != nil {
	// 	br.Close()
	// 	return fmt.Errorf("failed to insert customer: %w", err)
	// }

	// if err := br.Close(); err != nil {
	// 	return err
	// }

	batch := &pgx.Batch{}

	for _, addr := range input.Addresses {
		insertAddr := dblib.Psql.Insert("customer_core.customer_address").
			Columns(
				"customer_id",
				"address_type",
				"address_line1",
				"address_line2",
				"village",
				"mandal",
				"city",
				"district",
				"state",
				"country",
				"pincode",
				"isactive",
				"version_id",
				"effective_from",
				"change_reason",
				"created_by",
				"updated_by",
				"approved_by",
			).
			Values(
				customerID,
				addr.AddressType,
				addr.Line1, // maps to address_line1
				dblib.NullString(addr.Line2),
				dblib.NullString(addr.Village),
				dblib.NullString(addr.Mandal),
				addr.City,
				addr.District,
				addr.State,
				"INDIA", // default but safe to pass
				addr.PinCode,
				true,
				1,
				time.Now(),
				dblib.NullString(addr.ChangeReason),
				NullInt64Ptr(addr.CreatedBy),
				NullInt64Ptr(addr.UpdatedBy),
				NullInt64Ptr(addr.ApprovedBy),
			)

		dblib.QueueExecRow(batch, insertAddr)
	}

	for _, contact := range input.Contacts {
		insertContact := dblib.Psql.Insert("customer_core.customer_contact").
			Columns("customer_id", "contact_type", "contact_value", "is_primary").
			Values(customerID, contact.ContactType, contact.ContactValue, contact.IsPrimary)

		dblib.QueueExecRow(batch, insertContact)
	}

	updateCustNumb := dblib.Psql.Update("customer_core.customer_master").
		Set("customer_number", "C"+strconv.FormatInt(customerID, 10)).
		Where(sq.Eq{"customer_id": customerID})

	dblib.QueueExecRow(batch, updateCustNumb)

	if input.Employment != nil {
		emp := input.Employment
		var dateOfEntry *time.Time
		if emp.DateOfEntry != "" {
			doe, _ := time.Parse("2006-01-02", emp.DateOfEntry)
			dateOfEntry = &doe
		}

		insertEmp := dblib.Psql.Insert("customer_core.customer_employment").
			Columns("customer_id", "occupation", "pao_ddo_code", "organization", "designation",
				"date_of_entry", "superior_designation", "monthly_income", "qualification").
			Values(customerID, emp.Occupation, dblib.NullString(emp.PAODDOCode),
				dblib.NullString(emp.Organization), dblib.NullString(emp.Designation),
				dateOfEntry, dblib.NullString(emp.SuperiorDesignation),
				dblib.NullFloat64(emp.MonthlyIncome), dblib.NullString(emp.Qualification))

		dblib.QueueExecRow(batch, insertEmp)
	}

	// Tables customer_bank_account, customer_additional_info and customer_preference
	// have been removed — the following batch inserts are disabled.
	/*
		if len(input.BankAccounts) > 0 {
			for _, ba := range input.BankAccounts {
				encrypted, _ := encryptAccountNumber(ba.AccountNumber)
				masked := maskAccountNumber(ba.AccountNumber)

				insertBA := dblib.Psql.Insert("customer_bank_account").
					Columns("customer_id", "account_number_encrypted", "account_number_masked",
						"ifsc_code", "bank_name", "branch_name", "account_type", "purpose", "is_primary").
					Values(customerID, encrypted, masked, ba.IFSCCode, ba.BankName,
						dblib.NullString(ba.BranchName), ba.AccountType, ba.Purpose, ba.IsPrimary)

				dblib.QueueExecRow(batch, insertBA)
			}
		}

		if input.AdditionalInfo != nil {
			ai := input.AdditionalInfo
			var dateLastDelivery *time.Time
			if ai.DateLastDelivery != "" {
				dld, _ := time.Parse("2006-01-02", ai.DateLastDelivery)
				dateLastDelivery = &dld
			}

			insertAI := dblib.Psql.Insert("customer_additional_info").
				Columns("customer_id", "marks_of_id_1", "marks_of_id_2", "num_children",
					"date_last_delivery", "expected_month_of_delivery", "mothers_name",
					"parents_policy_number", "age_proof_type", "policy_taken_under",
					"huf_details", "mwpa_details").
				Values(customerID, dblib.NullString(ai.MarksOfId1), dblib.NullString(ai.MarksOfId2),
					ai.NumChildren, dateLastDelivery, dblib.NullString(ai.ExpectedMonthOfDelivery),
					dblib.NullString(ai.MothersName), dblib.NullString(ai.ParentsPolicyNumber),
					dblib.NullString(ai.AgeProofType), dblib.NullString(ai.PolicyTakenUnder),
					ai.HUFDetails,
					ai.MWPADetails)

			dblib.QueueExecRow(batch, insertAI)
		}

		if len(input.Preferences) > 0 {
			for _, pref := range input.Preferences {
				insertPref := dblib.Psql.Insert("customer_preference").
					Columns("customer_id", "preference_key", "preference_value").
					Values(customerID, pref.Key, pref.Value)

				dblib.QueueExecRow(batch, insertPref)
			}
		}
	*/

	br2 := r.db.SendBatch(cCtx, batch)
	defer br2.Close()

	for i := 0; i < batch.Len(); i++ {
		if _, err := br2.Exec(); err != nil {
			return err
		}
	}

	return nil
}

func (r *CustomerRepository) CreateMaster(
	ctx context.Context,
	input dto.CustomerCreateInput,
) (int64, error) {

	cCtx, cancel := context.WithTimeout(ctx, r.cfg.GetDuration("db.QueryTimeoutMed"))
	defer cancel()

	dob, _ := time.Parse("2006-01-02", input.Identity.DOB)
	// Base columns
	columns := []string{
		"salutation", "first_name", "middle_name", "last_name",
		"date_of_birth", "gender", "nationality", "marital_status", "father_name",
		"husband_name", "is_insured_proposer_same", "eia_id", "ckyc_number",
		"gcif_id", "channel", "created_by",
		"updated_by",
		"approved_by",
	}

	values := []interface{}{
		dblib.NullString(input.Identity.Salutation),
		input.Identity.FirstName,
		dblib.NullString(input.Identity.MiddleName),
		dblib.NullString(input.Identity.LastName),
		dob,
		input.Identity.Gender,
		defaultStr(input.Identity.Nationality, "INDIAN"),
		dblib.NullString(input.Identity.MaritalStatus),
		dblib.NullString(input.Identity.FatherName),
		dblib.NullString(input.Identity.HusbandName),
		input.Identity.InsuredProposerSame,
		dblib.NullString(input.Identity.EIAID),
		dblib.NullString(input.Identity.CKYCNumber),
		dblib.NullString(input.Identity.GCIFId),
		dblib.NullString(input.Channel),
		NullInt64Ptr(input.Identity.CreatedBy),
		NullInt64Ptr(input.Identity.UpdatedBy),
		NullInt64Ptr(input.Identity.ApprovedBy),
	}

	// Add document fields if present
	// if input.Documents != nil {
	// 	columns = append(columns,
	// 		"aadhaar_masked", "pan_number", "eia_id", "ckyc_number", "gcif_id",
	// 	)

	// 	values = append(values,
	// 		dblib.NullString(input.Documents.AadhaarMasked),
	// 		dblib.NullString(input.Documents.PANNumber),
	// 		dblib.NullString(input.Documents.EIAID),
	// 		dblib.NullString(input.Documents.CKYCNumber),
	// 		dblib.NullString(input.Documents.GCIFId),
	// 	)
	// }

	insert := dblib.Psql.Insert("customer_core.customer_master").
		Columns(columns...).
		Values(values...).
		Suffix("RETURNING customer_id")

	sql, args, _ := insert.ToSql()

	var customerID int64
	err := r.db.QueryRow(cCtx, sql, args...).Scan(&customerID)
	if err != nil {
		return 0, fmt.Errorf("failed to insert master: %w", err)
	}

	return customerID, nil
}

func (r *CustomerRepository) UpdateMaster(
	ctx context.Context,
	input dto.CustomerCreateInput,
) (int64, error) {

	ctx, cancel := context.WithTimeout(ctx, r.cfg.GetDuration("db.QueryTimeoutMed"))
	defer cancel()

	// An eKYC update changes only the name (salutation, first/middle/last).
	// date_of_birth is written only when the customer is created (CreateMaster);
	// the handler rejects an eKYC update whose Aadhaar DOB differs from the one
	// on record (ensureEKYCDOBMatches). Every other master column — gender,
	// nationality, marital status, father/husband name, insured-proposer flag,
	// eia_id, ckyc_number, gcif_id — is left as stored.
	query := sq.Update(customerMasterTable).
		Set("first_name", input.Identity.FirstName).
		Set("middle_name", dblib.NullString(input.Identity.MiddleName)).
		Set("last_name", dblib.NullString(input.Identity.LastName)).
		Set("salutation", dblib.NullString(input.Identity.Salutation)).
		Set("updated_at", sq.Expr("NOW()")).
		Where(sq.Eq{
			"customer_id": input.CustomerID,
		}).
		Suffix("RETURNING customer_id").
		PlaceholderFormat(sq.Dollar)

	// Record who performed the KYC update; keep the existing value when the
	// caller supplied no actor rather than blanking the column.
	if input.Identity.UpdatedBy != nil {
		query = query.Set("updated_by", *input.Identity.UpdatedBy)
	}

	sql, args, err := query.ToSql()
	if err != nil {
		return 0, err
	}

	var customerID int64
	if err := r.db.Pool.QueryRow(ctx, sql, args...).Scan(&customerID); err != nil {
		return 0, fmt.Errorf("update master: %w", err)
	}

	return customerID, nil
}

func (r *CustomerRepository) CreateDetails(
	ctx context.Context,
	customerID int64,
	input dto.CustomerCreateInput,
) (string, error) {

	cCtx, cancel := context.WithTimeout(ctx, r.cfg.GetDuration("db.QueryTimeoutMed"))
	defer cancel()

	batch := &pgx.Batch{}

	for _, addr := range input.Addresses {
		insertAddr := dblib.Psql.Insert("customer_core.customer_address").
			Columns(
				"customer_id",
				"address_type",
				"address_line1",
				"address_line2",
				"village",
				"mandal",
				"city",
				"district",
				"state",
				"country",
				"pincode",
				"isactive",
				"version_id",
				"effective_from",
				"change_reason",
				"created_by",
				"updated_by",
				"approved_by",
			).
			Values(
				customerID,
				addr.AddressType,
				addr.Line1, // maps to address_line1
				dblib.NullString(addr.Line2),
				dblib.NullString(addr.Village),
				dblib.NullString(addr.Mandal),
				addr.City,
				addr.District,
				addr.State,
				"INDIA", // default but safe to pass
				addr.PinCode,
				true,
				1,
				time.Now(),
				dblib.NullString(addr.ChangeReason),
				NullInt64Ptr(addr.CreatedBy),
				NullInt64Ptr(addr.UpdatedBy),
				NullInt64Ptr(addr.ApprovedBy),
			)

		dblib.QueueExecRow(batch, insertAddr)
	}

	for _, contact := range input.Contacts {
		insertContact := dblib.Psql.Insert("customer_core.customer_contact").
			Columns("customer_id", "contact_type", "contact_value", "is_primary", "created_by",
				"updated_by",
				"approved_by").
			Values(customerID, contact.ContactType, contact.ContactValue, contact.IsPrimary, NullInt64Ptr(contact.CreatedBy),
				NullInt64Ptr(contact.UpdatedBy),
				NullInt64Ptr(contact.ApprovedBy))

		dblib.QueueExecRow(batch, insertContact)
	}

	updateCustNumb := dblib.Psql.Update("customer_core.customer_master").
		Set("customer_number", "C"+strconv.FormatInt(customerID, 10)).
		Where(sq.Eq{"customer_id": customerID})

	dblib.QueueExecRow(batch, updateCustNumb)

	if input.Employment != nil {
		emp := input.Employment
		var dateOfEntry *time.Time
		if emp.DateOfEntry != "" {
			doe, _ := time.Parse("2006-01-02", emp.DateOfEntry)
			dateOfEntry = &doe
		}

		insertEmp := dblib.Psql.Insert("customer_core.customer_employment").
			Columns("customer_id", "occupation", "pao_ddo_code", "organization", "designation",
				"date_of_entry", "superior_designation", "monthly_income", "qualification", "created_by",
				"updated_by",
				"approved_by").
			Values(customerID, emp.Occupation, dblib.NullString(emp.PAODDOCode),
				dblib.NullString(emp.Organization), dblib.NullString(emp.Designation),
				dateOfEntry, dblib.NullString(emp.SuperiorDesignation),
				dblib.NullFloat64(emp.MonthlyIncome), dblib.NullString(emp.Qualification), NullInt64Ptr(emp.CreatedBy),
				NullInt64Ptr(emp.UpdatedBy),
				NullInt64Ptr(emp.ApprovedBy))

		dblib.QueueExecRow(batch, insertEmp)
	}

	// Tables customer_bank_account, customer_additional_info and customer_preference
	// have been removed — the following batch inserts are disabled.
	/*
		if len(input.BankAccounts) > 0 {
			for _, ba := range input.BankAccounts {
				encrypted, _ := encryptAccountNumber(ba.AccountNumber)
				masked := maskAccountNumber(ba.AccountNumber)

				insertBA := dblib.Psql.Insert("customer_core.customer_bank_account").
					Columns("customer_id", "account_number_encrypted", "account_number_masked",
						"ifsc_code", "bank_name", "branch_name", "account_type", "purpose", "is_primary", "created_by",
						"updated_by",
						"approved_by").
					Values(customerID, encrypted, masked, ba.IFSCCode, ba.BankName,
						dblib.NullString(ba.BranchName), ba.AccountType, ba.Purpose, ba.IsPrimary, NullInt64Ptr(ba.CreatedBy),
						NullInt64Ptr(ba.UpdatedBy),
						NullInt64Ptr(ba.ApprovedBy))

				dblib.QueueExecRow(batch, insertBA)
			}
		}

		if input.AdditionalInfo != nil {
			ai := input.AdditionalInfo
			var dateLastDelivery *time.Time
			if ai.DateLastDelivery != "" {
				dld, _ := time.Parse("2006-01-02", ai.DateLastDelivery)
				dateLastDelivery = &dld
			}

			insertAI := dblib.Psql.Insert("customer_core.customer_additional_info").
				Columns("customer_id", "marks_of_id_1", "marks_of_id_2", "num_children",
					"date_last_delivery", "expected_month_of_delivery", "mothers_name",
					"parents_policy_number", "age_proof_type", "policy_taken_under",
					"huf_details", "mwpa_details", "created_by",
					"updated_by",
					"approved_by").
				Values(customerID, dblib.NullString(ai.MarksOfId1), dblib.NullString(ai.MarksOfId2),
					ai.NumChildren, dateLastDelivery, dblib.NullString(ai.ExpectedMonthOfDelivery),
					dblib.NullString(ai.MothersName), dblib.NullString(ai.ParentsPolicyNumber),
					dblib.NullString(ai.AgeProofType), dblib.NullString(ai.PolicyTakenUnder),
					ai.HUFDetails,
					ai.MWPADetails, NullInt64Ptr(ai.CreatedBy),
					NullInt64Ptr(ai.UpdatedBy),
					NullInt64Ptr(ai.ApprovedBy))

			dblib.QueueExecRow(batch, insertAI)
		}

		if len(input.Preferences) > 0 {
			for _, pref := range input.Preferences {
				insertPref := dblib.Psql.Insert("customer_core.customer_preference").
					Columns("customer_id", "preference_key", "preference_value", "created_by",
						"updated_by",
						"approved_by").
					Values(customerID, pref.Key, pref.Value, NullInt64Ptr(pref.CreatedBy),
						NullInt64Ptr(pref.UpdatedBy),
						NullInt64Ptr(pref.ApprovedBy))

				dblib.QueueExecRow(batch, insertPref)
			}
		}
	*/
	var requestID string

	// `|| input.EKYC`: an eKYC channel need not yield document NUMBERS.
	// DigiLocker returns a verified profile, a photograph and the last four
	// Aadhaar digits — nothing that fits aadhaar/pan — so a request that
	// verified the customer can arrive with no `documents` at all. The inner
	// guard below already allowed for that; this outer one did not, and it runs
	// first, so customer_identity (and with it the ekyc flag every downstream
	// gate reads) was never written for such a request.
	if input.Documents != nil || input.EKYC {
		doc := input.Documents
		if doc == nil {
			// Leaves every aadhaar_*/pan_* value nil below, so the identity row
			// is inserted with just the eKYC facts.
			doc = &dto.DocumentRefsInput{}
		}

		var aadhaarHash, panHash *string
		var aadhaarEncrypted, panEncrypted []byte
		var aadhaarMasked, panMasked *string

		// 🔹 Aadhaar
		if doc.AadhaarHash != "" {
			if len(doc.AadhaarHash) == 64 {
				aadhaarHash = &doc.AadhaarHash
			} else {
				h := NormalizeAndHash(doc.AadhaarHash)
				aadhaarHash = &h
				if doc.Aadhaar == "" && IsValidAadhaarValue(doc.AadhaarHash) {
					if enc, err := encryptAccountNumber(doc.AadhaarHash); err == nil {
						aadhaarEncrypted = enc
					}
					if doc.AadhaarMasked == "" {
						m := maskAadhaar(doc.AadhaarHash)
						aadhaarMasked = &m
					}
				}
			}
		}
		if doc.AadhaarMasked != "" {
			aadhaarMasked = &doc.AadhaarMasked
		}

		if doc.Aadhaar != "" {
			h := NormalizeAndHash(doc.Aadhaar)
			aadhaarHash = &h // override if raw present

			enc, err := encryptAccountNumber(doc.Aadhaar)
			if err != nil {
				return "", err
			}
			aadhaarEncrypted = enc

			m := maskAadhaar(doc.Aadhaar)
			aadhaarMasked = &m
		}

		// 🔹 PAN
		if doc.PANHash != "" {
			if len(doc.PANHash) == 64 {
				panHash = &doc.PANHash
			} else {
				cleanPAN := strings.ToUpper(strings.TrimSpace(doc.PANHash))
				h := utils.HashValue(cleanPAN)
				panHash = &h
				if doc.PAN == "" && IsValidPANValue(cleanPAN) {
					if enc, err := encryptAccountNumber(cleanPAN); err == nil {
						panEncrypted = enc
					}
					if doc.PANMasked == "" && doc.PANNumber == "" {
						m := maskPAN(cleanPAN)
						panMasked = &m
					}
				}
			}
		}
		if doc.PANMasked != "" {
			panMasked = &doc.PANMasked
		} else if doc.PANNumber != "" {
			panMasked = &doc.PANNumber
		}

		if doc.PAN != "" {
			cleanPAN := strings.ToUpper(strings.TrimSpace(doc.PAN))
			h := utils.HashValue(cleanPAN)
			panHash = &h // override if raw present

			enc, err := encryptAccountNumber(cleanPAN)
			if err != nil {
				return "", err
			}
			panEncrypted = enc

			m := maskPAN(cleanPAN)
			panMasked = &m
		}

		if aadhaarHash != nil || panHash != nil || aadhaarMasked != nil || panMasked != nil || input.ReferenceKey != "" || input.EKYC {

			insertIdentity := dblib.Psql.Insert("customer_core.customer_identity").
				Columns(
					"customer_id",
					"aadhaar_hash",
					"aadhaar_encrypted",
					"aadhaar_masked",
					"pan_hash",
					"pan_encrypted",
					"pan_masked",
					"reference_key",
					"ekyc",
					"ekyc_source",
				).
				Values(
					customerID,
					aadhaarHash,
					aadhaarEncrypted,
					aadhaarMasked,
					panHash,
					panEncrypted,
					panMasked,
					dblib.NullString(input.ReferenceKey),
					input.EKYC,
					// NULL rather than '' when there was no eKYC — the column's
					// CHECK only allows the two known sources or NULL.
					dblib.NullString(ekycSourceForStorage(input)),
				)

			dblib.QueueExecRow(batch, insertIdentity)
		}

		if !input.EKYC {
			// The KYC request id is generated here and returned to the workflow
			// (KycReqID). It becomes customer_document.request_id when the proof
			// is uploaded to ECMS; the document row also carries customer_id, so
			// no separate customer_kyc link row is needed any more.
			requestID = uuid.New().String()
		}
	}

	// Consent ledger — append-only. Committed atomically with the rest of the
	// customer's onboarding details (DPDP Act 2023 record of consent).
	for _, cs := range input.Consents {
		status := "GRANTED"
		if !cs.Granted {
			status = "WITHDRAWN"
		}

		purpose := cs.Purpose
		if purpose == "" {
			purpose = defaultConsentPurpose(cs.ConsentType)
		}

		// Consent was captured through the same channel the customer was created on.
		capturedChannel := input.Channel
		if capturedChannel == "" {
			capturedChannel = "WEBSITE"
		}

		insertConsent := dblib.Psql.Insert("customer_core.customer_consent").
			Columns(
				"customer_id",
				"consent_type",
				"consent_status",
				"notice_version",
				"purpose",
				"captured_channel",
				"source_ip",
				"captured_by",
			).
			Values(
				customerID,
				cs.ConsentType,
				status,
				cs.NoticeVersion,
				purpose,
				capturedChannel,
				dblib.NullString(cs.SourceIP),
				dblib.NullString(cs.CapturedBy),
			)

		dblib.QueueExecRow(batch, insertConsent)
	}

	br := r.db.SendBatch(cCtx, batch)
	defer br.Close()

	for i := 0; i < batch.Len(); i++ {
		if _, err := br.Exec(); err != nil {
			return "", err
		}
	}

	return requestID, nil
}

func (r *CustomerRepository) UpdateDetails(
	ctx context.Context,
	customerID int64,
	input dto.CustomerCreateInput,
) error {

	cCtx, cancel := context.WithTimeout(
		ctx,
		r.cfg.GetDuration("db.QueryTimeoutMed"),
	)
	defer cancel()

	batch := &pgx.Batch{}

	// -----------------------------
	// Update Address
	// -----------------------------
	// Upsert, not a bare UPDATE.
	//
	// This used to be an UPDATE keyed on
	// (customer_id, address_type, isactive = true) with no insert fallback. A
	// customer with no active row of that address_type — one onboarded through
	// an eKYC channel that carried no addresses, or whose stored row is typed
	// COMMUNICATION while DigiLocker/e-Aadhaar returns PERMANENT — matched zero
	// rows. pgx reports "UPDATE 0" with a nil error and the batch drain below
	// discards the CommandTag, so the address in the payload was dropped in
	// silence: the activity succeeded, the workflow completed, and
	// /policy/customer-mapping/{id}/details returned "address": [].
	//
	// Same WITH updated AS (...) INSERT ... WHERE NOT EXISTS idiom the contact
	// upsert below and customer_identity above already use.
	for _, addr := range input.Addresses {
		// eKYC updates only the PERMANENT address; other types are ignored.
		if !strings.EqualFold(strings.TrimSpace(addr.AddressType), "PERMANENT") {
			continue
		}
		batch.Queue(`
			WITH updated AS (
				UPDATE customer_core.customer_address
				SET
					address_line1 = $3::text,
					address_line2 = $4::text,
					village       = $5::text,
					mandal        = $6::text,
					city          = $7::text,
					district      = $8::text,
					state         = $9::text,
					country       = $10::text,
					pincode       = $11::text,
					updated_by    = COALESCE($12::int8, updated_by),
					upadated_at   = NOW()
				WHERE customer_id = $1::int8
				  AND address_type = $2::customer_core.pli_customer_address_type_enum
				  AND isactive = true
				RETURNING address_id
			)
			INSERT INTO customer_core.customer_address (
				customer_id,
				address_type,
				address_line1,
				address_line2,
				village,
				mandal,
				city,
				district,
				state,
				country,
				pincode,
				isactive,
				effective_from,
				created_by,
				updated_by,
				created_at,
				upadated_at
			)
			SELECT
				$1::int8,
				$2::customer_core.pli_customer_address_type_enum,
				$3::text,
				$4::text,
				$5::text,
				$6::text,
				$7::text,
				$8::text,
				$9::text,
				COALESCE(NULLIF($10::text, ''), 'INDIA'),
				$11::text,
				true,
				NOW(),
				$13::int8,
				$12::int8,
				NOW(),
				NOW()
			WHERE NOT EXISTS (SELECT 1 FROM updated)
		`,
			customerID,
			addr.AddressType,
			addr.Line1,
			dblib.NullString(addr.Line2),
			dblib.NullString(addr.Village),
			dblib.NullString(addr.Mandal),
			dblib.NullString(addr.City),
			dblib.NullString(addr.District),
			dblib.NullString(addr.State),
			dblib.NullString(addr.Country),
			dblib.NullString(addr.PinCode),
			NullInt64Ptr(addr.UpdatedBy),
			NullInt64Ptr(addr.CreatedBy),
		)
	}

	// Contacts (mobile / email) are not changed by an eKYC update.
	// -----------------------------
	// Update Identity
	// -----------------------------
	//
	// Also runs when the request carries no `documents` but DID perform an
	// eKYC. The gate used to be `input.Documents != nil` alone, which quietly
	// dropped the ekyc flag for any channel that verifies an identity without
	// yielding document NUMBERS — DigiLocker returns a verified profile, a
	// photograph and the last four Aadhaar digits, and nothing that fits
	// aadhaar/pan. The customer was verified, customer_identity was never
	// touched, and every eKYC gate downstream (the portal banner reads
	// customer.ekyc off /policy/customer-mapping/{id}/details) kept saying
	// pending. CreateDetails carried the same gate and is fixed the same way.
	if input.Documents != nil || input.EKYC {

		doc := input.Documents
		if doc == nil {
			// eKYC with no document numbers. An empty set leaves every
			// aadhaar_*/pan_* column untouched below and lets the
			// reference_key / ekyc / ekyc_source assignment through.
			doc = &dto.DocumentRefsInput{}
		}

		// The UPDATE below is a no-op for a customer who has no
		// customer_identity row yet — CreateDetails only inserts one when the
		// onboarding request carried documents, a reference_key or an eKYC, so
		// a customer onboarded without any of those has none, and their first
		// eKYC would write nothing. Queue a row for that case first; the
		// WHERE NOT EXISTS makes it inert when one is already there. Same
		// idiom as the contact upsert above.
		batch.Queue(`
			INSERT INTO customer_core.customer_identity (customer_id)
			SELECT $1::int8
			WHERE NOT EXISTS (
				SELECT 1
				FROM customer_core.customer_identity
				WHERE customer_id = $1::int8
			)
		`, customerID)

		var aadhaarHash *string
		var panHash *string
		var aadhaarMasked *string
		var panMasked *string

		var aadhaarEncrypted []byte
		var panEncrypted []byte

		if doc.AadhaarHash != "" {
			if len(doc.AadhaarHash) == 64 {
				aadhaarHash = &doc.AadhaarHash
			} else {
				h := NormalizeAndHash(doc.AadhaarHash)
				aadhaarHash = &h
				if doc.Aadhaar == "" && IsValidAadhaarValue(doc.AadhaarHash) {
					if enc, err := encryptAccountNumber(doc.AadhaarHash); err == nil {
						aadhaarEncrypted = enc
					}
					if doc.AadhaarMasked == "" {
						m := maskAadhaar(doc.AadhaarHash)
						aadhaarMasked = &m
					}
				}
			}
		}
		if doc.AadhaarMasked != "" {
			aadhaarMasked = &doc.AadhaarMasked
		}

		if doc.Aadhaar != "" {

			h := NormalizeAndHash(doc.Aadhaar)
			aadhaarHash = &h

			enc, err := encryptAccountNumber(doc.Aadhaar)
			if err != nil {
				return err
			}

			aadhaarEncrypted = enc

			m := maskAadhaar(doc.Aadhaar)
			aadhaarMasked = &m
		}

		if doc.PANHash != "" {
			if len(doc.PANHash) == 64 {
				panHash = &doc.PANHash
			} else {
				cleanPAN := strings.ToUpper(strings.TrimSpace(doc.PANHash))
				h := utils.HashValue(cleanPAN)
				panHash = &h
				if doc.PAN == "" && IsValidPANValue(cleanPAN) {
					if enc, err := encryptAccountNumber(cleanPAN); err == nil {
						panEncrypted = enc
					}
					if doc.PANMasked == "" && doc.PANNumber == "" {
						m := maskPAN(cleanPAN)
						panMasked = &m
					}
				}
			}
		}
		if doc.PANMasked != "" {
			panMasked = &doc.PANMasked
		} else if doc.PANNumber != "" {
			panMasked = &doc.PANNumber
		}

		if doc.PAN != "" {
			cleanPAN := strings.ToUpper(strings.TrimSpace(doc.PAN))
			h := utils.HashValue(cleanPAN)
			panHash = &h

			enc, err := encryptAccountNumber(cleanPAN)
			if err != nil {
				return err
			}

			panEncrypted = enc

			m := maskPAN(cleanPAN)
			panMasked = &m
		}

		updateIdentity := dblib.Psql.
			Update("customer_core.customer_identity")

		if aadhaarHash != nil {
			updateIdentity = updateIdentity.Set("aadhaar_hash", *aadhaarHash)
		}

		if len(aadhaarEncrypted) > 0 {
			updateIdentity = updateIdentity.Set("aadhaar_encrypted", aadhaarEncrypted)
		}

		if aadhaarMasked != nil {
			updateIdentity = updateIdentity.Set("aadhaar_masked", *aadhaarMasked)
		}

		if panHash != nil {
			updateIdentity = updateIdentity.Set("pan_hash", *panHash)
		}

		if len(panEncrypted) > 0 {
			updateIdentity = updateIdentity.Set("pan_encrypted", panEncrypted)
		}

		if panMasked != nil {
			updateIdentity = updateIdentity.Set("pan_masked", *panMasked)
		}

		updateIdentity = updateIdentity.
			Set("reference_key", dblib.NullString(input.ReferenceKey)).
			Set("ekyc", input.EKYC).
			Set("ekyc_source", dblib.NullString(ekycSourceForStorage(input))).
			Where(sq.Eq{
				"customer_id": customerID,
			})

		dblib.QueueExecRow(batch, updateIdentity)
	}

	// -----------------------------
	// Execute Batch
	// -----------------------------
	log.Printf("Executing batch with %d operations", batch.Len())
	br := r.db.SendBatch(cCtx, batch)
	defer br.Close()

	for i := 0; i < batch.Len(); i++ {
		_, err := br.Exec()
		if err != nil {
			//log.Printf("Batch operation %d failed: %v", i, err)
			return fmt.Errorf("batch update failed at index %d: %w", i, err)
		}
	}

	return nil
}

// ekycSourceForStorage returns the eKYC channel to persist on customer_identity.
//
// It is deliberately empty unless the request actually performed an eKYC: a
// source on a non-eKYC row would claim a verification that never happened, and
// the caller wraps this in dblib.NullString so it lands as NULL rather than an
// empty string (the column's CHECK accepts only NULL or a known source).
func ekycSourceForStorage(input dto.CustomerCreateInput) string {
	if !input.EKYC {
		return ""
	}

	source := strings.ToUpper(strings.TrimSpace(input.Source))
	if !constants.IsValidEKYCSource(source) {
		// Unknown or absent source on a legacy caller that predates the field.
		// Fall back to EAADHAR only when the vault reference_key proves the
		// Aadhaar OTP flow ran; otherwise record nothing rather than guess.
		if strings.TrimSpace(input.ReferenceKey) != "" {
			return constants.EKYCSourceEAadhar
		}
		return ""
	}

	return source
}

func maskAadhaar(a string) string {
	if len(a) < 4 {
		return "****"
	}
	return "XXXX-XXXX-" + a[len(a)-4:]
}

func maskPAN(p string) string {
	if len(p) < 4 {
		return "****"
	}
	return p[:2] + "XXXX" + p[len(p)-2:]
}
func hashValue(data string) string {
	h := sha256.Sum256([]byte(data))
	return hex.EncodeToString(h[:])
}

func hasSection(sections []string, key string) bool {
	for _, s := range sections {
		if s == "all" || s == key {
			return true
		}
	}
	return false
}

// [FR-CUST-004] GetByID retrieves customer master data with optional sections
func (r *CustomerRepository) getCustomer(
	ctx context.Context,
	whereClause string,
	sections []string,
	args ...interface{},
) (*dto.CustomerGetOutput, error) {

	cCtx, cancel := context.WithTimeout(ctx, r.cfg.GetDuration("db.QueryTimeoutMed"))
	defer cancel()

	// -----------------------------
	// Base
	// -----------------------------
	selectFields := `
		cm.customer_id,
		cm.customer_number,
		cm.first_name,
		cm.middle_name,
		COALESCE(cm.last_name, '') AS last_name,
		cm.date_of_birth,
		cm.gender,
		cm.nationality,
	
		cm.marital_status,
		cm.salutation,
		cm.father_name,
		cm.husband_name,
		cm.is_insured_proposer_same,

		cm.eia_id,
		cm.ckyc_number,
		cm.gcif_id,
		cm.kyc_status,
		cm.kyc_level,
		cm.aml_status,
		cm.fraud_flag,
		cm.customer_status,
		cm.created_at,
		cm.updated_at
	`

	joins := ""

	// -----------------------------
	// ADDRESS
	// -----------------------------
	if hasSection(sections, "address") {
		// Correlated subquery per child table (no join fan-out / GROUP BY).
		selectFields += `,
		COALESCE((
			SELECT jsonb_agg(jsonb_build_object(
				'address_id', addr.address_id::text,
				'address_type', addr.address_type,
				'address_line1', addr.address_line1,
				'address_line2', addr.address_line2,
				'village', addr.village,
				'mandal', addr.mandal,
				'city', addr.city,
				'district', addr.district,
				'state', addr.state,
				'country', addr.country,
				'pincode', addr.pincode,
				'isactive', addr.isactive,
				'effective_from', addr.effective_from,
				'effective_to', addr.effective_to
			) ORDER BY addr.address_id)
			FROM customer_core.customer_address addr
			WHERE addr.customer_id = cm.customer_id
		), '[]'::jsonb) AS addresses`
	} else {
		selectFields += `, '[]' AS addresses`
	}

	// -----------------------------
	// CONTACT
	// -----------------------------
	if hasSection(sections, "contact") {
		selectFields += `,
		COALESCE((
			SELECT jsonb_agg(jsonb_build_object(
				'contact_id', c.contact_id::text,
				'contact_type', c.contact_type,
				'contact_value', c.contact_value,
				'is_primary', c.is_primary,
				'isactive', c.isactive
			) ORDER BY c.contact_id)
			FROM customer_core.customer_contact c
			WHERE c.customer_id = cm.customer_id
		), '[]'::jsonb) AS contacts`
	} else {
		selectFields += `, '[]' AS contacts`
	}

	// -----------------------------
	// BANK ACCOUNTS
	// -----------------------------
	// customer_bank_account table removed — always return empty bank_accounts.
	if hasSection(sections, "bank") {
		selectFields += `, '[]' AS bank_accounts`
		/*
			selectFields += `,
			COALESCE(
				json_agg(DISTINCT jsonb_build_object(
					'bank_id', ba.bank_id::text,
					'account_number_masked', ba.account_number_masked,
					'ifsc_code', ba.ifsc_code,
					'bank_name', ba.bank_name,
					'branch_name', ba.branch_name,
					'account_type', ba.account_type,
					'purpose', ba.purpose,
					'is_primary', ba.is_primary,
					'is_active', ba.is_active
				)) FILTER (WHERE ba.bank_id IS NOT NULL),
				'[]'
			) AS bank_accounts`

			joins += `
			LEFT JOIN customer_core.customer_bank_account ba
			ON cm.customer_id = ba.customer_id`
		*/
	} else {
		selectFields += `, '[]' AS bank_accounts`
	}

	// -----------------------------
	// POLICY CUSTOMER MAPPING DETAILS
	// -----------------------------
	if hasSection(sections, "policies") {
		selectFields += `,
		COALESCE((
			SELECT jsonb_agg(jsonb_build_object(
				'policy_number', pcm.policy_number,
				'customer_id', pcm.customer_id,
				'is_active', pcm.is_active,
				'product_type', pcm.product_type,
				'product_name', pcm.product_name,
				'sum_assured', pcm.sum_assured,
				'premium', pcm.premium,
				'policy_status', pcm.policy_status,
				'maturity_date', pcm.maturity_date,
				'old_customer_id', pcm.old_customer_id,
				'payment_mode', pcm.payment_mode,
				'payment_frequency', pcm.payment_frequency
			) ORDER BY pcm.policy_number)
			FROM customer_core.policy_customer_mapping pcm
			WHERE pcm.customer_id = cm.customer_id
		), '[]'::jsonb) AS policy_details`
	} else {
		selectFields += `, '[]' AS policy_details`
	}

	// -----------------------------
	// ROLES
	// -----------------------------
	// customer_role table removed — always return empty roles.
	if hasSection(sections, "role") {
		selectFields += `, '[]' AS roles`
		/*
			selectFields += `,
			COALESCE(
				json_agg(DISTINCT jsonb_build_object(
					'role_id', r.role_id::text,
					'customer_id', r.customer_id::text,
					'role_type', r.role_type,
					'policy_id', r.policy_id,
					'effective_from', r.effective_from,
					'effective_to', r.effective_to,
					'is_active', r.is_active,
					'relationship', r.relationship,
					'share_percentage', r.share_percentage
				)) FILTER (WHERE r.role_id IS NOT NULL),
				'[]'
			) AS roles`

			joins += `
			LEFT JOIN customer_core.customer_role r
			ON cm.customer_id = r.customer_id`
		*/
	} else {
		selectFields += `, '[]' AS roles`
	}

	// -----------------------------
	// EMPLOYMENT (1:1)
	// -----------------------------
	if hasSection(sections, "employment") {
		selectFields += `,
		(
			SELECT jsonb_build_object(
				'employment_id', e.employment_id,
				'occupation', e.occupation,
				'pao_ddo_code', e.pao_ddo_code,
				'organization', e.organization,
				'designation', e.designation,
				'date_of_entry', e.date_of_entry,
				'superior_designation', e.superior_designation,
				'monthly_income', e.monthly_income,
				'qualification', e.qualification,
				'is_active', e.is_active
			)
			FROM customer_core.customer_employment e
			WHERE e.customer_id = cm.customer_id
			ORDER BY e.employment_id
			LIMIT 1
		) AS employment`
	} else {
		selectFields += `, NULL AS employment`
	}

	// -----------------------------
	// ADDITIONAL INFO (1:1)
	// -----------------------------
	// customer_additional_info table removed — always return NULL additional_info.
	if hasSection(sections, "additional") {
		selectFields += `, NULL AS additional_info`
		/*
			selectFields += `,
			(
				jsonb_agg(
					jsonb_build_object(
						'marks_of_id_1', ai.marks_of_id_1,
						'marks_of_id_2', ai.marks_of_id_2,
						'num_children', ai.num_children,
						'date_last_delivery', ai.date_last_delivery,
						'expected_month_of_delivery', ai.expected_month_of_delivery,
						'mothers_name', ai.mothers_name,
						'parents_policy_number', ai.parents_policy_number,
						'age_proof_type', ai.age_proof_type,
						'policy_taken_under', ai.policy_taken_under,
						'huf_details', ai.huf_details,
						'mwpa_details', ai.mwpa_details
					)
				) FILTER (WHERE ai.customer_id IS NOT NULL)
			)->0 AS additional_info`

			joins += `
			LEFT JOIN customer_core.customer_additional_info ai
			ON cm.customer_id = ai.customer_id`
		*/
	} else {
		selectFields += `, NULL AS additional_info`
	}

	// -----------------------------
	// FINAL QUERY
	// -----------------------------
	query := fmt.Sprintf(`
		SELECT %s
		FROM customer_core.customer_master cm
		%s
		WHERE %s
	`, selectFields, joins, whereClause)

	// -----------------------------
	// EXECUTION (same as your code)
	// -----------------------------
	type rowStruct struct {
		CustomerID     string
		CustomerNumber string
		FirstName      string
		MiddleName     *string
		LastName       string
		DOB            time.Time
		Gender         string

		Nationality string
		// CountryOfResidence string
		MaritalStatus       *string
		Salutation          *string
		FatherName          *string
		HusbandName         *string
		InsuredProposerSame bool

		// AadhaarMasked *string
		// PANNumber     *string
		EIAID      *string
		CKYCNumber *string
		GCIFId     *string

		KYCStatus *string
		KYCLevel  *string
		AMLStatus *string
		FraudFlag *string
		Status    string

		CreatedAt time.Time
		UpdatedAt time.Time

		Addresses      []byte
		Contacts       []byte
		BankAccounts   []byte
		Roles          []byte
		Employment     []byte
		AdditionalInfo []byte
		PolicyDetails  []byte
	}

	var row rowStruct

	err := r.db.Pool.QueryRow(cCtx, query, args...).Scan(
		&row.CustomerID,
		&row.CustomerNumber,
		&row.FirstName,
		&row.MiddleName,
		&row.LastName,
		&row.DOB,
		&row.Gender,
		&row.Nationality,
		// &row.CountryOfResidence,
		&row.MaritalStatus,
		&row.Salutation,
		&row.FatherName,
		&row.HusbandName,
		&row.InsuredProposerSame,
		// &row.AadhaarMasked,
		// &row.PANNumber,
		&row.EIAID,
		&row.CKYCNumber,
		&row.GCIFId,
		&row.KYCStatus,
		&row.KYCLevel,
		&row.AMLStatus,
		&row.FraudFlag,
		&row.Status,
		&row.CreatedAt,
		&row.UpdatedAt,
		&row.Addresses,
		&row.Contacts,
		&row.BankAccounts,
		&row.PolicyDetails,
		&row.Roles,
		&row.Employment,
		&row.AdditionalInfo,
	)

	if err != nil {
		if err == pgx.ErrNoRows {
			return nil, fmt.Errorf("CUSTOMER_NOT_FOUND")
		}
		return nil, err
	}

	// Unmarshal safely
	var addresses []dto.AddressOut
	var contacts []dto.ContactOut
	var bankAccounts []dto.BankAccountOut
	var policies []dto.PolicyOut
	var roles []dto.RoleOut

	var employment *dto.EmploymentOut
	var additional *dto.AdditionalInfoOut

	json.Unmarshal(row.Addresses, &addresses)
	json.Unmarshal(row.Contacts, &contacts)
	json.Unmarshal(row.BankAccounts, &bankAccounts)
	json.Unmarshal(row.PolicyDetails, &policies)
	json.Unmarshal(row.Roles, &roles)

	if row.Employment != nil {
		var e dto.EmploymentOut
		if err := json.Unmarshal(row.Employment, &e); err == nil {
			employment = &e
		}
	}

	if row.AdditionalInfo != nil {
		var a dto.AdditionalInfoOut
		if err := json.Unmarshal(row.AdditionalInfo, &a); err == nil {
			additional = &a
		}
	}

	return &dto.CustomerGetOutput{
		CustomerID:     row.CustomerID,
		CustomerNumber: row.CustomerNumber,

		Identity: dto.CustomerIdentityOut{
			FirstName:           row.FirstName,
			MiddleName:          ptrStr(row.MiddleName),
			LastName:            row.LastName,
			DOB:                 row.DOB.Format("2006-01-02"),
			Gender:              row.Gender,
			Nationality:         row.Nationality,
			MaritalStatus:       ptrStr(row.MaritalStatus),
			Salutation:          ptrStr(row.Salutation),
			FatherName:          ptrStr(row.FatherName),
			HusbandName:         ptrStr(row.HusbandName),
			InsuredProposerSame: row.InsuredProposerSame,
			// AadhaarMasked: ptrStr(row.AadhaarMasked),
			// PANNumber: ptrStr(row.PANNumber),
			EIAID:      ptrStr(row.EIAID),
			CKYCNumber: ptrStr(row.CKYCNumber),
			GCIFId:     ptrStr(row.GCIFId),
		},

		Addresses:    addresses,
		Contacts:     contacts,
		BankAccounts: bankAccounts,
		Policies:     policies,
		Roles:        roles,

		Employment:     employment,
		AdditionalInfo: additional,

		Status:    row.Status,
		CreatedAt: row.CreatedAt.Format("2006-01-02 15:04:05"),
		UpdatedAt: row.UpdatedAt.Format("2006-01-02 15:04:05"),
	}, nil
}

func (r *CustomerRepository) GetByID(ctx context.Context, customerID string, sections []string) (*dto.CustomerGetOutput, error) {
	return r.getCustomer(ctx, "cm.customer_id = $1", sections, customerID)
}

func (r *CustomerRepository) GetByNumber(ctx context.Context, customerNumber string, sections []string) (*dto.CustomerGetOutput, error) {
	return r.getCustomer(ctx, "cm.customer_number = $1", sections, customerNumber)
}

func (r *CustomerRepository) Search(ctx context.Context, query string, filters map[string]string, page, pageSize int) ([]domain.CustomerMaster, int, error) {
	cCtx, cancel := context.WithTimeout(ctx, r.cfg.GetDuration("db.QueryTimeoutMed"))
	defer cancel()

	q := dblib.Psql.Select("customer_id", "customer_number", "first_name", "middle_name", "COALESCE(last_name, '') AS last_name",
		"date_of_birth", "gender", "nationality", "marital_status",
		"salutation", "father_name", "husband_name", "is_insured_proposer_same",
		"eia_id", "ckyc_number", "gcif_id",
		"kyc_status", "kyc_level", "aml_status", "fraud_flag", "status",
		"created_at", "updated_at").
		From("customer_core.customer_master")

	if query != "" {
		fullName := "first_name || ' ' || COALESCE(middle_name, '') || ' ' || COALESCE(last_name, '')"
		sim := trgmSimilarityFuncOrDefault(cCtx, r.db) // schema-qualified, see trgm.go
		q = q.Where(sq.Expr(sim+"("+fullName+", ?) > 0.3", query)).
			OrderByClause(sim+"("+fullName+", ?) DESC", query)
	}

	for key, value := range filters {
		q = q.Where(sq.Eq{key: value})
	}

	if pageSize > 0 {
		offset := (page - 1) * pageSize
		q = q.Limit(uint64(pageSize)).Offset(uint64(offset))
	}

	customers, err := dblib.SelectRows(cCtx, r.db, q, pgx.RowToStructByNameLax[domain.CustomerMaster])
	if err != nil {
		return nil, 0, err
	}

	countQ := dblib.Psql.Select("COUNT(*)").From("customer_core.customer_master")
	for key, value := range filters {
		countQ = countQ.Where(sq.Eq{key: value})
	}

	var total int
	countRow, args, err := countQ.ToSql()
	if err != nil {
		return customers, 0, err
	}
	err = r.db.Pool.QueryRow(cCtx, countRow, args...).Scan(&total)

	return customers, total, err
}

func (r *CustomerRepository) Exists(ctx context.Context, lookupBy, value string) (bool, string, string, error) {
	cCtx, cancel := context.WithTimeout(ctx, r.cfg.GetDuration("db.QueryTimeoutLow"))
	defer cancel()

	q := dblib.Psql.Select("customer_id", "customer_number").
		From("customer_core.customer_master").
		Where(sq.Eq{lookupBy: value})

	type result struct {
		CustomerID     string `db:"customer_id"`
		CustomerNumber string `db:"customer_number"`
	}

	res, ok, err := dblib.SelectOneOK(cCtx, r.db, q, pgx.RowToStructByName[result])
	if err != nil {
		return false, "", "", err
	}

	if !ok {
		return false, "", "", nil
	}

	return true, res.CustomerID, res.CustomerNumber, nil
}

// GetCustomerIDByReferenceKey returns the customer_id that currently owns the
// given eKYC reference_key. It returns 0 when the reference_key is not assigned
// to any customer yet. Used to prevent re-using a reference_key across customers.
func (r *CustomerRepository) GetCustomerIDByReferenceKey(ctx context.Context, referenceKey string) (int64, error) {
	cCtx, cancel := context.WithTimeout(ctx, r.cfg.GetDuration("db.QueryTimeoutLow"))
	defer cancel()

	if referenceKey == "" {
		return 0, nil
	}

	q := dblib.Psql.Select("customer_id").
		From("customer_core.customer_identity").
		Where(sq.Eq{"reference_key": referenceKey}).
		Limit(1)

	type result struct {
		CustomerID int64 `db:"customer_id"`
	}

	res, ok, err := dblib.SelectOneOK(cCtx, r.db, q, pgx.RowToStructByName[result])
	if err != nil {
		return 0, err
	}
	if !ok {
		return 0, nil
	}

	return res.CustomerID, nil
}

// GetCustomerIDByMobile returns the customer_id for a given mobile number
func (r *CustomerRepository) GetCustomerIDByMobile(ctx context.Context, mobileNumber string) (int64, error) {
	cCtx, cancel := context.WithTimeout(ctx, r.cfg.GetDuration("db.QueryTimeoutLow"))
	defer cancel()

	q := dblib.Psql.Select("customer_id").
		From("customer_core.customer_contact").
		Where(sq.Eq{"contact_value": mobileNumber, "contact_type": "MOBILE", "isactive": true}).
		Limit(1)

	type result struct {
		CustomerID int64 `db:"customer_id"`
	}

	res, ok, err := dblib.SelectOneOK(cCtx, r.db, q, pgx.RowToStructByName[result])
	if err != nil {
		return 0, err
	}
	if !ok {
		return 0, pgx.ErrNoRows
	}

	return res.CustomerID, nil
}

// GetCustomerIDsByPAN returns all customer IDs associated with a PAN.
func (r *CustomerRepository) GetCustomerIDsByPAN(
	ctx context.Context,
	panHash string,
) ([]int64, error) {
	cCtx, cancel := context.WithTimeout(
		ctx,
		r.cfg.GetDuration("db.QueryTimeoutLow"),
	)
	defer cancel()

	q := dblib.Psql.
		Select("DISTINCT customer_id").
		From("customer_core.customer_identity").
		Where(
			sq.Eq{"pan_hash": panHash},
		).
		OrderBy("customer_id")

	sqlQuery, args, err := q.ToSql()
	if err != nil {
		return nil, err
	}

	rows, err := r.db.Query(cCtx, sqlQuery, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	customerIDs := make([]int64, 0)

	for rows.Next() {
		var customerID int64

		if err := rows.Scan(&customerID); err != nil {
			return nil, err
		}

		customerIDs = append(customerIDs, customerID)
	}

	if err := rows.Err(); err != nil {
		return nil, err
	}

	return customerIDs, nil
}

// CustomerSearchCriteria defines the search parameters for finding customers
type CustomerSearchCriteria struct {
	CustomerID int64
	Mobile     string
	Email      string
	PAN        string
	Aadhaar    string
	FirstName  string
	LastName   string
	FullName   string
	DOB        string
}

// GetCustomerIDByEmail returns the customer_id for a given email address
func (r *CustomerRepository) GetCustomerIDByEmail(ctx context.Context, email string) (int64, error) {
	cCtx, cancel := context.WithTimeout(ctx, r.cfg.GetDuration("db.QueryTimeoutLow"))
	defer cancel()

	q := dblib.Psql.Select("customer_id").
		From("customer_core.customer_contact").
		Where(sq.And{
			sq.Expr("LOWER(contact_value) = LOWER(?)", strings.TrimSpace(email)),
			sq.Eq{"contact_type": "EMAIL", "isactive": true},
		}).
		Limit(1)

	type result struct {
		CustomerID int64 `db:"customer_id"`
	}

	res, ok, err := dblib.SelectOneOK(cCtx, r.db, q, pgx.RowToStructByName[result])
	if err != nil {
		return 0, err
	}
	if !ok {
		return 0, pgx.ErrNoRows
	}

	return res.CustomerID, nil
}

// GetCustomerIDsByAadhaar returns all customer IDs associated with an Aadhaar.
func (r *CustomerRepository) GetCustomerIDsByAadhaar(
	ctx context.Context,
	aadhaarHash string,
	aadhaarNumber string,
) ([]int64, error) {
	cCtx, cancel := context.WithTimeout(
		ctx,
		r.cfg.GetDuration("db.QueryTimeoutLow"),
	)
	defer cancel()

	orCond := sq.Or{sq.Eq{"aadhaar_hash": aadhaarHash}}
	if aadhaarNumber != "" {
		orCond = append(orCond, sq.Eq{"reference_key": aadhaarNumber})
	}

	q := dblib.Psql.
		Select("DISTINCT customer_id").
		From("customer_core.customer_identity").
		Where(orCond).
		OrderBy("customer_id")

	sqlQuery, args, err := q.ToSql()
	if err != nil {
		return nil, err
	}

	rows, err := r.db.Query(cCtx, sqlQuery, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	customerIDs := make([]int64, 0)
	for rows.Next() {
		var customerID int64
		if err := rows.Scan(&customerID); err != nil {
			return nil, err
		}
		customerIDs = append(customerIDs, customerID)
	}

	if err := rows.Err(); err != nil {
		return nil, err
	}

	return customerIDs, nil
}

// SearchCustomerIDs performs multi-criteria search to find matching customer IDs.
func (r *CustomerRepository) SearchCustomerIDs(
	ctx context.Context,
	criteria CustomerSearchCriteria,
) ([]int64, error) {
	cCtx, cancel := context.WithTimeout(
		ctx,
		r.cfg.GetDuration("db.QueryTimeoutMed"),
	)
	defer cancel()

	var candidateMap map[int64]int
	criteriaCount := 0

	addMatches := func(ids []int64) {
		if candidateMap == nil {
			candidateMap = make(map[int64]int)
			for _, id := range ids {
				candidateMap[id] = 1
			}
		} else {
			for _, id := range ids {
				if _, exists := candidateMap[id]; exists {
					candidateMap[id]++
				}
			}
		}
		criteriaCount++
	}

	// 0. Search by Customer ID
	if criteria.CustomerID > 0 {
		var ids []int64
		q := dblib.Psql.
			Select("DISTINCT customer_id").
			From("customer_core.customer_master").
			Where(sq.Eq{"customer_id": criteria.CustomerID})

		sqlQuery, args, err := q.ToSql()
		if err == nil {
			rows, qErr := r.db.Query(cCtx, sqlQuery, args...)
			if qErr == nil {
				for rows.Next() {
					var id int64
					if err := rows.Scan(&id); err == nil {
						ids = append(ids, id)
					}
				}
				rows.Close()
			}
		}
		addMatches(ids)
	}

	// 1. Search by Mobile
	if criteria.Mobile != "" {
		mobile := strings.TrimSpace(criteria.Mobile)
		var ids []int64
		q := dblib.Psql.
			Select("DISTINCT customer_id").
			From("customer_core.customer_contact").
			Where(sq.Eq{"contact_value": mobile, "contact_type": "MOBILE", "isactive": true})

		sqlQuery, args, err := q.ToSql()
		if err == nil {
			rows, qErr := r.db.Query(cCtx, sqlQuery, args...)
			if qErr == nil {
				for rows.Next() {
					var id int64
					if err := rows.Scan(&id); err == nil {
						ids = append(ids, id)
					}
				}
				rows.Close()
			}
		}
		addMatches(ids)
	}

	// 2. Search by Email
	if criteria.Email != "" {
		email := strings.TrimSpace(criteria.Email)
		var ids []int64
		q := dblib.Psql.
			Select("DISTINCT customer_id").
			From("customer_core.customer_contact").
			Where(sq.And{
				sq.Expr("LOWER(contact_value) = LOWER(?)", email),
				sq.Eq{"contact_type": "EMAIL", "isactive": true},
			})

		sqlQuery, args, err := q.ToSql()
		if err == nil {
			rows, qErr := r.db.Query(cCtx, sqlQuery, args...)
			if qErr == nil {
				for rows.Next() {
					var id int64
					if err := rows.Scan(&id); err == nil {
						ids = append(ids, id)
					}
				}
				rows.Close()
			}
		}
		addMatches(ids)
	}

	// 3. Search by PAN
	if criteria.PAN != "" {
		cleanPAN := strings.ToUpper(strings.TrimSpace(criteria.PAN))
		panHash := utils.HashValue(cleanPAN)
		var ids []int64
		q := dblib.Psql.
			Select("DISTINCT customer_id").
			From("customer_core.customer_identity").
			Where(sq.Or{
				sq.Eq{"pan_hash": panHash},
				sq.Eq{"pan_hash": cleanPAN},
				// Rows whose hash was never populated: compare the stored value
				// directly so idx_customer_identity_pan_nohash (partial, on the raw
				// column) applies. The old UPPER(encode(...)) form matched no index,
				// so the whole OR fell back to a full table scan on every call.
				// PANs are stored upper-cased, so no UPPER() is needed.
				sq.Expr("(pan_hash IS NULL AND pan_encrypted IS NOT NULL AND pan_encrypted = convert_to(?::text, 'UTF8'))", cleanPAN),
			})

		sqlQuery, args, err := q.ToSql()
		if err == nil {
			rows, qErr := r.db.Query(cCtx, sqlQuery, args...)
			if qErr == nil {
				for rows.Next() {
					var id int64
					if err := rows.Scan(&id); err == nil {
						ids = append(ids, id)
					}
				}
				rows.Close()
			}
		}
		addMatches(ids)
	}

	// 4. Search by Aadhaar
	if criteria.Aadhaar != "" {
		cleanAadhaar := strings.ReplaceAll(strings.ReplaceAll(strings.TrimSpace(criteria.Aadhaar), " ", ""), "-", "")
		aadhaarHash := utils.HashValue(cleanAadhaar)
		var ids []int64
		q := dblib.Psql.
			Select("DISTINCT customer_id").
			From("customer_core.customer_identity").
			Where(sq.Or{
				sq.Eq{"aadhaar_hash": aadhaarHash},
				sq.Eq{"aadhaar_hash": cleanAadhaar},
				sq.Eq{"reference_key": cleanAadhaar},
				// Rows whose hash was never populated: compare the stored value
				// directly so idx_customer_identity_aadhaar_nohash (partial, on the
				// raw column) applies. The old encode(...) form matched no index, so
				// the whole OR fell back to a full table scan on every call.
				sq.Expr("(aadhaar_hash IS NULL AND aadhaar_encrypted IS NOT NULL AND aadhaar_encrypted = convert_to(?::text, 'UTF8'))", cleanAadhaar),
			})

		sqlQuery, args, err := q.ToSql()
		if err == nil {
			rows, qErr := r.db.Query(cCtx, sqlQuery, args...)
			if qErr == nil {
				for rows.Next() {
					var id int64
					if err := rows.Scan(&id); err == nil {
						ids = append(ids, id)
					}
				}
				rows.Close()
			}
		}
		addMatches(ids)
	}

	// 5. Search by Name and/or DOB
	if criteria.DOB != "" || criteria.FirstName != "" || criteria.FullName != "" {
		dob := strings.TrimSpace(criteria.DOB)
		firstName := strings.TrimSpace(criteria.FirstName)
		lastName := strings.TrimSpace(criteria.LastName)
		fullName := strings.TrimSpace(criteria.FullName)
		if fullName == "" && (firstName != "" || lastName != "") {
			fullName = strings.TrimSpace(firstName + " " + lastName)
		}

		sim := trgmSimilarityFuncOrDefault(cCtx, r.db) // schema-qualified, see trgm.go
		var ids []int64
		var whereClause sq.Sqlizer

		if dob != "" && (firstName != "" || fullName != "") {
			// Name + DOB combined
			if firstName != "" && lastName != "" {
				whereClause = sq.And{
					sq.Expr("cm.date_of_birth = ?::date", dob),
					sq.Or{
						sq.And{
							sq.Expr("LOWER(TRIM(cm.first_name)) = LOWER(?)", firstName),
							sq.Expr("LOWER(TRIM(COALESCE(cm.last_name, ''))) = LOWER(?)", lastName),
						},
						sq.Expr("LOWER(TRIM(cm.first_name || ' ' || COALESCE(cm.last_name, ''))) = LOWER(?)", fullName),
						sq.Expr(sim+"(LOWER(TRIM(cm.first_name || ' ' || COALESCE(cm.last_name, ''))), LOWER(?)) > 0.4", fullName),
					},
				}
			} else if firstName != "" {
				whereClause = sq.And{
					sq.Expr("cm.date_of_birth = ?::date", dob),
					sq.Or{
						sq.Expr("LOWER(TRIM(cm.first_name)) = LOWER(?)", firstName),
						sq.Expr("LOWER(TRIM(cm.first_name || ' ' || COALESCE(cm.last_name, ''))) = LOWER(?)", fullName),
						sq.Expr(sim+"(LOWER(TRIM(cm.first_name || ' ' || COALESCE(cm.last_name, ''))), LOWER(?)) > 0.4", fullName),
					},
				}
			} else {
				whereClause = sq.And{
					sq.Expr("cm.date_of_birth = ?::date", dob),
					sq.Or{
						sq.Expr("LOWER(TRIM(cm.first_name || ' ' || COALESCE(cm.last_name, ''))) = LOWER(?)", fullName),
						sq.Expr(sim+"(LOWER(TRIM(cm.first_name || ' ' || COALESCE(cm.last_name, ''))), LOWER(?)) > 0.4", fullName),
					},
				}
			}
		} else if dob != "" {
			// DOB only
			whereClause = sq.Expr("cm.date_of_birth = ?::date", dob)
		} else {
			// Name only
			if firstName != "" && lastName != "" {
				whereClause = sq.Or{
					sq.And{
						sq.Expr("LOWER(TRIM(cm.first_name)) = LOWER(?)", firstName),
						sq.Expr("LOWER(TRIM(COALESCE(cm.last_name, ''))) = LOWER(?)", lastName),
					},
					sq.Expr("LOWER(TRIM(cm.first_name || ' ' || COALESCE(cm.last_name, ''))) = LOWER(?)", fullName),
					sq.Expr(sim+"(LOWER(TRIM(cm.first_name || ' ' || COALESCE(cm.last_name, ''))), LOWER(?)) > 0.4", fullName),
				}
			} else if firstName != "" {
				whereClause = sq.Or{
					sq.Expr("LOWER(TRIM(cm.first_name)) = LOWER(?)", firstName),
					sq.Expr("LOWER(TRIM(cm.first_name || ' ' || COALESCE(cm.last_name, ''))) = LOWER(?)", fullName),
					sq.Expr(sim+"(LOWER(TRIM(cm.first_name || ' ' || COALESCE(cm.last_name, ''))), LOWER(?)) > 0.4", fullName),
				}
			} else {
				whereClause = sq.Or{
					sq.Expr("LOWER(TRIM(cm.first_name || ' ' || COALESCE(cm.last_name, ''))) = LOWER(?)", fullName),
					sq.Expr(sim+"(LOWER(TRIM(cm.first_name || ' ' || COALESCE(cm.last_name, ''))), LOWER(?)) > 0.4", fullName),
				}
			}
		}

		q := dblib.Psql.
			Select("DISTINCT cm.customer_id").
			From("customer_core.customer_master cm").
			Where(whereClause)

		sqlQuery, args, err := q.ToSql()
		if err == nil {
			rows, qErr := r.db.Query(cCtx, sqlQuery, args...)
			if qErr == nil {
				for rows.Next() {
					var id int64
					if err := rows.Scan(&id); err == nil {
						ids = append(ids, id)
					}
				}
				rows.Close()
			}
		}
		addMatches(ids)
	}

	if criteriaCount == 0 || candidateMap == nil {
		return nil, nil
	}

	// Filter customers that matched all provided criteria (intersection)
	var finalIDs []int64
	for id, count := range candidateMap {
		if count == criteriaCount {
			finalIDs = append(finalIDs, id)
		}
	}

	// If no exact intersection found (e.g. slight mismatch in secondary field), fallback to highest count matches
	if len(finalIDs) == 0 && criteriaCount > 1 {
		highestCount := 0
		for _, count := range candidateMap {
			if count > highestCount {
				highestCount = count
			}
		}
		if highestCount > 0 {
			for id, count := range candidateMap {
				if count == highestCount {
					finalIDs = append(finalIDs, id)
				}
			}
		}
	}

	return finalIDs, nil
}

func (r *CustomerRepository) BulkLookup(ctx context.Context, customerIDs []string) ([]domain.CustomerMaster, error) {
	cCtx, cancel := context.WithTimeout(ctx, r.cfg.GetDuration("db.QueryTimeoutMed"))
	defer cancel()

	q := dblib.Psql.Select("customer_id", "customer_number", "first_name", "middle_name", "COALESCE(last_name, '') AS last_name",
		"date_of_birth", "gender", "created_at", "updated_at").
		From("customer_core.customer_master").
		Where(sq.Eq{"customer_id": customerIDs})

	return dblib.SelectRows(cCtx, r.db, q, pgx.RowToStructByNameLax[domain.CustomerMaster])
}

func (r *CustomerRepository) UpdateIdentity(ctx context.Context, customerID string, fields map[string]interface{}, version int) (int, error) {
	cCtx, cancel := context.WithTimeout(ctx, r.cfg.GetDuration("db.QueryTimeoutLow"))
	defer cancel()

	upd := dblib.Psql.Update("customer_core.customer_master").
		Set("updated_at", sq.Expr("NOW()")).
		Set("version_id", sq.Expr("version + 1")).
		Where(sq.Eq{"customer_id": customerID, "version_id": version})

	for key, val := range fields {
		upd = upd.Set(key, val)
	}

	upd = upd.Suffix("RETURNING version_id")

	var newVersion int
	sql, args, err := upd.ToSql()
	if err != nil {
		return 0, err
	}

	err = r.db.Pool.QueryRow(cCtx, sql, args...).Scan(&newVersion)
	if err == pgx.ErrNoRows {
		return 0, fmt.Errorf("OPTIMISTIC_LOCK_CONFLICT")
	}

	return newVersion, err
}

func (r *CustomerRepository) UpdateDocRefs(ctx context.Context, customerID string, docs dto.CustomerUpdateDocRefsInput) (*dto.CustomerUpdateDocRefsOutput, error) {
	cCtx, cancel := context.WithTimeout(ctx, r.cfg.GetDuration("db.QueryTimeoutLow"))
	defer cancel()

	upd := dblib.Psql.Update("customer_core.customer_master").
		Set("updated_at", sq.Expr("NOW()")).
		Where(sq.Eq{"customer_id": customerID})

	if docs.AadhaarMasked != "" {
		upd = upd.Set("aadhaar_masked", docs.AadhaarMasked)
	}
	if docs.PANNumber != "" {
		upd = upd.Set("pan_number", docs.PANNumber)
	}
	if docs.EIAID != "" {
		upd = upd.Set("eia_id", docs.EIAID)
	}
	if docs.CKYCNumber != "" {
		upd = upd.Set("ckyc_number", docs.CKYCNumber)
	}
	if docs.GCIFId != "" {
		upd = upd.Set("gcif_id", docs.GCIFId)
	}
	upd = upd.Suffix("RETURNING updated_at")

	sql, args, err := upd.ToSql()
	if err != nil {
		return nil, err
	}

	var updatedAt time.Time
	err = r.db.Pool.QueryRow(cCtx, sql, args...).Scan(&updatedAt)
	if err == pgx.ErrNoRows {
		return nil, temporal.NewNonRetryableApplicationError(
			"CUSTOMER_NOT_FOUND",
			"CustomerNotFound",
			err,
		)
	}
	if err != nil {
		return nil, err
	}

	return &dto.CustomerUpdateDocRefsOutput{
		CustomerID: customerID,
		UpdatedAt:  updatedAt.Format(time.RFC3339),
	}, nil
}

func (r *CustomerRepository) UpdateKYCStatus(ctx context.Context, customerID, status, level string) error {
	cCtx, cancel := context.WithTimeout(ctx, r.cfg.GetDuration("db.QueryTimeoutLow"))
	defer cancel()

	upd := dblib.Psql.Update("customer_core.customer_master").
		Set("kyc_status", status).
		Set("updated_at", sq.Expr("NOW()")).
		Where(sq.Eq{"customer_id": customerID})

	if level != "" {
		upd = upd.Set("kyc_level", level)
	}

	_, err := dblib.Update(cCtx, r.db, upd)
	return err
}

func (r *CustomerRepository) UpdateAMLStatus(ctx context.Context, customerID, status string) error {
	cCtx, cancel := context.WithTimeout(ctx, r.cfg.GetDuration("db.QueryTimeoutLow"))
	defer cancel()

	upd := dblib.Psql.Update("customer_core.customer_master").
		Set("aml_status", status).
		Set("updated_at", sq.Expr("NOW()")).
		Where(sq.Eq{"customer_id": customerID})

	_, err := dblib.Update(cCtx, r.db, upd)
	return err
}

func (r *CustomerRepository) UpdateFraudFlag(ctx context.Context, customerID, flag string) error {
	cCtx, cancel := context.WithTimeout(ctx, r.cfg.GetDuration("db.QueryTimeoutLow"))
	defer cancel()

	upd := dblib.Psql.Update("customer_core.customer_master").
		Set("fraud_flag", flag).
		Set("updated_at", sq.Expr("NOW()")).
		Where(sq.Eq{"customer_id": customerID})

	_, err := dblib.Update(cCtx, r.db, upd)
	return err
}

func defaultStr(val, def string) string {
	if val == "" {
		return def
	}
	return val
}

func ptrStr(val *string) string {
	if val == nil {
		return ""
	}
	return *val
}

// func GenerateUUIDv7() string {
// 	return uuid.NewString()
// }

// [BR-CUST-006] CreateWithSequence combines sequence claim and customer creation in single batch
// func (r *CustomerRepository) CreateWithSequence(ctx context.Context, input dto.CustomerCreateInput, customerID string) (string, error) {
// 	cCtx, cancel := context.WithTimeout(ctx, r.cfg.GetDuration("db.QueryTimeoutMed"))
// 	defer cancel()

// 	if input.ProductType != "PLI" && input.ProductType != "RPLI" {
// 		return "", fmt.Errorf("INVALID_PRODUCT_TYPE: %s", input.ProductType)
// 	}

// 	batch := &pgx.Batch{}

// 	dob, _ := time.Parse("2006-01-02", input.Identity.DOB)

// 	// [BR-CUST-006] CTE combines sequence claim and customer insert in single query
// 	insertMasterQuery :=
// 	// WITH claimed_seq AS (
// 	// 	UPDATE customer_id_sequence
// 	// 	SET current_value = current_value + 1
// 	// 	WHERE product_type = $1
// 	// 	RETURNING current_value, series_prefix
// 	// ) KSSV20022026
// 	`INSERT INTO customer_master (
// 		 first_name, middle_name, last_name,
// 		dob, gender, nationality, country_of_residence, marital_status,
// 		salutation, father_name, husband_name, is_insured_proposer_same,
// 		aadhaar_masked, pan_number, eia_id, ckyc_number, gcif_id
// 	)
// 	SELECT
// 		$3::text, $4::text, $5::text, $6::date, $7::text, $8::text, $9::text, $10::text,
// 		$11::text, $12::text, $13::text, $14::boolean, $15::text, $16::text, $17::text,
// 		$18::text, $19::text
// 	FROM claimed_seq c
// 	RETURNING customer_id`

// 	aadhaarMasked := ""
// 	panNumber := ""
// 	eiaID := ""
// 	ckycNumber := ""
// 	gcifID := ""
// 	if input.Documents != nil {
// 		aadhaarMasked = input.Documents.AadhaarMasked
// 		panNumber = input.Documents.PANNumber
// 		eiaID = input.Documents.EIAID
// 		ckycNumber = input.Documents.CKYCNumber
// 		gcifID = input.Documents.GCIFId
// 	}

// 	args := []interface{}{
// 		input.ProductType,
// 		customerID,
// 		input.Identity.FirstName,
// 		dblib.NullString(input.Identity.MiddleName),
// 		input.Identity.LastName,
// 		dob,
// 		input.Identity.Gender,
// 		defaultStr(input.Identity.Nationality, "INDIAN"),
// 		defaultStr(input.Identity.CountryOfResidence, "INDIA"),
// 		dblib.NullString(input.Identity.MaritalStatus),
// 		dblib.NullString(input.Identity.Salutation),
// 		dblib.NullString(input.Identity.FatherName),
// 		dblib.NullString(input.Identity.HusbandName),
// 		input.Identity.InsuredProposerSame,
// 		dblib.NullString(aadhaarMasked),
// 		dblib.NullString(panNumber),
// 		dblib.NullString(eiaID),
// 		dblib.NullString(ckycNumber),
// 		dblib.NullString(gcifID),
// 	}

// 	var customerNumber string
// 	err := dblib.QueueReturnRowRaw(batch, insertMasterQuery, args, pgx.RowTo[string], &customerNumber)
// 	if err != nil {
// 		return "", fmt.Errorf("CUSTOMER_INSERT_QUEUED_FAILED: %w", err)
// 	}

// 	// Bulk insert addresses using unnest
// 	if len(input.Addresses) > 0 {
// 		addrTypes := make([]string, len(input.Addresses))
// 		line1s := make([]string, len(input.Addresses))
// 		line2s := make([]string, len(input.Addresses))
// 		villages := make([]string, len(input.Addresses))
// 		mandals := make([]string, len(input.Addresses))
// 		cities := make([]string, len(input.Addresses))
// 		districts := make([]string, len(input.Addresses))
// 		states := make([]string, len(input.Addresses))
// 		countries := make([]string, len(input.Addresses))
// 		pinCodes := make([]string, len(input.Addresses))

// 		for i, addr := range input.Addresses {
// 			addrTypes[i] = addr.AddressType
// 			line1s[i] = addr.Line1
// 			line2s[i] = addr.Line2
// 			villages[i] = addr.Village
// 			mandals[i] = addr.Mandal
// 			cities[i] = addr.City
// 			districts[i] = addr.District
// 			states[i] = addr.State
// 			countries[i] = addr.Country
// 			pinCodes[i] = addr.PinCode
// 		}

// 		insertAddrsQuery := `INSERT INTO customer_address (customer_id, address_type, line1, line2, village, mandal, city, district, state, country, pincode, is_active)
// 		SELECT $1, unnest($2::text[]), unnest($3::text[]), NULLIF(unnest($4::text[]), ''),
// 			   NULLIF(unnest($5::text[]), ''), NULLIF(unnest($6::text[]), ''), unnest($7::text[]),
// 			   unnest($8::text[]), unnest($9::text[]), unnest($10::text[]),
// 			   unnest($11::text[]), true`

// 		err := dblib.QueueExecRowRaw(batch, insertAddrsQuery,
// 			customerID, addrTypes, line1s, line2s, villages, mandals, cities, districts, states, countries, pinCodes,
// 		)
// 		if err != nil {
// 			return "", fmt.Errorf("ADDRESSES_QUEUED_FAILED: %w", err)
// 		}
// 	}

// 	// Bulk insert contacts using unnest
// 	if len(input.Contacts) > 0 {
// 		contactTypes := make([]string, len(input.Contacts))
// 		contactValues := make([]string, len(input.Contacts))
// 		isPrimaryFlags := make([]bool, len(input.Contacts))

// 		for i, contact := range input.Contacts {
// 			contactTypes[i] = contact.ContactType
// 			contactValues[i] = contact.ContactValue
// 			isPrimaryFlags[i] = contact.IsPrimary
// 		}

// 		insertContactsQuery := `INSERT INTO customer_contact (customer_id, contact_type, contact_value, is_primary)
// 		SELECT $1, unnest($2::text[]), unnest($3::text[]), unnest($4::boolean[])`

// 		err := dblib.QueueExecRowRaw(batch, insertContactsQuery,
// 			customerID, contactTypes, contactValues, isPrimaryFlags,
// 		)
// 		if err != nil {
// 			return "", fmt.Errorf("CONTACTS_QUEUED_FAILED: %w", err)
// 		}
// 	}

// 	// Employment insert (1-to-1)
// 	if input.Employment != nil {
// 		emp := input.Employment
// 		var dateOfEntry *time.Time
// 		if emp.DateOfEntry != "" {
// 			doe, _ := time.Parse("2006-01-02", emp.DateOfEntry)
// 			dateOfEntry = &doe
// 		}

// 		// CTE for upsert employment
// 		insertEmpQuery := `
// 		WITH emp_upsert AS (
// 			INSERT INTO customer_employment (
// 				customer_id, occupation, pao_ddo_code, organization, designation,
// 				date_of_entry, superior_designation, monthly_income, qualification
// 			)
// 			VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9)
// 			ON CONFLICT (customer_id) DO UPDATE SET
// 				occupation = EXCLUDED.occupation,
// 				pao_ddo_code = EXCLUDED.pao_ddo_code,
// 				organization = EXCLUDED.organization,
// 				designation = EXCLUDED.designation,
// 				date_of_entry = EXCLUDED.date_of_entry,
// 				superior_designation = EXCLUDED.superior_designation,
// 				monthly_income = EXCLUDED.monthly_income,
// 				qualification = EXCLUDED.qualification
// 			RETURNING *
// 		) SELECT * FROM emp_upsert`

// 		err := dblib.QueueExecRowRaw(batch, insertEmpQuery,
// 			customerID, emp.Occupation, dblib.NullString(emp.PAODDOCode),
// 			dblib.NullString(emp.Organization), dblib.NullString(emp.Designation),
// 			dateOfEntry, dblib.NullString(emp.SuperiorDesignation),
// 			dblib.NullFloat64(emp.MonthlyIncome), dblib.NullString(emp.Qualification),
// 		)
// 		if err != nil {
// 			return "", fmt.Errorf("EMPLOYMENT_QUEUED_FAILED: %w", err)
// 		}
// 	}

// 	// Bulk insert bank accounts using unnest
// 	if len(input.BankAccounts) > 0 {
// 		encryptedAccts := make([]string, len(input.BankAccounts))
// 		maskedAccts := make([]string, len(input.BankAccounts))
// 		ifscCodes := make([]string, len(input.BankAccounts))
// 		bankNames := make([]string, len(input.BankAccounts))
// 		branchNames := make([]string, len(input.BankAccounts))
// 		accountTypes := make([]string, len(input.BankAccounts))
// 		purposes := make([]string, len(input.BankAccounts))
// 		isPrimaryFlags := make([]bool, len(input.BankAccounts))

// 		for i, ba := range input.BankAccounts {
// 			encrypted, _ := encryptAccountNumber(ba.AccountNumber)
// 			masked := maskAccountNumber(ba.AccountNumber)
// 			encryptedAccts[i] = string(encrypted)
// 			maskedAccts[i] = masked
// 			ifscCodes[i] = ba.IFSCCode
// 			bankNames[i] = ba.BankName
// 			branchNames[i] = ba.BranchName
// 			accountTypes[i] = ba.AccountType
// 			purposes[i] = ba.Purpose
// 			isPrimaryFlags[i] = ba.IsPrimary
// 		}

// 		insertBanksQuery := `INSERT INTO customer_bank_account (customer_id, account_number_encrypted, account_number_masked, ifsc_code, bank_name, branch_name, account_type, purpose, is_primary)
// 		SELECT $1, unnest($2::text[]), unnest($3::text[]), unnest($4::text[]), unnest($5::text[]),
// 			   NULLIF(unnest($6::text[]), ''), unnest($7::text[]), unnest($8::text[]), unnest($9::boolean[])`

// 		err := dblib.QueueExecRowRaw(batch, insertBanksQuery,
// 			customerID, encryptedAccts, maskedAccts, ifscCodes, bankNames, branchNames, accountTypes, purposes, isPrimaryFlags,
// 		)
// 		if err != nil {
// 			return "", fmt.Errorf("BANK_ACCOUNTS_QUEUED_FAILED: %w", err)
// 		}
// 	}

// 	if input.AdditionalInfo != nil {
// 		ai := input.AdditionalInfo
// 		var dateLastDelivery *time.Time
// 		if ai.DateLastDelivery != "" {
// 			dld, _ := time.Parse("2006-01-02", ai.DateLastDelivery)
// 			dateLastDelivery = &dld
// 		}

// 		// CTE for upsert additional info
// 		insertAIQuery := `
// 		WITH ai_upsert AS (
// 			INSERT INTO customer_additional_info (
// 				customer_id, marks_of_id_1, marks_of_id_2, num_children,
// 				date_last_delivery, expected_month_of_delivery, mothers_name,
// 				parents_policy_number, age_proof_type, policy_taken_under,
// 				huf_details, mwpa_details
// 			)
// 			VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12)
// 			ON CONFLICT (customer_id) DO UPDATE SET
// 				marks_of_id_1 = EXCLUDED.marks_of_id_1,
// 				marks_of_id_2 = EXCLUDED.marks_of_id_2,
// 				num_children = EXCLUDED.num_children,
// 				date_last_delivery = EXCLUDED.date_last_delivery,
// 				expected_month_of_delivery = EXCLUDED.expected_month_of_delivery,
// 				mothers_name = EXCLUDED.mothers_name,
// 				parents_policy_number = EXCLUDED.parents_policy_number,
// 				age_proof_type = EXCLUDED.age_proof_type,
// 				policy_taken_under = EXCLUDED.policy_taken_under,
// 				huf_details = EXCLUDED.huf_details,
// 				mwpa_details = EXCLUDED.mwpa_details
// 			RETURNING *
// 		) SELECT * FROM ai_upsert`

// 		err := dblib.QueueExecRowRaw(batch, insertAIQuery,
// 			customerID, dblib.NullString(ai.MarksOfId1), dblib.NullString(ai.MarksOfId2),
// 			ai.NumChildren, dateLastDelivery, dblib.NullString(ai.ExpectedMonthOfDelivery),
// 			dblib.NullString(ai.MothersName), dblib.NullString(ai.ParentsPolicyNumber),
// 			dblib.NullString(ai.AgeProofType), dblib.NullString(ai.PolicyTakenUnder),
// 			dblib.NullString(ai.HUFDetails), dblib.NullString(ai.MWPADetails),
// 		)
// 		if err != nil {
// 			return "", fmt.Errorf("ADDITIONAL_INFO_QUEUED_FAILED: %w", err)
// 		}
// 	}

// 	// Bulk insert preferences using unnest
// 	if len(input.Preferences) > 0 {
// 		keys := make([]string, len(input.Preferences))
// 		values := make([]string, len(input.Preferences))

// 		for i, pref := range input.Preferences {
// 			keys[i] = pref.Key
// 			values[i] = pref.Value
// 		}

// 		insertPrefsQuery := `INSERT INTO customer_preference (customer_id, preference_key, preference_value)
// 		SELECT $1, unnest($2::text[]), unnest($3::text[])`

// 		err := dblib.QueueExecRowRaw(batch, insertPrefsQuery,
// 			customerID, keys, values,
// 		)
// 		if err != nil {
// 			return "", fmt.Errorf("PREFERENCES_QUEUED_FAILED: %w", err)
// 		}
// 	}

// 	// Execute the batch
// 	batchResults := r.db.SendBatch(cCtx, batch)
// 	defer batchResults.Close()

// 	err = batchResults.Close()
// 	if err != nil {
// 		return "", fmt.Errorf("CUSTOMER_CREATE_FAILED: %w", err)
// 	}

// 	if customerNumber == "" {
// 		return "", fmt.Errorf("CUSTOMER_CREATE_FAILED: %w", pgx.ErrNoRows)
// 	}

// 	return customerNumber, nil
// }

func (r *CustomerRepository) DeleteMasterByID(
	ctx context.Context,
	customerID int64,
) error {

	cCtx, cancel := context.WithTimeout(
		ctx,
		r.cfg.GetDuration("db.QueryTimeoutMed"),
	)
	defer cancel()

	childTables := []string{
		"customer_core.customer_identity",
		"customer_core.customer_address",
		"customer_core.customer_contact",
		"customer_core.customer_employment",
	}
	for _, tbl := range childTables {
		_, _ = r.db.Exec(cCtx, fmt.Sprintf("DELETE FROM %s WHERE customer_id = $1", tbl), customerID)
	}

	sql := `
		DELETE FROM customer_core.customer_master
		WHERE customer_id = $1
	`

	cmdTag, err := r.db.Exec(cCtx, sql, customerID)
	if err != nil {
		return fmt.Errorf("failed to delete customer master: %w", err)
	}

	if cmdTag.RowsAffected() == 0 {
		return fmt.Errorf("no customer found with id %d", customerID)
	}

	return nil
}

func NullInt64Ptr(v *int64) interface{} {
	if v == nil {
		return nil
	}
	return *v
}

func (r *CustomerRepository) FindByCustomerID(ctx context.Context, customerID int64) (domain.Customer, error) {
	timeout := r.cfg.GetDuration("db.QueryTimeoutLow")
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	query := dblib.Psql.
		Select("customer_id,COALESCE(customer_number, '') as customer_number,first_name,COALESCE(middle_name, '') as middle_name,COALESCE(last_name, '') as last_name,date_of_birth,gender,COALESCE(kyc_status::text, '') as kyc_status,customer_status").
		From("customer_core.customer_master").
		Where(sq.Eq{"customer_id": customerID, "customer_status": "ACTIVE"})

	row, err := dblib.SelectOne(ctx, r.db, query, pgx.RowToStructByName[domain.Customer])
	if err != nil {
		return domain.Customer{}, err
	}

	return row, nil
}

// GetRegisteredMobileEmail returns the mobile and e-mail the customer
// registered with on the customer portal, i.e. the active customer_contact rows
// flagged is_customer_registered = TRUE (set by MarkContactRegistered during
// /v1/customer/verify-otp). A value is "" when the customer has no registered
// contact of that type; non-registered contacts are never returned.
func (r *CustomerRepository) GetRegisteredMobileEmail(
	ctx context.Context, customerID int64,
) (mobile string, email string, err error) {
	timeout := r.cfg.GetDuration("db.QueryTimeoutLow")
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	query := `
		SELECT contact_type::text, contact_value
		FROM customer_core.customer_contact
		WHERE customer_id = $1
		  AND isactive = true
		  AND is_customer_registered = true
		  AND contact_type IN ('MOBILE', 'EMAIL')
		ORDER BY updated_at DESC
	`

	rows, err := r.db.Query(ctx, query, customerID)
	if err != nil {
		return "", "", err
	}
	defer rows.Close()

	for rows.Next() {
		var ctype, cval string
		if err := rows.Scan(&ctype, &cval); err != nil {
			return "", "", err
		}
		switch ctype {
		case "MOBILE":
			if mobile == "" {
				mobile = cval
			}
		case "EMAIL":
			if email == "" {
				email = cval
			}
		}
	}
	return mobile, email, rows.Err()
}

// IsKeycloakRegistered reports whether the customer has completed portal
// registration (customer_master.is_keycloak_registered = TRUE). It returns
// false and no error when the customer exists but has not registered yet.
func (r *CustomerRepository) IsKeycloakRegistered(
	ctx context.Context, customerID int64,
) (bool, error) {
	timeout := r.cfg.GetDuration("db.QueryTimeoutLow")
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	var registered bool
	err := r.db.QueryRow(ctx,
		`SELECT COALESCE(is_keycloak_registered, false)
		   FROM customer_core.customer_master
		  WHERE customer_id = $1`,
		customerID,
	).Scan(&registered)
	if err != nil {
		return false, err
	}
	return registered, nil
}

// SyncEmailContact corrects a data-sync discrepancy between the policy-
// management DB and customer_core.customer_contact: it deactivates any
// existing active EMAIL rows for the customer and inserts the validated
// address as a new active row, with change_reason recording the source of
// the correction. The whole operation runs in a single transaction.
func (r *CustomerRepository) SyncEmailContact(ctx context.Context, customerID int64, email string) error {
	const reason = "Data discrepancy: email synced from policy management"
	email = strings.TrimSpace(email)

	timeout := r.cfg.GetDuration("db.QueryTimeoutLow")
	tCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	tx, err := r.db.Begin(tCtx)
	if err != nil {
		return fmt.Errorf("SyncEmailContact: begin tx: %w", err)
	}
	defer tx.Rollback(tCtx)

	// Deactivate all existing active EMAIL rows for this customer, clearing
	// is_primary on them too so no inactive row is left flagged primary.
	_, err = tx.Exec(tCtx, `
		UPDATE customer_core.customer_contact
		   SET isactive      = false,
		       is_primary    = false,
		       change_reason = $2,
		       updated_by    = 0,
		       updated_at    = NOW()
		 WHERE customer_id   = $1
		   AND contact_type  = 'EMAIL'
		   AND isactive      = true
	`, customerID, reason)
	if err != nil {
		return fmt.Errorf("SyncEmailContact: deactivate old rows: %w", err)
	}

	// Insert the corrected e-mail as the new active, primary row.
	_, err = tx.Exec(tCtx, `
		INSERT INTO customer_core.customer_contact (
			customer_id, contact_type, contact_value,
			is_primary, isactive, change_reason,
			created_by, updated_by, created_at, updated_at
		) VALUES (
			$1, 'EMAIL', $2,
			true, true, $3,
			0, 0, NOW(), NOW()
		)
	`, customerID, email, reason)
	if err != nil {
		return fmt.Errorf("SyncEmailContact: insert new row: %w", err)
	}

	if err = tx.Commit(tCtx); err != nil {
		return fmt.Errorf("SyncEmailContact: commit: %w", err)
	}
	return nil
}

// IsEmailRegisteredByAnotherCustomer reports whether the given e-mail address
// is already registered (is_customer_registered = true) for a different
// customer_id in customer_core.customer_contact. Used as a pre-flight check
// before Keycloak account creation to surface duplicate-email conflicts with a
// clear message rather than a raw role-management 409.
func (r *CustomerRepository) IsEmailRegisteredByAnotherCustomer(
	ctx context.Context, customerID int64, email string,
) (bool, error) {
	timeout := r.cfg.GetDuration("db.QueryTimeoutLow")
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	var count int
	err := r.db.QueryRow(ctx,
		`SELECT COUNT(*)
		   FROM customer_core.customer_contact
		  WHERE contact_type         = 'EMAIL'
		    AND LOWER(contact_value) = LOWER($1)
		    AND is_customer_registered = true
		    AND isactive             = true
		    AND customer_id         <> $2`,
		email, customerID,
	).Scan(&count)
	if err != nil {
		return false, err
	}
	return count > 0, nil
}

// GetPrimaryMobileEmail returns the customer's mobile and email. It prefers the
// primary active contact for each type but falls back to the most recent active
// contact when no primary is flagged (is_primary defaults to false), so the
// profile API does not return blank values when contacts exist but aren't marked
// primary.
func (r *CustomerRepository) GetPrimaryMobileEmail(
	ctx context.Context, customerID int64,
) (mobile string, email string, err error) {
	timeout := r.cfg.GetDuration("db.QueryTimeoutLow")
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	query := `
		SELECT contact_type::text, contact_value
		FROM customer_core.customer_contact
		WHERE customer_id = $1
		  AND isactive = true
		  AND contact_type IN ('MOBILE', 'EMAIL')
		ORDER BY is_primary DESC, updated_at DESC
	`

	rows, err := r.db.Query(ctx, query, customerID)
	if err != nil {
		return "", "", err
	}
	defer rows.Close()

	for rows.Next() {
		var ctype, cval string
		if err := rows.Scan(&ctype, &cval); err != nil {
			return "", "", err
		}
		switch ctype {
		case "MOBILE":
			if mobile == "" {
				mobile = cval
			}
		case "EMAIL":
			if email == "" {
				email = cval
			}
		}
	}
	return mobile, email, rows.Err()
}

// repository/customer.go

// FindByCustomerIDWithDetails fetches an ACTIVE customer and their related details.
func (r *CustomerRepository) FindByCustomerIDWithDetails(
	ctx context.Context, customerID int64,
) (domain.CustomerWithContactAddress, error) {
	return r.findCustomerWithDetails(ctx, customerID, true)
}

// FindByCustomerIDWithDetailsAnyStatus fetches a customer and their related details
// regardless of customer_status (e.g. ACTIVE, INACTIVE, CLOSED, MERGED).
func (r *CustomerRepository) FindByCustomerIDWithDetailsAnyStatus(
	ctx context.Context, customerID int64,
) (domain.CustomerWithContactAddress, error) {
	return r.findCustomerWithDetails(ctx, customerID, false)
}

func (r *CustomerRepository) findCustomerWithDetails(
	ctx context.Context, customerID int64, activeOnly bool,
) (domain.CustomerWithContactAddress, error) {

	timeout := r.cfg.GetDuration("db.QueryTimeoutLow")
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	stepStart := time.Now()
	query := dblib.Psql.
		Select(
			"cm.customer_id",
			"cm.customer_number",
			"cm.first_name",
			"COALESCE(cm.middle_name, '') AS middle_name",
			"COALESCE(cm.last_name, '')   AS last_name",
			"cm.date_of_birth",
			"cm.gender::text AS gender",
			"COALESCE(cm.salutation, '') AS salutation",
			"COALESCE(cm.marital_status::text, '') AS marital_status",
			"COALESCE(cm.father_name, '') AS father_name",
			"COALESCE(cm.husband_name, '') AS husband_name",
			"COALESCE(cm.is_insured_proposer_same, false) AS is_insured_proposer_same",
			"COALESCE(cm.kyc_status::text, '') AS kyc_status",
			"cm.customer_status::text AS customer_status",
			"COALESCE(cm.channel::text, '') AS channel",

			"COALESCE(photo.document_url, '') AS photo_url",
			"COALESCE(photo.upload_source, '') AS photo_upload_source",

			// contacts (merged)
			"COALESCE(mobile.contact_value, '') AS mobile",
			"COALESCE(email.contact_value, '')  AS email",

			"COALESCE(ident.reference_key, '') AS reference_key",
			"COALESCE(ident.ekyc, false)       AS ekyc",
			"COALESCE(ident.ekyc_source, '')   AS ekyc_source",
			"COALESCE(encode(ident.pan_encrypted, 'escape'), '') AS pan",
			"COALESCE(encode(ident.aadhaar_encrypted, 'escape'), '') AS aadhaar",

			// Employee Details
			"COALESCE(emp.occupation::text, '') AS occupation",
			"COALESCE(emp.pao_ddo_code,'') AS pao_ddo_code",
			"COALESCE(emp.organization,'') AS organization",
			"COALESCE(emp.designation,'') AS designation",
			"COALESCE(emp.superior_designation,'') AS superior_designation",
			"COALESCE(emp.monthly_income, 0) AS monthly_income",
			"emp.annual_income AS annual_income", // NULL = never received from Policy Issue
			"COALESCE(emp.qualification::text,'') AS qualification",

			// customer_additional_info and customer_preference tables removed —
			// these projected columns are disabled (RowToStructByNameLax leaves the
			// corresponding struct fields at their zero values).
			/*
				//Additional Info
				"COALESCE(addInfo.marks_of_id_1, '') AS marks_of_id_1",
				"COALESCE(addInfo.marks_of_id_2, '') AS marks_of_id_2",
				"COALESCE(addInfo.num_children, 0) AS num_children",
				"addInfo.date_last_delivery AS date_last_delivery",
				"COALESCE(addInfo.expected_month_of_delivery, '') AS expected_month_of_delivery",
				"COALESCE(addInfo.mothers_name, '') AS mothers_name",
				"COALESCE(addInfo.parents_policy_number, '') AS parents_policy_number",
				"COALESCE(addInfo.age_proof_type::text, '') AS age_proof_type",
				"COALESCE(addInfo.policy_taken_under::text, '') AS policy_taken_under",
				"addInfo.huf_details",
				"addInfo.mwpa_details",

				//Preference
				"COALESCE(pref.preference_key::text, '') AS preference_key",
				"COALESCE(pref.preference_value::text, '') AS preference_value",
			*/
		).
		From("customer_core.customer_master cm").

		// MOBILE
		JoinClause(`
			LEFT JOIN LATERAL (
				SELECT contact_value
				FROM customer_core.customer_contact
				WHERE customer_id = cm.customer_id
				  AND contact_type = 'MOBILE'
				  AND isactive = true
				LIMIT 1
			) mobile ON true
		`).

		// EMAIL
		JoinClause(`
			LEFT JOIN LATERAL (
				SELECT contact_value
				FROM customer_core.customer_contact
				WHERE customer_id = cm.customer_id
				  AND contact_type = 'EMAIL'
				  AND isactive = true
				LIMIT 1
			) email ON true
		`).

		// EMPLOYMENT
		JoinClause(`
			LEFT JOIN LATERAL (
				SELECT
					occupation::text AS occupation,
					pao_ddo_code,
					organization,
					designation,
					date_of_entry,
					superior_designation,
					monthly_income,
					annual_income,
					qualification
				FROM customer_core.customer_employment
				WHERE customer_id = cm.customer_id
				  AND is_active = true
				ORDER BY date_of_entry DESC
				LIMIT 1
			) emp ON true
		`).

		// PHOTO
		JoinClause(`
			LEFT JOIN LATERAL (
				SELECT document_url, upload_source
				FROM customer_core.customer_document
				WHERE customer_id = cm.customer_id
				  AND document_type = 'PHOTO'
				  AND is_active = true
				LIMIT 1
			) photo ON true
		`).

		// customer_additional_info and customer_preference tables removed —
		// the addInfo and pref LATERAL joins below are disabled.
		/*
			// Additional Info
			JoinClause(`
				LEFT JOIN LATERAL (
					SELECT
					marks_of_id_1, marks_of_id_2, num_children,
					date_last_delivery, expected_month_of_delivery, mothers_name,
					parents_policy_number, age_proof_type, policy_taken_under,
					huf_details, mwpa_details
					FROM customer_core.customer_additional_info
					WHERE customer_id = cm.customer_id
					LIMIT 1
				) addInfo ON true
			`).

			//Preference
			JoinClause(`
				LEFT JOIN LATERAL (
					SELECT
					preference_key, preference_value
					FROM customer_core.customer_preference
					WHERE customer_id = cm.customer_id
					LIMIT 1
				) pref ON true
			`).
		*/
		JoinClause(`
            LEFT JOIN LATERAL (
                SELECT reference_key, ekyc, ekyc_source, pan_encrypted, aadhaar_encrypted
                FROM customer_core.customer_identity
                WHERE customer_id = cm.customer_id
                ORDER BY created_at DESC NULLS LAST, identity_id DESC
                LIMIT 1
            ) ident ON true
        `)
	whereClause := sq.Eq{
		"cm.customer_id": customerID,
	}
	if activeOnly {
		whereClause["cm.customer_status"] = "ACTIVE"
	}
	query = query.Where(whereClause)

	row, err := dblib.SelectOne(
		ctx,
		r.db,
		query,
		pgx.RowToStructByNameLax[domain.CustomerWithContactAddress],
	)
	logSlowStep(ctx, "FindByCustomerIDWithDetails", "customer master query", stepStart)
	if err != nil {
		return domain.CustomerWithContactAddress{}, err
	}

	// Fetch all addresses
	stepStart = time.Now()
	addressQuery := dblib.Psql.
		Select(
			"address_type",
			"address_line1",
			"COALESCE(address_line2, '') AS address_line2",
			"COALESCE(village, '') AS village",
			"COALESCE(mandal, '') AS mandal",
			"COALESCE(district, '') AS district",
			"COALESCE(city, '') AS city",
			"COALESCE(state, '') AS state",
			"COALESCE(pincode, '') AS pincode",
			"COALESCE(country, '') AS country",
		).
		From("customer_core.customer_address").
		Where(sq.Eq{
			"customer_id": customerID,
			"isactive":    true,
		}).
		OrderBy(`
			CASE address_type
				WHEN 'PERMANENT' THEN 1
				WHEN 'COMMUNICATION' THEN 2
				WHEN 'EMPLOYER' THEN 3
				ELSE 4
			END
		`)

	sqlStr, args, err := addressQuery.ToSql()
	if err != nil {
		return domain.CustomerWithContactAddress{}, err
	}

	rows, err := r.db.Query(ctx, sqlStr, args...)
	if err != nil {
		return domain.CustomerWithContactAddress{}, err
	}
	defer rows.Close()

	addresses, err := pgx.CollectRows(
		rows,
		pgx.RowToStructByName[domain.Addresses],
	)
	if err != nil {
		return domain.CustomerWithContactAddress{}, err
	}

	row.Addresses = addresses
	logSlowStep(ctx, "FindByCustomerIDWithDetails", "address query", stepStart)

	// Fetch bank accounts from customer_core.customer_bank_account
	stepStart = time.Now()
	bankQuery := dblib.Psql.
		Select(
			"bank_id",
			"customer_id",
			"account_number_encrypted",
			"''::text AS account_number", // decoded in Go from account_number_encrypted (pgcrypto.go)
			"account_number_masked",
			"ifsc_code",
			"bank_name",
			"branch_name",
			"account_type",
			"purpose",
			"is_primary",
			"is_active",
			"change_reason",
			"approved_by",
			"created_by",
			"updated_by",
		).
		From("customer_core.customer_bank_account").
		Where(sq.Eq{
			"customer_id": customerID,
			"is_active":   true,
		}).
		OrderBy("is_primary DESC, bank_id ASC")

	bankSqlStr, bankArgs, err := bankQuery.ToSql()
	if err != nil {
		return domain.CustomerWithContactAddress{}, err
	}

	bankRows, err := r.db.Query(ctx, bankSqlStr, bankArgs...)
	if err != nil {
		return domain.CustomerWithContactAddress{}, err
	}
	defer bankRows.Close()

	bankAccounts, err := pgx.CollectRows(
		bankRows,
		pgx.RowToStructByName[domain.CustomerBankAccount],
	)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return domain.CustomerWithContactAddress{}, err
	}

	logSlowStep(ctx, "FindByCustomerIDWithDetails", "bank account query", stepStart)

	stepStart = time.Now()
	for i := range bankAccounts {
		bankAccounts[i].AccountNumber = decodeAccountNumber(ctx, r.db, bankAccounts[i].AccountNumberEncrypted)
	}
	logSlowStep(ctx, "FindByCustomerIDWithDetails", "bank account decode", stepStart)
	row.BankAccounts = bankAccounts

	return row, nil
}
func (r *CustomerRepository) FindByRequestID(ctx context.Context, requestID string) (domain.ServiceRequest, error) {
	timeout := r.cfg.GetDuration("db.QueryTimeoutLow")
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	query := dblib.Psql.Select(
		"request_id", "ticket_number", "customer_id", "agent_code", "policy_number",
		"request_type", "auth_method", "status", "previous_status",
		"channel", "office_id", "ho_office_id", "initiated_by", "assigned_to", "approved_by",
		"created_at", "updated_at", "completed_at", "approval_date",
		"sla_deadline", "sla_breached", "rejection_reason",
		"partial_processing_flag", "guardian_approval_required",
		"workflow_id", "workflow_run_id",
		"created_by", "updated_by", "deleted_at", "version", "metadata",
	).From("customer_core.service_request").
		Where(sq.And{sq.Eq{"request_id": requestID}, sq.Eq{"deleted_at": nil}})

	row, err := dblib.SelectOne(ctx, r.db, query, pgx.RowToStructByNameLax[domain.ServiceRequest])
	if err != nil {
		return domain.ServiceRequest{}, err
	}

	return row, nil
}

type ListRequestParams struct {
	CustomerID   int64
	TicketNumber string
	StartDate    *time.Time
	EndDate      *time.Time
	RequestID    string
	Status       string
}

func (r *CustomerRepository) List(ctx context.Context, p ListRequestParams) ([]domain.ServiceRequest, int, error) {
	timeout := r.cfg.GetDuration("db.QueryTimeoutMed")
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	pred := sq.And{sq.Eq{"customer_id": p.CustomerID}}
	if p.Status != "" && p.Status != "All" {
		pred = append(pred, sq.Eq{"status": p.Status})
	}
	if p.StartDate != nil {
		pred = append(pred, sq.GtOrEq{"created_at": *p.StartDate})
	}
	if p.EndDate != nil {
		pred = append(pred, sq.LtOrEq{"created_at": *p.EndDate})
	}
	countQuery := dblib.Psql.Select("COUNT(*)").
		From("customer_core.service_request").
		Where(pred).
		PlaceholderFormat(sq.Dollar)

	countVal, err := dblib.SelectOne(ctx, r.db, countQuery, pgx.RowTo[int])
	if err != nil {
		return nil, 0, err
	}

	dataQuery := dblib.Psql.
		Select("request_id", "ticket_number", "customer_id", "agent_code", "policy_number",
			"request_type", "auth_method", "status", "previous_status",
			"channel", "office_id", "ho_office_id", "initiated_by", "assigned_to", "approved_by",
			"created_at", "updated_at", "completed_at", "approval_date",
			"sla_deadline", "sla_breached", "rejection_reason",
			"partial_processing_flag", "guardian_approval_required",
			"workflow_id", "workflow_run_id",
			"created_by", "updated_by", "deleted_at", "version", "metadata").
		From("customer_core.service_request").
		Where(pred).
		OrderBy("created_at DESC").
		PlaceholderFormat(sq.Dollar)

	result, err := dblib.SelectRows(ctx, r.db, dataQuery, pgx.RowToStructByNameLax[domain.ServiceRequest])
	if err != nil {
		return nil, 0, err
	}
	return result, countVal, nil
}

// ---------------------------------------------------------------------------
// UpdateCustomerName updates customer details in customer_core.customer_master
// ---------------------------------------------------------------------------

func (r *CustomerRepository) UpdateCustomerName(ctx context.Context, ser *domain.ServiceRequest, customer *domain.NameChangeDetail, updatedBy string) error {
	timeout := r.cfg.GetDuration("db.QueryTimeoutLow")
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	upd := dblib.Psql.Update("customer_core.customer_master").
		Set("updated_at", sq.Expr("NOW()")).
		Where(sq.Eq{"customer_id": ser.CustomerID})

	if customer.NewSalutation != nil && *customer.NewSalutation != "" {
		upd = upd.Set("salutation", customer.NewSalutation)
	}
	if customer.NewFirstName != nil && *customer.NewFirstName != "" {
		upd = upd.Set("first_name", customer.NewFirstName)

		// A name change replaces the whole name. Any part not given in the new
		// name (middle and/or last) is cleared, not carried over from the old
		// name — this keeps customer_master in line with the name version
		// history entry written by UpdateNameData.
		newMiddle := ""
		if customer.NewMiddleName != nil {
			newMiddle = strings.TrimSpace(*customer.NewMiddleName)
		}
		newLast := ""
		if customer.NewLastName != nil {
			newLast = strings.TrimSpace(*customer.NewLastName)
		}
		upd = upd.Set("middle_name", dblib.NullString(newMiddle))
		upd = upd.Set("last_name", dblib.NullString(newLast))
	} else {
		if customer.NewMiddleName != nil && *customer.NewMiddleName != "" {
			upd = upd.Set("middle_name", customer.NewMiddleName)
		}
		if customer.NewLastName != nil && *customer.NewLastName != "" {
			upd = upd.Set("last_name", customer.NewLastName)
		}
	}
	if ser.ApprovedBy != nil && *ser.ApprovedBy != 0 {
		upd = upd.Set("approved_by", ser.ApprovedBy)
	}
	if ser.CreatedBy != "" {
		upd = upd.Set("created_by", ser.CreatedBy)
	}
	if ser.CompletedAt != nil {
		upd = upd.Set("approved_at", ser.CompletedAt)
	}
	if ser.UpdatedBy != nil && *ser.UpdatedBy != "" {
		upd = upd.Set("updated_by", ser.UpdatedBy)
	}

	log.Printf("service request for name change is %+v\n", ser)
	upd = upd.Suffix("RETURNING customer_id")
	log.Printf("updated customer master is %v", upd)
	_, err := dblib.Update(ctx, r.db, upd)
	if err != nil {
		return fmt.Errorf("Failed to update customer name: %w", err)
	}
	return nil
}

// ---------------------------------------------------------------------------
// UpdateCustomerName updates or insert customer address in customer_core.customer_address
// ---------------------------------------------------------------------------

func (r *CustomerRepository) UpdateCustomerAddress(
	ctx context.Context,
	ser *domain.ServiceRequest,
	customer *domain.AddressChangeDetail,
) error {

	timeout := r.cfg.GetDuration("db.QueryTimeoutLow")
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	query := `
	WITH is_valid AS (
    -- pincode_state_mapping table removed; pincode/state always treated as valid.
    SELECT TRUE AS valid
    /*
    SELECT EXISTS (
        SELECT 1
        FROM customer_core.pincode_state_mapping
        WHERE pincode = $11
          AND state = $9
    ) AS valid
    */
),

updated AS (
    UPDATE customer_core.customer_address
    SET
        address_line1 = $3,
        address_line2 = $4,
        village       = $5,
        mandal        = $6,
        city          = $7,
        district      = $8,
        state         = $9,
        country       = $10,
        pincode       = $11,
        updated_by    = $12,
        approved_by   = $13,
		approved_at   = $14,
		upadated_at   = NOW()
    WHERE customer_id = $1
      AND address_type = $2
      AND isactive = true
      AND (SELECT valid FROM is_valid)
    RETURNING address_id
),

inserted AS (
    INSERT INTO customer_core.customer_address (
        customer_id,
        address_type,
        address_line1,
        address_line2,
        village,
        mandal,
        city,
        district,
        state,
        country,
        pincode,
        isactive,
        effective_from,
        created_by,
        created_at
    )
    SELECT
        $1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11,
        true,
        NOW(),
        $15,
        NOW()
    WHERE NOT EXISTS (SELECT 1 FROM updated)
      AND (SELECT valid FROM is_valid)
    RETURNING address_id
)

SELECT address_id FROM updated
UNION ALL
SELECT address_id FROM inserted;`

	var addressID int64

	var addrLine2, village, taluka string

	if customer.NewAddressLine2 != nil {
		addrLine2 = *customer.NewAddressLine2
	}
	if customer.NewVillage != nil {
		village = *customer.NewVillage
	}
	if customer.NewTaluka != nil {
		taluka = *customer.NewTaluka
	}

	err := r.db.Pool.QueryRow(
		ctx,
		query,
		ser.CustomerID,
		customer.AddressType,
		customer.NewAddressLine1,
		dblib.NullString(addrLine2),
		dblib.NullString(village),
		dblib.NullString(taluka),
		customer.NewCity,
		customer.NewDistrict,
		customer.NewState,
		"INDIA",
		customer.NewPincode,
		ser.UpdatedBy,
		ser.ApprovedBy,
		ser.CompletedAt,
		ser.CreatedBy,
	).Scan(&addressID)

	if err != nil {
		if err == pgx.ErrNoRows {
			return fmt.Errorf("CUSTOMER_NOT_FOUND_OR_INVALID_PINCODE_STATE")
		}
		return fmt.Errorf("ADDRESS_UPSERT_FAILED: %w", err)
	}

	return nil
}

// ---------------------------------------------------------------------------
// UpdateCustomerContact updates customer contact in customer_core.customer_contact
// ---------------------------------------------------------------------------

func (r *CustomerRepository) UpdateCustomerContact(
	ctx context.Context,
	contact *domain.MobileChangeDetail,
	customerID int64,
	contactType string,
) error {

	cCtx, cancel := context.WithTimeout(ctx, r.cfg.GetDuration("db.QueryTimeoutLow"))
	defer cancel()

	tx, err := r.db.Pool.Begin(cCtx)
	if err != nil {
		return fmt.Errorf("CONTACT_UPDATE_FAILED: %w", err)
	}
	defer tx.Rollback(cCtx)

	updateQuery := `
		UPDATE customer_core.customer_contact
		SET
			contact_value = $3::text,
			is_primary = $4::bool,
			isactive = true,
			deleted_at = NULL,
			change_reason = $5::text,
			updated_by = $6::int8,
			approved_by= $7::int8,
			approved_at=NOW(),
			updated_at = NOW()
		WHERE customer_id = $1::int8
		  AND contact_type::text = $2::text
		  AND isactive = true
	`

	insertQuery := `
		INSERT INTO customer_core.customer_contact (
			customer_id,
			contact_type,
			contact_value,
			is_primary,
			change_reason,
			created_by,
			created_at
		)
		VALUES (
			$1::int8,
			$2,
			$3::text,
			$4::bool,
			$5::text,
			$6::int8,
			NOW()
		)
		RETURNING contact_id
	`

	var contactID int64

	cmdTag, err := tx.Exec(
		cCtx,
		updateQuery,
		customerID,
		contactType,
		contact.NewMobileNumber,
		true,
		"Contact details updated",
		contact.UpdatedBy,
		contact.UpdatedBy,
	)

	if err != nil {
		return fmt.Errorf("CONTACT_UPSERT_FAILED: %w", err)
	}

	if cmdTag.RowsAffected() > 0 {
		if err := tx.Commit(cCtx); err != nil {
			return fmt.Errorf("CONTACT_UPDATE_COMMIT_FAILED: %w", err)
		}
		return nil
	}

	err = tx.QueryRow(
		cCtx,
		insertQuery,
		customerID,
		contactType,
		contact.NewMobileNumber,
		true,
		"Initial contact capture",
		contact.CreatedBy,
	).Scan(&contactID)

	if err != nil {
		return fmt.Errorf("CONTACT_UPSERT_FAILED: %w", err)
	}

	if err = tx.Commit(cCtx); err != nil {
		return fmt.Errorf("CONTACT_UPDATE_FAILED: %w", err)
	}

	return nil
}

// FetchUUID fetches the Aadhaar number from customer_identity for a given customer.
func (r *CustomerRepository) FetchUUID(ctx context.Context, customerID int64) (string, error) {
	cCtx, cancel := context.WithTimeout(ctx, r.cfg.GetDuration("db.QueryTimeoutLow"))
	defer cancel()

	var aadhaarEncrypted []byte
	query := `
		SELECT aadhaar_encrypted
		FROM customer_core.customer_identity
		WHERE customer_id = $1
		ORDER BY created_at DESC NULLS LAST, identity_id DESC
		LIMIT 1
	`
	err := r.db.Pool.QueryRow(cCtx, query, customerID).Scan(&aadhaarEncrypted)
	if err != nil {
		if err == pgx.ErrNoRows {
			return "", fmt.Errorf("identity not found for customer %d", customerID)
		}
		return "", err
	}

	return string(aadhaarEncrypted), nil
}

// ErrEKYCNotDone is returned when a customer has no vaulted UIDAI reference_key
// in customer_core.customer_identity — i.e. Aadhaar eKYC was never completed for
// the customer. Such customers are not allowed to process a modification request
// through the Aadhaar OTP path and must use the manual/CPC path instead.
//
// It is a non-retryable Temporal application error: this is a permanent business
// condition, so the workflow must not burn its retry attempts on it.
var ErrEKYCNotDone = temporal.NewNonRetryableApplicationError(
	"eKYC not done: customer not allowed to process the modification request through Aadhaar",
	"EKYCNotDone",
	nil,
)

// FetchReferenceKey fetches the UIDAI vault reference_key from customer_identity for a given customer.
// Used by the Aadhaar NFS flows (address, name, bank, merge).
// - Returns reference_key if present (EAADHAR flow).
// - Bypasses ErrEKYCNotDone and returns empty string if customer verified via DIGILOCKER.
// - Returns ErrEKYCNotDone when no identity row exists or neither reference_key nor DIGILOCKER source is found.
func (r *CustomerRepository) FetchReferenceKey(ctx context.Context, customerID int64) (string, error) {
	cCtx, cancel := context.WithTimeout(ctx, r.cfg.GetDuration("db.QueryTimeoutLow"))
	defer cancel()

	var referenceKey, ekycSource *string
	query := `
		SELECT reference_key, ekyc_source
		FROM customer_core.customer_identity
		WHERE customer_id = $1
		ORDER BY created_at DESC NULLS LAST, identity_id DESC
		LIMIT 1
	`
	err := r.db.Pool.QueryRow(cCtx, query, customerID).Scan(&referenceKey, &ekycSource)
	if err != nil {
		if err == pgx.ErrNoRows {
			// No identity row => eKYC was never performed for this customer.
			return "", ErrEKYCNotDone
		}
		return "", err
	}

	// If customer completed eKYC via DigiLocker, bypass missing reference_key
	if ekycSource != nil && strings.EqualFold(strings.TrimSpace(*ekycSource), "DIGILOCKER") {
		if referenceKey != nil {
			return *referenceKey, nil
		}
		return "", nil
	}

	// For Aadhaar OTP flow, reference_key is mandatory
	if referenceKey == nil || strings.TrimSpace(*referenceKey) == "" {
		// Identity row exists but no vault reference_key and not DigiLocker => eKYC not completed.
		return "", ErrEKYCNotDone
	}

	return *referenceKey, nil
}

// CustomerIdentityEKYC holds eKYC identity details for a customer.
type CustomerIdentityEKYC struct {
	ReferenceKey string
	EKYCSource   string
	Aadhaar      string
	EKYC         bool
}

// FetchEKYCIdentity fetches the eKYC identity details (reference_key, ekyc_source, aadhaar) for a given customer.
// - For EAADHAR: returns the reference_key.
// - For DIGILOCKER: returns the aadhaar number from DB.
func (r *CustomerRepository) FetchEKYCIdentity(ctx context.Context, customerID int64) (*CustomerIdentityEKYC, error) {
	cCtx, cancel := context.WithTimeout(ctx, r.cfg.GetDuration("db.QueryTimeoutLow"))
	defer cancel()

	var (
		referenceKey     *string
		ekycSource       *string
		aadhaarEncrypted []byte
		ekyc             *bool
	)
	query := `
		SELECT reference_key, ekyc_source, aadhaar_encrypted, ekyc
		FROM customer_core.customer_identity
		WHERE customer_id = $1
		ORDER BY created_at DESC NULLS LAST, identity_id DESC
		LIMIT 1
	`
	err := r.db.Pool.QueryRow(cCtx, query, customerID).Scan(&referenceKey, &ekycSource, &aadhaarEncrypted, &ekyc)
	if err != nil {
		if err == pgx.ErrNoRows {
			return nil, ErrEKYCNotDone
		}
		return nil, err
	}

	res := &CustomerIdentityEKYC{
		Aadhaar: string(aadhaarEncrypted),
	}
	if referenceKey != nil {
		res.ReferenceKey = strings.TrimSpace(*referenceKey)
	}
	if ekycSource != nil {
		res.EKYCSource = strings.ToUpper(strings.TrimSpace(*ekycSource))
	}
	if ekyc != nil {
		res.EKYC = *ekyc
	}

	// If customer verified via DIGILOCKER, ensure Aadhaar is present
	if res.EKYCSource == "DIGILOCKER" {
		if strings.TrimSpace(res.Aadhaar) == "" {
			return nil, temporal.NewNonRetryableApplicationError(
				"Aadhaar number not found in database for DigiLocker verified customer",
				"AadhaarNotFound",
				nil,
			)
		}
		return res, nil
	}

	// For standard EAADHAR flow, reference_key must be present
	if res.ReferenceKey == "" {
		return nil, ErrEKYCNotDone
	}

	return res, nil
}

func (r *CustomerRepository) CreateCustomerDocument(ctx context.Context, doc *domain.CustomerDocument) (*domain.CustomerDocument, error) {
	timeout := r.cfg.GetDuration("db.QueryTimeoutLow")
	if timeout == 0 {
		timeout = 5000000000 // 5 seconds default
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	b := dblib.Psql.Insert("customer_core.customer_document").
		Columns(
			"request_id", "document_type", "document_name", "original_file_name",
			"document_url", "ecms_reference", "file_size", "file_format",
			"upload_source", "verification_status", "uploaded_by",
		).
		Values(
			doc.RequestID, doc.DocumentType, doc.DocumentName, doc.OriginalFileName,
			doc.DocumentURL, doc.ECMSReference, doc.FileSize, doc.FileFormat,
			doc.UploadSource, doc.VerificationStatus, doc.UploadedBy,
		).
		Suffix("RETURNING *")

	result, err := dblib.InsertReturning(ctx, r.db, b, pgx.RowToStructByName[domain.CustomerDocument])
	if err != nil {
		log.Printf("CustomerDocument.Create [%s]: %v", doc.RequestID, err)
		return nil, fmt.Errorf("failed to insert customer document: %w", err)
	}

	return &result, nil
}

// GetGender returns customer_master.gender as text ("" when NULL), or
// pgx.ErrNoRows when the customer does not exist. Used to check the recorded
// gender against the Aadhaar gender before an eKYC update.
func (r *CustomerRepository) GetGender(ctx context.Context, customerID int64) (string, error) {
	cCtx, cancel := context.WithTimeout(ctx, r.cfg.GetDuration("db.QueryTimeoutLow"))
	defer cancel()

	var gender *string
	err := r.db.Pool.QueryRow(cCtx,
		`SELECT gender::text FROM customer_core.customer_master WHERE customer_id = $1`,
		customerID,
	).Scan(&gender)
	if err != nil {
		return "", err
	}
	if gender == nil {
		return "", nil
	}
	return *gender, nil
}

// GetDateOfBirth returns customer_master.date_of_birth as YYYY-MM-DD ("" when
// NULL), or pgx.ErrNoRows when the customer does not exist. Used to check the
// recorded DOB against the Aadhaar DOB before an eKYC update.
func (r *CustomerRepository) GetDateOfBirth(ctx context.Context, customerID int64) (string, error) {
	cCtx, cancel := context.WithTimeout(ctx, r.cfg.GetDuration("db.QueryTimeoutLow"))
	defer cancel()

	var dob *string
	err := r.db.Pool.QueryRow(cCtx,
		`SELECT to_char(date_of_birth, 'YYYY-MM-DD') FROM customer_core.customer_master WHERE customer_id = $1`,
		customerID,
	).Scan(&dob)
	if err != nil {
		return "", err
	}
	if dob == nil {
		return "", nil
	}
	return *dob, nil
}
