package postgres

import (
	"context"
	"errors"
	"fmt"
	"time"

	"customer-service/core/domain"
	"customer-service/utils"

	"github.com/jackc/pgx/v5"
	config "gitlab.cept.gov.in/it-2.0-common/api-config"
	dblib "gitlab.cept.gov.in/it-2.0-common/n-api-db"
)

// CustomerLeadRepository persists the OTP-gated customer lead journey
// (migration 047): lead_otp + customer_lead. No service_request is involved.
type CustomerLeadRepository struct {
	db  *dblib.DB
	cfg *config.Config
}

func NewCustomerLeadRepository(db *dblib.DB, cfg *config.Config) *CustomerLeadRepository {
	return &CustomerLeadRepository{db: db, cfg: cfg}
}

// leadOTPLockClass namespaces the per-mobile advisory lock (migration 047).
const leadOTPLockClass = 47

// CreateOTPRateLimited stores a new OTP request (hash only) unless the mobile
// number is over its limits. The limit check and the insert run in ONE
// transaction guarded by a per-mobile advisory lock, so concurrent requests for
// the same number are serialised and cannot both pass the check (no
// check-then-insert race). Requests for different numbers do not block each
// other, and the lock is released automatically at commit/rollback.
//
// Limits: at most one OTP per `cooldown`, and at most `maxInWindow` per `window`.
// Over-limit outcomes are returned in the result, not as errors.
func (r *CustomerLeadRepository) CreateOTPRateLimited(
	ctx context.Context,
	o *domain.LeadOTP,
	cooldown, window time.Duration,
	maxInWindow int,
) (domain.LeadOTPCreateOutcome, error) {
	ctx, cancel := context.WithTimeout(ctx, r.cfg.GetDuration("db.QueryTimeoutMed"))
	defer cancel()

	outcome := domain.LeadOTPCreated

	err := r.db.WithTx(ctx, func(tx pgx.Tx) error {
		// Serialise all OTP requests for this mobile number.
		if _, err := tx.Exec(ctx,
			`SELECT pg_advisory_xact_lock($1, hashtext($2))`, leadOTPLockClass, o.MobileNumber,
		); err != nil {
			return fmt.Errorf("LEAD_OTP_LOCK_FAILED: %w", err)
		}

		// Read after the lock is held, so rows committed by the previous lock
		// holder are visible.
		var inCooldown, inWindow int
		if err := tx.QueryRow(ctx, `
			SELECT count(*) FILTER (WHERE created_at > now() - make_interval(secs => $2)),
			       count(*)
			FROM customer_core.lead_otp
			WHERE mobile_number = $1
			  AND created_at > now() - make_interval(secs => $3)`,
			o.MobileNumber, cooldown.Seconds(), window.Seconds(),
		).Scan(&inCooldown, &inWindow); err != nil {
			return fmt.Errorf("LEAD_OTP_COUNT_FAILED: %w", err)
		}

		if inCooldown > 0 {
			outcome = domain.LeadOTPCooldown
			return nil
		}
		if inWindow >= maxInWindow {
			outcome = domain.LeadOTPRateLimited
			return nil
		}

		if _, err := tx.Exec(ctx, `
			INSERT INTO customer_core.lead_otp
			  (request_id, otp_id, mobile_number, otp_hash, max_attempts, expires_at)
			VALUES ($1, $2, $3, $4, $5, $6)`,
			o.RequestID, o.OTPID, o.MobileNumber, o.OTPHash, o.MaxAttempts, o.ExpiresAt,
		); err != nil {
			return fmt.Errorf("LEAD_OTP_CREATE_FAILED: %w", err)
		}
		return nil
	})
	if err != nil {
		return "", err
	}
	return outcome, nil
}

// MarkOTPUsed burns an OTP (e.g. when the SMS could not be sent).
func (r *CustomerLeadRepository) MarkOTPUsed(ctx context.Context, requestID string) error {
	cCtx, cancel := context.WithTimeout(ctx, r.cfg.GetDuration("db.QueryTimeoutLow"))
	defer cancel()

	if _, err := r.db.Pool.Exec(cCtx,
		`UPDATE customer_core.lead_otp SET is_used = true WHERE request_id = $1`, requestID,
	); err != nil {
		return fmt.Errorf("LEAD_OTP_MARK_USED_FAILED: %w", err)
	}
	return nil
}

