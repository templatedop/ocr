package postgres

import (
	"context"
	"customer-service/core/domain"
	"fmt"

	sq "github.com/Masterminds/squirrel"
	"github.com/jackc/pgx/v5"
	config "gitlab.cept.gov.in/it-2.0-common/api-config"
	dblib "gitlab.cept.gov.in/it-2.0-common/n-api-db"
)

type OTPRepository struct {
	db  *dblib.DB
	cfg *config.Config
}

func NewOTPRepository(
	db *dblib.DB,
	cfg *config.Config,
) *OTPRepository {
	return &OTPRepository{
		db:  db,
		cfg: cfg,
	}
}

func (r *OTPRepository) CreateOTP(
	ctx context.Context,
	otp *domain.OTPVerification,
) error {

	cCtx, cancel := context.WithTimeout(ctx, r.cfg.GetDuration("db.QueryTimeoutLow"))
	defer cancel()

	query := `
	INSERT INTO customer_core.otp_verification
	(
		otp_id,
		request_id,
		customer_id,
		otp_hash,
		delivery_type,
		purpose,
		mobile_number,
		email_address,
		attempts,
		max_attempts,
		is_verified,
		is_used,
		expires_at,
		sms_status,
		sms_provider,
		sms_message_id,
		created_by
	)
	VALUES
	(
		$1,$2,$3,$4,$5,$6,$7,$8,
		$9,$10,$11,$12,$13,$14,$15,$16,$17
	)
	`

	_, err := r.db.Pool.Exec(
		cCtx,
		query,
		otp.OTPID,
		otp.RequestID,
		otp.CustomerID,
		otp.OTPHash,
		otp.DeliveryType,
		otp.Purpose,
		otp.MobileNumber,
		otp.EmailAddress,
		otp.Attempts,
		otp.MaxAttempts,
		otp.IsVerified,
		otp.IsUsed,
		otp.ExpiresAt,
		otp.SMSStatus,
		otp.SMSProvider,
		otp.SMSMessageID,
		otp.CreatedBy,
	)

	if err != nil {
		return fmt.Errorf("OTP_CREATE_FAILED: %w", err)
	}

	return nil
}

func (r *OTPRepository) GetActiveOTP(
	ctx context.Context,
	requestID string,
	purpose string,
) (*domain.OTPVerification, error) {

	cCtx, cancel := context.WithTimeout(
		ctx,
		r.cfg.GetDuration("db.QueryTimeoutLow"),
	)
	defer cancel()

	builder := dblib.Psql.
		Select(
			"otp_id",
			"request_id",
			"customer_id",
			"otp_hash",
			"delivery_type",
			"purpose",
			"mobile_number",
			"email_address",
			"attempts",
			"max_attempts",
			"is_verified",
			"is_used",
			"created_at",
			"expires_at",
			"verified_at",
			"sms_status",
			"sms_provider",
			"sms_message_id",
			"created_by",
		).
		From("customer_core.otp_verification").
		Where(sq.Eq{
			"request_id":  requestID,
			"purpose":     purpose,
			"is_used":     false,
			"is_verified": false,
		}).
		Where("expires_at > NOW()").
		OrderBy("created_at DESC").
		Limit(1)

	result, err := dblib.SelectOne(
		cCtx,
		r.db,
		builder,
		pgx.RowToStructByName[domain.OTPVerification],
	)

	if err != nil {
		return nil, fmt.Errorf("OTP_FETCH_FAILED: %w", err)
	}

	return &result, nil
}

func (r *OTPRepository) IncrementAttempts(
	ctx context.Context,
	otpID string,
) error {

	cCtx, cancel := context.WithTimeout(ctx, r.cfg.GetDuration("db.QueryTimeoutLow"))
	defer cancel()

	_, err := r.db.Pool.Exec(
		cCtx,
		`
		UPDATE customer_core.otp_verification
		SET attempts = attempts + 1
		WHERE otp_id=$1
		`,
		otpID,
	)

	if err != nil {
		return fmt.Errorf("OTP_INCREMENT_ATTEMPTS_FAILED: %w", err)
	}

	return nil
}

