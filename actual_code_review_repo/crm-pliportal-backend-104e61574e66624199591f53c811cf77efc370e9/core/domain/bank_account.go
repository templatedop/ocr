package domain

type CustomerBankAccount struct {
	BankID                 int64   `db:"bank_id"`
	CustomerID             int64   `db:"customer_id"`
	AccountNumberEncrypted []byte  `db:"account_number_encrypted"`
	AccountNumber          string  `db:"account_number"`
	AccountNumberMasked    string  `db:"account_number_masked"`
	IFSCCode               string  `db:"ifsc_code"`
	BankName               string  `db:"bank_name"`
	BranchName             *string `db:"branch_name"`
	AccountType            string  `db:"account_type"`
	Purpose                string  `db:"purpose"`
	IsPrimary              bool    `db:"is_primary"`
	IsActive               bool    `db:"is_active"`
	ChangeReason           *string `db:"change_reason"`
	ApprovedBy             *string `db:"approved_by"`
	CreatedBy              *int64  `db:"created_by"`
	UpdatedBy              *int64  `db:"updated_by"`
}
