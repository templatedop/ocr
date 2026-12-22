package postgres

import (
	"context"
	"customer-service/core/domain"

	sq "github.com/Masterminds/squirrel"
	"github.com/jackc/pgx/v5"
	config "gitlab.cept.gov.in/it-2.0-common/api-config"
	dblib "gitlab.cept.gov.in/it-2.0-common/n-api-db"
)

// ConsentNoticeRepository reads the versioned consent notice catalogue.
type ConsentNoticeRepository struct {
	db  *dblib.DB
	cfg *config.Config
}

func NewConsentNoticeRepository(db *dblib.DB, cfg *config.Config) *ConsentNoticeRepository {
	return &ConsentNoticeRepository{db: db, cfg: cfg}
}

// ActiveVersions returns the currently active version per consent_type,
// e.g. {"DATA_PROCESSING": "v1.0", "KYC_AADHAAR": "v1.0"}.
// This is the authoritative source for stamping customer_consent.notice_version.
func (r *ConsentNoticeRepository) ActiveVersions(ctx context.Context) (map[string]string, error) {
	cCtx, cancel := context.WithTimeout(ctx, r.cfg.GetDuration("db.QueryTimeoutLow"))
	defer cancel()

	q := dblib.Psql.
		Select("consent_type", "version").
		From("customer_core.consent_notice").
		Where(sq.Eq{"is_active": true})

	type row struct {
		Type    string `db:"consent_type"`
		Version string `db:"version"`
	}

	rows, err := dblib.SelectRows(cCtx, r.db, q, pgx.RowToStructByName[row])
	if err != nil {
		return nil, err
	}

	out := make(map[string]string, len(rows))
	for _, x := range rows {
		out[x.Type] = x.Version
	}
	return out, nil
}

// GetActive returns the full active notice for a consent_type (text + purpose).
func (r *ConsentNoticeRepository) GetActive(ctx context.Context, consentType string) (*domain.ConsentNotice, error) {
	cCtx, cancel := context.WithTimeout(ctx, r.cfg.GetDuration("db.QueryTimeoutLow"))
	defer cancel()

	q := dblib.Psql.
		Select("id", "consent_type", "version", "notice_text", "purpose",
			"is_active", "effective_from", "created_at").
		From("customer_core.consent_notice").
		Where(sq.Eq{"consent_type": consentType, "is_active": true}).
		Limit(1)

	notices, err := dblib.SelectRows(cCtx, r.db, q, pgx.RowToStructByName[domain.ConsentNotice])
	if err != nil {
		return nil, err
	}
	if len(notices) == 0 {
		return nil, nil
	}
	return &notices[0], nil
}
