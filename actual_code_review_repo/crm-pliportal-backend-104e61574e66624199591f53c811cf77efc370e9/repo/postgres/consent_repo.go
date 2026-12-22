package postgres

import (
	"context"
	"customer-service/core/domain"

	sq "github.com/Masterminds/squirrel"
	"github.com/jackc/pgx/v5"
	config "gitlab.cept.gov.in/it-2.0-common/api-config"
	dblib "gitlab.cept.gov.in/it-2.0-common/n-api-db"
)

// ConsentRepository manages the append-only customer_consent ledger.
// It is used for reading current consent state and for recording
// post-onboarding consent changes (e.g. withdrawal). The onboarding
// write path records consent inside CustomerRepository.CreateDetails so
// it is committed atomically with the rest of the customer's details.
type ConsentRepository struct {
	db  *dblib.DB
	cfg *config.Config
}

func NewConsentRepository(db *dblib.DB, cfg *config.Config) *ConsentRepository {
	return &ConsentRepository{db: db, cfg: cfg}
}

// defaultConsentPurpose returns a stored purpose string when the caller did
// not supply one. purpose is NOT NULL in the schema.
func defaultConsentPurpose(consentType string) string {
	switch consentType {
	case "DATA_PROCESSING":
		return "Collection, storage and processing of personal data for PLI/RPLI policy onboarding, servicing and administration."
	case "KYC_AADHAAR":
		return "Use of Aadhaar/KYC details for identity verification as permitted by law."
	case "COMM_MARKETING":
		return "Receiving service and promotional communications via SMS, email or WhatsApp."
	default:
		return "Customer consent captured during onboarding."
	}
}

// Record inserts a single consent row (append-only, never UPDATE).
// Returns the new row id.
func (r *ConsentRepository) Record(ctx context.Context, c domain.CustomerConsent) (int64, error) {
	cCtx, cancel := context.WithTimeout(ctx, r.cfg.GetDuration("db.QueryTimeoutLow"))
	defer cancel()

	channel := c.CapturedChannel
	if channel == "" {
		channel = "PORTAL"
	}

	q := dblib.Psql.Insert("customer_core.customer_consent").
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
			c.CustomerID,
			c.ConsentType,
			c.ConsentStatus,
			c.NoticeVersion,
			c.Purpose,
			channel,
			c.SourceIP,
			c.CapturedBy,
		).
		Suffix("RETURNING id")

	sqlStr, args, err := q.ToSql()
	if err != nil {
		return 0, err
	}

	var id int64
	if err := r.db.Pool.QueryRow(cCtx, sqlStr, args...).Scan(&id); err != nil {
		return 0, err
	}
	return id, nil
}

// Current returns the latest status per consent_type for a customer.
func (r *ConsentRepository) Current(ctx context.Context, customerID int64) (map[string]string, error) {
	cCtx, cancel := context.WithTimeout(ctx, r.cfg.GetDuration("db.QueryTimeoutLow"))
	defer cancel()

	q := dblib.Psql.
		Select("DISTINCT ON (consent_type) consent_type", "consent_status").
		From("customer_core.customer_consent").
		Where(sq.Eq{"customer_id": customerID}).
		OrderBy("consent_type", "consented_at DESC")

	type row struct {
		Type   string `db:"consent_type"`
		Status string `db:"consent_status"`
	}

	rows, err := dblib.SelectRows(cCtx, r.db, q, pgx.RowToStructByName[row])
	if err != nil {
		return nil, err
	}

	out := make(map[string]string, len(rows))
	for _, x := range rows {
		out[x.Type] = x.Status
	}
	return out, nil
}

// History returns every consent row for a customer, newest first (full audit trail).
func (r *ConsentRepository) History(ctx context.Context, customerID int64) ([]domain.CustomerConsent, error) {
	cCtx, cancel := context.WithTimeout(ctx, r.cfg.GetDuration("db.QueryTimeoutLow"))
	defer cancel()

	q := dblib.Psql.
		Select("id", "customer_id", "consent_type", "consent_status",
			"notice_version", "purpose", "captured_channel",
			"source_ip", "captured_by", "consented_at", "created_at").
		From("customer_core.customer_consent").
		Where(sq.Eq{"customer_id": customerID}).
		OrderBy("consented_at DESC")

	return dblib.SelectRows(cCtx, r.db, q, pgx.RowToStructByName[domain.CustomerConsent])
}
