package domain

type PolicyCustomerLookup struct {
	PolicyNumber string   `db:"policy_number"`
	CustomerID   int64    `db:"customer_id"`
	IsActive     bool     `db:"is_active"`
	ProductType  *string  `db:"product_type"`
	ProductName  *string  `db:"product_name"`
	SumAssured   *float64 `db:"sum_assured"`
	Premium         *float64 `db:"premium"`
	PolicyStatus    *string  `db:"policy_status"`
	ProductCategory *string  `db:"product_category"`
}