func (r *OTPRepository) MarkVerified(
	ctx context.Context,
	otpID string,
) error {

	cCtx, cancel := context.WithTimeout(ctx, r.cfg.GetDuration("db.QueryTimeoutLow"))
	defer cancel()

	_, err := r.db.Pool.Exec(
		cCtx,
		`
		UPDATE customer_core.otp_verification
		SET
			is_verified = true,
			is_used = true,
			verified_at = NOW()
		WHERE otp_id=$1
		`,
		otpID,
	)

	if err != nil {
		return fmt.Errorf("OTP_MARK_VERIFIED_FAILED: %w", err)
	}

	return nil
}

func (r *OTPRepository) InvalidateActiveOTPs(
	ctx context.Context,
	requestID string,
) error {

	cCtx, cancel := context.WithTimeout(ctx, r.cfg.GetDuration("db.QueryTimeoutLow"))
	defer cancel()

	_, err := r.db.Pool.Exec(
		cCtx,
		`
		UPDATE customer_core.otp_verification
		SET is_used = true
		WHERE request_id=$1
		  AND is_used=false
		  AND is_verified=false
		`,
		requestID,
	)

	if err != nil {
		return fmt.Errorf("OTP_INVALIDATE_FAILED: %w", err)
	}

	return nil
}

func (r *OTPRepository) GetOTPByReferenceID(
	ctx context.Context,
	otpID string,
) (*domain.OTPVerification, error) {

	cCtx, cancel := context.WithTimeout(ctx, r.cfg.GetDuration("db.QueryTimeoutLow"))
	defer cancel()

	builder := dblib.Psql.
		Select(
			"otp_id",
			"request_id",
			"customer_id",
			"otp_hash",
			"delivery_type",
			"purpose",
			"mobile_number",
			"email_address",
			"attempts",
			"max_attempts",
			"is_verified",
			"is_used",
			"created_at",
			"expires_at",
			"verified_at",
			"sms_status",
			"sms_provider",
			"sms_message_id",
			"created_by",
		).
		From("customer_core.otp_verification").
		Where(sq.Eq{
			"otp_id":      otpID,
			"is_used":     false,
			"is_verified": false,
		}).
		Where("expires_at > NOW()").
		OrderBy("created_at DESC").
		Limit(1)

	result, err := dblib.SelectOne(
		cCtx,
		r.db,
		builder,
		pgx.RowToStructByName[domain.OTPVerification],
	)
	if err != nil {
		return nil, fmt.Errorf("OTP_FETCH_FAILED: %w", err)
	}

	return &result, nil
}

// CountActiveOTPGenerations returns the number of OTPs generated for the
// request that are still within the active OTP validity window.
//
// Used for OTP generation rate limiting.
func (r *OTPRepository) CountActiveOTPGenerations(
	ctx context.Context,
	requestID string,
) (int, error) {

	cCtx, cancel := context.WithTimeout(
		ctx,
		r.cfg.GetDuration("db.QueryTimeoutLow"),
	)
	defer cancel()

	var count int

	err := r.db.Pool.QueryRow(
		cCtx,
		`
		SELECT COUNT(*)
		FROM customer_core.otp_verification
		WHERE request_id = $1
		  AND expires_at > NOW()
		`,
		requestID,
	).Scan(&count)

	if err != nil {
		return 0,
			fmt.Errorf(
				"OTP_COUNT_ACTIVE_FAILED: %w",
				err,
			)
	}

	return count, nil
}

// GetLatestSuccessfulOTP returns the latest OTP that was successfully delivered.
// Failed delivery attempts should not participate in cooldown calculation.
func (r *OTPRepository) GetLatestSuccessfulOTP(
	ctx context.Context,
	requestID string,
) (*domain.OTPVerification, error) {

	cCtx, cancel := context.WithTimeout(
		ctx,
		r.cfg.GetDuration("db.QueryTimeoutLow"),
	)
	defer cancel()

	builder := dblib.Psql.
		Select(
			"otp_id",
			"request_id",
			"customer_id",
			"otp_hash",
			"delivery_type",
			"purpose",
			"mobile_number",
			"email_address",
			"attempts",
			"max_attempts",
			"is_verified",
			"is_used",
			"created_at",
			"expires_at",
			"verified_at",
			"sms_status",
			"sms_provider",
			"sms_message_id",
			"created_by",
		).
		From("customer_core.otp_verification").
		Where(
			sq.Eq{
				"request_id": requestID,
			},
		).
		Where(
			"(" +
				"(delivery_type='SMS' AND sms_status='SUCCESS') " +
				"OR " +
				"(delivery_type='EMAIL')" +
				")",
		).
		OrderBy(
			"created_at DESC",
		).
		Limit(1)

	result, err := dblib.SelectOne(
		cCtx,
		r.db,
		builder,
		pgx.RowToStructByName[domain.OTPVerification],
	)

	if err != nil {
		return nil,
			fmt.Errorf(
				"OTP_FETCH_LATEST_SUCCESS_FAILED: %w",
				err,
			)
	}

	return &result, nil
}

