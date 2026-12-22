package domain

import "time"

// BankDetailChangeDetail stores the per-request working snapshot for a Bank
// Detail NFS request. Exactly one row per customer_core.service_request
// (UNIQUE on request_id), mirroring AddressChangeDetail (E-2).
//
// Operation semantics (db column: operation):
//   - ADD        : new_* populated; old_* / BankAccountID nil
//   - UPDATE     : BankAccountID + old_* (current) + new_* (target) populated
//   - DEACTIVATE : BankAccountID + old_* populated; new_* nil; DeactivationReason set
//
// The account number is stored encrypted (BYTEA) + masked, per BR-CUST-004
// (AES-256 at rest — see domain.CustomerBankAccount).
//
// BATCH NOTE: Created together with customer_core.service_request in a single
// batch TX:
//   batch := pgx.Batch{}
//   → INSERT customer_core.service_request        (RETURNING request_id)
//   → INSERT customer_core.bank_detail_change_detail (using returned request_id)
//   → INSERT customer_core.audit_log              (CREATED action)
// See migration 030_bank_detail_nfs.sql and repo/postgres/bank_detail.go.
type BankDetailChangeDetail struct {
	DetailID      string `json:"detail_id" db:"detail_id"`
	RequestID     string `json:"request_id" db:"request_id"`
	Operation     string `json:"operation" db:"operation"`
	BankAccountID *int64 `json:"bank_account_id,omitempty" db:"bank_account_id"`

	// Old values (snapshot before the change; nil for ADD).
	OldAccountNumberEncrypted []byte  `json:"-" db:"old_account_number_encrypted"`
	OldAccountNumberMasked    *string `json:"old_account_number_masked,omitempty" db:"old_account_number_masked"`
	OldIFSCCode               *string `json:"old_ifsc_code,omitempty" db:"old_ifsc_code"`
	OldBankName               *string `json:"old_bank_name,omitempty" db:"old_bank_name"`
	OldBranchName             *string `json:"old_branch_name,omitempty" db:"old_branch_name"`
	OldAccountType            *string `json:"old_account_type,omitempty" db:"old_account_type"`
	OldPurpose                *string `json:"old_purpose,omitempty" db:"old_purpose"`
	OldIsPrimary              *bool   `json:"old_is_primary,omitempty" db:"old_is_primary"`
	OldIsActive               *bool   `json:"old_is_active,omitempty" db:"old_is_active"`

	// NewAccountNumberPlain is a transient, write-only field: the plaintext account
	// number as received from the client. It is NEVER persisted (db:"-"); the repo
	// encrypts it into NewAccountNumberEncrypted and derives NewAccountNumberMasked
	// on insert (BR-CUST-004).
	NewAccountNumberPlain string `json:"new_account_number,omitempty" db:"-"`

	// The decrypted new account number, populated only on retrieval for display.
	AccountNumber *string `json:"account_number,omitempty" db:"account_number"`

	// New values (target of ADD / UPDATE; nil for DEACTIVATE).
	NewAccountNumberEncrypted []byte  `json:"-" db:"new_account_number_encrypted"`
	NewAccountNumberMasked    *string `json:"new_account_number_masked,omitempty" db:"new_account_number_masked"`
	NewIFSCCode               *string `json:"new_ifsc_code,omitempty" db:"new_ifsc_code"`
	NewBankName               *string `json:"new_bank_name,omitempty" db:"new_bank_name"`
	NewBranchName             *string `json:"new_branch_name,omitempty" db:"new_branch_name"`
	NewAccountType            *string `json:"new_account_type,omitempty" db:"new_account_type"`
	NewPurpose                *string `json:"new_purpose,omitempty" db:"new_purpose"`
	NewIsPrimary              *bool   `json:"new_is_primary,omitempty" db:"new_is_primary"`

	// Reason captured when making an account inactive (DEACTIVATE).
	DeactivationReason *string `json:"deactivation_reason,omitempty" db:"deactivation_reason"`

	// Version linkage (BR: never overwrite — see BankDetailVersionHistory).
	OldVersion *int `json:"old_version,omitempty" db:"old_version"`
	NewVersion *int `json:"new_version,omitempty" db:"new_version"`

	CreatedAt time.Time  `json:"created_at" db:"created_at"`
	UpdatedAt time.Time  `json:"updated_at" db:"updated_at"`
	CreatedBy int64      `json:"created_by" db:"created_by"`
	UpdatedBy *int64     `json:"updated_by,omitempty" db:"updated_by"`
	DeletedAt *time.Time `json:"-" db:"deleted_at"`
	Version   int        `json:"version" db:"version"`
}

// BankDetailVersionHistory stores each effective-dated version of a customer
// bank account for audit and rollback, mirroring AddressVersionHistory.
//
// Apply pattern (on approval, inside one TX batch):
//   1. UPDATE customer_core.bank_detail_version_history
//        SET is_active=false, effective_to=NOW()
//        WHERE bank_account_id=$1 AND is_active=true;   (0 rows for a fresh ADD)
//   2. INSERT customer_core.bank_detail_version_history (new version, is_active=true)
//   3. INSERT customer_core.audit_log (APPROVED action)
// DEACTIVATE simply sets the active row is_active=false with no successor.
// See: repo/postgres/bank_detail.go CreateBankDetailVersion() / DeactivateBankDetail().
type BankDetailVersionHistory struct {
	VersionID              string     `json:"version_id" db:"version_id"`
	CustomerID             int64      `json:"customer_id" db:"customer_id"`
	RequestID              *string    `json:"request_id,omitempty" db:"request_id"`
	BankAccountID          *int64     `json:"bank_account_id,omitempty" db:"bank_account_id"`
	Operation              string     `json:"operation" db:"operation"`
	AccountNumberEncrypted []byte     `json:"-" db:"account_number_encrypted"`
	AccountNumber          *string    `json:"account_number,omitempty" db:"account_number"`
	AccountNumberMasked    string     `json:"account_number_masked" db:"account_number_masked"`
	IFSCCode               string     `json:"ifsc_code" db:"ifsc_code"`
	BankName               string     `json:"bank_name" db:"bank_name"`
	BranchName             *string    `json:"branch_name,omitempty" db:"branch_name"`
	AccountType            string     `json:"account_type" db:"account_type"`
	Purpose                string     `json:"purpose" db:"purpose"`
	IsPrimary              bool       `json:"is_primary" db:"is_primary"`
	VersionNumber          int        `json:"version_number" db:"version_number"`
	IsActive               bool       `json:"is_active" db:"is_active"`
	EffectiveFrom          time.Time  `json:"effective_from" db:"effective_from"`
	EffectiveTo            *time.Time `json:"effective_to,omitempty" db:"effective_to"`
	CreatedAt              time.Time  `json:"created_at" db:"created_at"`
	CreatedBy              int64      `json:"created_by" db:"created_by"`
}
