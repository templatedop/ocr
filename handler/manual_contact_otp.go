package handler

import (
	"context"
	"errors"

	"github.com/jackc/pgx/v5"

	apierrors "gitlab.cept.gov.in/it-2.0-common/n-api-errors"
	log "gitlab.cept.gov.in/it-2.0-common/n-api-log"

	repo "customer-service/repo/postgres"
)

const (
	manualOTPPurposeMobile = "NEW_MOBILE"
	manualOTPPurposeEmail  = "NEW_EMAIL"
)

// requireVerifiedNewContact blocks the manual mobile / email change journey from
// moving past indexing until the NEW contact has been OTP-verified. purpose is
// NEW_MOBILE or NEW_EMAIL.
func requireVerifiedNewContact(ctx context.Context, otpRepo *repo.OTPRepository, requestID, purpose string) error {
	otp, err := otpRepo.GetLatestSuccessfulOTP(ctx, requestID)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return errNewContactNotVerified
		}
		log.Error(ctx, "requireVerifiedNewContact: failed to load OTP for %s: %v", requestID, err)
		return err
	}
	if otp == nil || !otp.IsVerified || otp.Purpose != purpose {
		return errNewContactNotVerified
	}
	return nil
}

var errNewContactNotVerified = &apierrors.AppError{
	Code:    422,
	Message: "The new contact has not been verified by OTP yet. Verify the OTP sent to the new number/email first.",
}

// errNewContactLocked is returned when data entry tries to substitute a
// different number / email than the one that was OTP-verified at indexing.
var errNewContactLocked = &apierrors.AppError{
	Code:    422,
	Message: "The new number/email was verified by OTP at indexing and cannot be changed. Create a new request for a different value.",
}