// VerifyAndCreateLead checks the OTP and, only if it is correct, marks it used
// and inserts the lead — all in ONE transaction.
//
// Business outcomes (wrong OTP, expired, ...) are reported through the result,
// NOT as errors, on purpose: a wrong attempt must COMMIT the incremented
// attempt counter, whereas returning an error would roll it back and let an
// attacker retry forever. Only unexpected failures return an error.
//
// The row is locked FOR UPDATE so two concurrent verifies cannot both succeed.
func (r *CustomerLeadRepository) VerifyAndCreateLead(
	ctx context.Context,
	otp string,
	hmacSecret []byte,
	lead *domain.CustomerLead,
) (*domain.LeadVerifyResult, error) {
	ctx, cancel := context.WithTimeout(ctx, r.cfg.GetDuration("db.QueryTimeoutMed"))
	defer cancel()

	result := &domain.LeadVerifyResult{}

	err := r.db.WithTx(ctx, func(tx pgx.Tx) error {
		var (
			mobile, hash       string
			attempts, maxTries int
			used, expired      bool
		)
		err := tx.QueryRow(ctx, `
			SELECT mobile_number, otp_hash, attempts, max_attempts, is_used,
			       expires_at <= now()
			FROM customer_core.lead_otp
			WHERE request_id = $1
			FOR UPDATE`, lead.RequestID,
		).Scan(&mobile, &hash, &attempts, &maxTries, &used, &expired)
		if errors.Is(err, pgx.ErrNoRows) {
			result.Outcome = domain.LeadOTPNotFound
			return nil
		}
		if err != nil {
			return fmt.Errorf("LEAD_OTP_LOAD_FAILED: %w", err)
		}

		if used || expired {
			result.Outcome = domain.LeadOTPExpired
			return nil
		}
		// The number saved must be the one the OTP was sent to.
		if mobile != lead.MobileNumber {
			result.Outcome = domain.LeadMobileMismatch
			return nil
		}
		if attempts >= maxTries {
			result.Outcome = domain.LeadOTPLocked
			return nil
		}

		// Stored hash is HMAC-SHA256(secret, request_id|otp) — see utils.HashOTPHMAC.
		if !utils.CompareOTPHMAC(hmacSecret, lead.RequestID, otp, hash) {
			attempts++
			locked := attempts >= maxTries
			if _, err := tx.Exec(ctx, `
				UPDATE customer_core.lead_otp
				SET attempts = $2, is_used = is_used OR $3
				WHERE request_id = $1`, lead.RequestID, attempts, locked,
			); err != nil {
				return fmt.Errorf("LEAD_OTP_INCREMENT_FAILED: %w", err)
			}
			if locked {
				result.Outcome = domain.LeadOTPLocked
			} else {
				result.Outcome = domain.LeadOTPInvalid
				result.AttemptsLeft = maxTries - attempts
			}
			return nil // commit the attempt counter
		}

		if _, err := tx.Exec(ctx, `
			UPDATE customer_core.lead_otp
			SET is_used = true, verified_at = now()
			WHERE request_id = $1`, lead.RequestID,
		); err != nil {
			return fmt.Errorf("LEAD_OTP_MARK_VERIFIED_FAILED: %w", err)
		}

		if _, err := tx.Exec(ctx, `
			INSERT INTO customer_core.customer_lead
			  (lead_id, request_id, is_defence_personnel, gender, name,
			   mobile_number, dob, pincode, is_rural, otp_verified_at)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, now())`,
			lead.LeadID, lead.RequestID, lead.IsDefencePersonnel, lead.Gender, lead.Name,
			lead.MobileNumber, lead.DOB, lead.Pincode, lead.IsRural,
		); err != nil {
			return fmt.Errorf("LEAD_INSERT_FAILED: %w", err)
		}

		result.Outcome = domain.LeadVerified
		result.LeadID = lead.LeadID
		return nil
	})
	if err != nil {
		return nil, err
	}
	return result, nil
}

// CreateLead inserts a lead directly, with no OTP step (migration 048). The
// caller is already authenticated by an existing Keycloak session, so
// request_id and otp_verified_at stay NULL.
func (r *CustomerLeadRepository) CreateLead(ctx context.Context, lead *domain.CustomerLead) error {
	ctx, cancel := context.WithTimeout(ctx, r.cfg.GetDuration("db.QueryTimeoutLow"))
	defer cancel()

	if _, err := r.db.Pool.Exec(ctx, `
		INSERT INTO customer_core.customer_lead
		  (lead_id, is_defence_personnel, gender, name,
		   mobile_number, dob, pincode, is_rural)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8)`,
		lead.LeadID, lead.IsDefencePersonnel, lead.Gender, lead.Name,
		lead.MobileNumber, lead.DOB, lead.Pincode, lead.IsRural,
	); err != nil {
		return fmt.Errorf("LEAD_DIRECT_INSERT_FAILED: %w", err)
	}
	return nil
}
