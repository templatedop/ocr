package domain

import "time"

// ConsentNotice is one versioned consent notice. The active row per
// consent_type is the wording currently shown to customers; its version tag
// is stamped onto each customer_consent row so the agreed text is reproducible.
type ConsentNotice struct {
	ID            int64     `db:"id"`
	ConsentType   string    `db:"consent_type"`
	Version       string    `db:"version"`
	NoticeText    string    `db:"notice_text"`
	Purpose       string    `db:"purpose"`
	IsActive      bool      `db:"is_active"`
	EffectiveFrom time.Time `db:"effective_from"`
	CreatedAt     time.Time `db:"created_at"`
}