// MarkUsed marks the OTP as used after it expires.
func (r *OTPRepository) MarkUsed(
	ctx context.Context,
	otpID string,
) error {

	cCtx, cancel := context.WithTimeout(
		ctx,
		r.cfg.GetDuration("db.QueryTimeoutLow"),
	)
	defer cancel()

	_, err := r.db.Pool.Exec(
		cCtx,
		`
		UPDATE customer_core.otp_verification
		SET is_used = true
		WHERE otp_id = $1
		`,
		otpID,
	)

	if err != nil {
		return fmt.Errorf(
			"OTP_MARK_USED_FAILED: %w",
			err,
		)
	}

	return nil
}

// ExpireActiveOTPs marks all active OTPs for the given request and purpose as used.
// This is called before generating a new OTP during resend so that only the
// latest OTP remains valid.
func (r *OTPRepository) ExpireActiveOTPs(
	ctx context.Context,
	requestID string,
	purpose string,
) error {

	cCtx, cancel := context.WithTimeout(
		ctx,
		r.cfg.GetDuration("db.QueryTimeoutLow"),
	)
	defer cancel()

	builder := dblib.Psql.
		Update("customer_core.otp_verification").
		Set("is_used", true).
		Where(sq.Eq{
			"request_id":  requestID,
			"purpose":     purpose,
			"is_used":     false,
			"is_verified": false,
		})

	sql, args, err := builder.ToSql()
	if err != nil {
		return fmt.Errorf("OTP_EXPIRE_BUILD_FAILED: %w", err)
	}

	if _, err := r.db.Exec(cCtx, sql, args...); err != nil {
		return fmt.Errorf("OTP_EXPIRE_FAILED: %w", err)
	}

	return nil
}

// GetActiveOTPByMobile fetches the latest active (unverified, unused, not expired) OTP for a mobile number.
func (r *OTPRepository) GetActiveOTPByMobile(
	ctx context.Context,
	mobileNumber string,
) (*domain.OTPVerification, error) {

	cCtx, cancel := context.WithTimeout(
		ctx,
		r.cfg.GetDuration("db.QueryTimeoutLow"),
	)
	defer cancel()

	builder := dblib.Psql.
		Select(
			"otp_id",
			"request_id",
			"customer_id",
			"otp_hash",
			"delivery_type",
			"purpose",
			"mobile_number",
			"email_address",
			"attempts",
			"max_attempts",
			"is_verified",
			"is_used",
			"created_at",
			"expires_at",
			"verified_at",
			"sms_status",
			"sms_provider",
			"sms_message_id",
			"created_by",
		).
		From("customer_core.otp_verification").
		Where(sq.Eq{
			"mobile_number": mobileNumber,
			"is_used":       false,
			"is_verified":   false,
		}).
		Where("expires_at > NOW()").
		OrderBy("created_at DESC").
		Limit(1)

	result, err := dblib.SelectOne(
		cCtx,
		r.db,
		builder,
		pgx.RowToStructByName[domain.OTPVerification],
	)

	if err != nil {
		return nil, fmt.Errorf("OTP_FETCH_BY_MOBILE_FAILED: %w", err)
	}

	return &result, nil
}

// InvalidateActiveOTPsByMobile marks all active OTPs for the given mobile as used.
func (r *OTPRepository) InvalidateActiveOTPsByMobile(
	ctx context.Context,
	mobileNumber string,
) error {

	cCtx, cancel := context.WithTimeout(ctx, r.cfg.GetDuration("db.QueryTimeoutLow"))
	defer cancel()

	_, err := r.db.Pool.Exec(
		cCtx,
		`
		UPDATE customer_core.otp_verification
		SET is_used = true
		WHERE mobile_number = $1
		  AND is_used = false
		  AND is_verified = false
		`,
		mobileNumber,
	)

	if err != nil {
		return fmt.Errorf("OTP_INVALIDATE_BY_MOBILE_FAILED: %w", err)
	}

	return nil
}

