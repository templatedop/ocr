package workflows

import (
	"fmt"
	"time"

	"go.temporal.io/sdk/temporal"
	"go.temporal.io/sdk/workflow"

	"customer-service/activities"
)

// TFAMode defines the verification mode for 2FA.
type TFAMode string

const (
	// TFAModeSingle: A single OTP is sent and verified on the primary channel.
	TFAModeSingle TFAMode = "SINGLE"
	
	// TFAModeSequential: Primary channel first; if it fails or hits max attempts, fallback to secondary channel.
	TFAModeSequential TFAMode = "SEQUENTIAL"
	
	// TFAModeDual: Two different OTPs are sent (e.g., one to mobile, one to email) and both must be verified.
	TFAModeDual TFAMode = "DUAL"
)

// TFAConfig defines the configuration for the reusable 2FA workflow component.
type TFAConfig struct {
	RequestID        string
	TicketNumber     string
	CustomerID       int64
	Mode             TFAMode
	PrimaryChannel   activities.DeliveryChannel
	SecondaryChannel activities.DeliveryChannel
	// In DUAL mode, both channels are used simultaneously to send separate OTPs.

	// Timeout is the window the customer has to confirm/cancel with the 2FA
	// (2nd) OTP. If zero, defaultTFATimeout (15 min) is used so existing
	// callers keep their current behavior.
	Timeout time.Duration

	// AllowWithdrawal, when true, lets the customer withdraw the request
	// manually during the 2FA window without submitting the 2nd OTP — the
	// helper then listens for the "withdrawal_requested" signal and returns
	// (false, nil), which callers map to WITHDRAWN.
	AllowWithdrawal bool

	// DecidedBy, when set, receives the updated_by of the confirm / cancel
	// update that decided the request, so the caller can stamp it on
	// service_request.updated_by.
	DecidedBy *string
}

// SignalWithdrawalRequested is sent when a customer manually withdraws a
// request that is waiting on 2FA confirmation.
const SignalWithdrawalRequested = "withdrawal_requested"

// WithdrawalSignalPayload is the (optional) body of the withdrawal_requested
// signal: who withdrew the request (IMS user / customer id). Senders that pass
// nil still work — the receiver then falls back to its default actor.
type WithdrawalSignalPayload struct {
	UpdatedBy string `json:"updated_by,omitempty"`
}

// defaultTFATimeout is the fallback 2FA confirmation window when a TFAConfig
// does not set an explicit Timeout.
const defaultTFATimeout = 15 * time.Minute

// ErrTFATimeout is returned by WaitFor2FAConfirmation when the confirmation
// window elapses before the customer submits the 2nd OTP. Callers can compare
// against it to distinguish a timeout (window expired) from other errors or a
// deliberate cancellation.
var ErrTFATimeout = fmt.Errorf("confirmation timeout")

// WaitFor2FAConfirmation is a reusable workflow helper that generates, sends, and waits for a 2FA confirmation.
// It returns true if the customer confirmed successfully, or false if they canceled (or if it errored out).
func WaitFor2FAConfirmation(ctx workflow.Context, cfg TFAConfig) (bool, error) {
	logger := workflow.GetLogger(ctx)
	logger.Info("Starting 2FA Verification", "requestID", cfg.RequestID, "mode", cfg.Mode)

	// Generate OTPs
	var primaryOTP, secondaryOTP string
	_ = workflow.SideEffect(ctx, func(ctx workflow.Context) interface{} {
		return fmt.Sprintf("%06d", time.Now().UnixNano()%1000000)
	}).Get(&primaryOTP)

	if cfg.Mode == TFAModeDual {
		_ = workflow.SideEffect(ctx, func(ctx workflow.Context) interface{} {
			// Generate a different OTP for the secondary channel
			return fmt.Sprintf("%06d", (time.Now().UnixNano()/2)%1000000)
		}).Get(&secondaryOTP)
	}

	// Set activity options for OTP delivery
	actCtx := workflow.WithActivityOptions(ctx, workflow.ActivityOptions{
		StartToCloseTimeout: time.Minute * 2,
		RetryPolicy: &temporal.RetryPolicy{
			InitialInterval:    time.Second * 5,
			BackoffCoefficient: 2.0,
			MaximumInterval:    time.Minute,
			MaximumAttempts:    3,
		},
	})

	// Compute confirmation window deadline before sending so resend responses can report it.
	timeout := cfg.Timeout
	if timeout <= 0 {
		timeout = defaultTFATimeout
	}
	deadline := workflow.Now(ctx).Add(timeout)

	// Send OTP(s) based on mode
	if err := send2FAOTPs(ctx, actCtx, cfg, primaryOTP, secondaryOTP); err != nil {
		logger.Error("Failed to send 2FA OTP", "mode", cfg.Mode, "error", err)
		return false, err
	}

	// Register update handlers to wait for user confirmation or cancellation
	var confirmationDecision string
	resends := 0
	lastSentAt := workflow.Now(ctx)
	closed := false
	
	// Single / Sequential verification handler
	err := workflow.SetUpdateHandlerWithOptions(ctx, UpdateConfirmChange,
		func(uctx workflow.Context, p ConfirmChangePayload) (bool, error) {
			if confirmationDecision != "" {
				return false, fmt.Errorf("decision already recorded")
			}
			if p.TwoFactorOTP != primaryOTP {
				return false, fmt.Errorf("invalid 2FA OTP")
			}
			if cfg.DecidedBy != nil {
				*cfg.DecidedBy = p.UpdatedBy
			}
			confirmationDecision = "CONFIRM"
			return true, nil
		},
		workflow.UpdateHandlerOptions{})
	if err != nil {
		logger.Error("Failed to set confirm update handler", "error", err)
		return false, err
	}

	// Dual verification handler
	err = workflow.SetUpdateHandlerWithOptions(ctx, "confirm_dual_change",
		func(uctx workflow.Context, p ConfirmDualChangePayload) (bool, error) {
			if confirmationDecision != "" {
				return false, fmt.Errorf("decision already recorded")
			}
			if p.PrimaryOTP != primaryOTP || p.SecondaryOTP != secondaryOTP {
				return false, fmt.Errorf("invalid 2FA OTP(s)")
			}
			confirmationDecision = "CONFIRM"
			return true, nil
		},
		workflow.UpdateHandlerOptions{})
	if err != nil {
		logger.Error("Failed to set confirm dual update handler", "error", err)
		return false, err
	}

	// Cancellation handler
	err = workflow.SetUpdateHandlerWithOptions(ctx, UpdateCancelChange,
		func(uctx workflow.Context, p CancelChangePayload) (bool, error) {
			if confirmationDecision != "" {
				return false, fmt.Errorf("decision already recorded")
			}
			if cfg.Mode == TFAModeDual {
				return false, fmt.Errorf("use cancel_dual_change for dual OTP mode")
			}
			if p.TwoFactorOTP != primaryOTP {
				return false, fmt.Errorf("invalid 2FA OTP for cancellation")
			}
			if cfg.DecidedBy != nil {
				*cfg.DecidedBy = p.UpdatedBy
			}
			confirmationDecision = "CANCEL"
			return true, nil
		},
		workflow.UpdateHandlerOptions{})
	if err != nil {
		logger.Error("Failed to set cancel update handler", "error", err)
		return false, err
	}

	if err := workflow.SetUpdateHandler(ctx, UpdateResendOTP, func(uctx workflow.Context) (*activities.OTPRequestResult, error) {
		if closed || confirmationDecision != "" {
			return nil, fmt.Errorf("OTP verification closed")
		}
		if err := checkOTPResendPolicy(workflow.Now(uctx), lastSentAt, resends); err != nil {
			return nil, err
		}

		var newPrimaryOTP, newSecondaryOTP string
		_ = workflow.SideEffect(uctx, func(ctx workflow.Context) interface{} {
			return fmt.Sprintf("%06d", (time.Now().UnixNano()+int64(resends+1))%1000000)
		}).Get(&newPrimaryOTP)
		if cfg.Mode == TFAModeDual {
			_ = workflow.SideEffect(uctx, func(ctx workflow.Context) interface{} {
				return fmt.Sprintf("%06d", (time.Now().UnixNano()/2+int64(resends+1))%1000000)
			}).Get(&newSecondaryOTP)
		}

		if err := send2FAOTPs(uctx, actCtx, cfg, newPrimaryOTP, newSecondaryOTP); err != nil {
			logger.Error("Failed to resend 2FA OTP", "mode", cfg.Mode, "error", err)
			return nil, err
		}

		primaryOTP = newPrimaryOTP
		if cfg.Mode == TFAModeDual {
			secondaryOTP = newSecondaryOTP
		}
		resends++
		lastSentAt = workflow.Now(uctx)

		return &activities.OTPRequestResult{
			OTPReferenceID: cfg.RequestID,
			ExpiresAt:      deadline,
		}, nil
	}); err != nil {
		logger.Error("Failed to set resend OTP update handler", "error", err)
		return false, err
	}

	// Manual withdrawal: let the customer withdraw the request during the 2FA
	// window without the 2nd OTP. A background handler waits for the
	// withdrawal_requested signal and records the decision so the Await below
	// unblocks. Only enabled when the caller opts in.
	if cfg.AllowWithdrawal {
		withdrawCh := workflow.GetSignalChannel(ctx, SignalWithdrawalRequested)
		workflow.Go(ctx, func(gctx workflow.Context) {
			var wp WithdrawalSignalPayload
			withdrawCh.Receive(gctx, &wp)
			if confirmationDecision == "" {
				if cfg.DecidedBy != nil && wp.UpdatedBy != "" {
					*cfg.DecidedBy = wp.UpdatedBy
				}
				confirmationDecision = "WITHDRAW"
			}
		})
	}

	// Block until a decision is made or the confirmation window elapses.
	// The window defaults to 15 minutes but callers may override it (e.g. the
	// aadhaar address-change flow uses 30 minutes for the 2nd OTP).
	ok, _ := workflow.AwaitWithTimeout(ctx, timeout, func() bool {
		return confirmationDecision != ""
	})
	closed = true

	if !ok {
		logger.Info("2FA confirmation timed out", "timeout", timeout)
		return false, ErrTFATimeout
	}

	// CANCEL (OTP-verified cancel) and WITHDRAW (manual withdrawal) both mean
	// the change should not proceed; the caller maps (false, nil) to WITHDRAWN.
	if confirmationDecision == "CANCEL" || confirmationDecision == "WITHDRAW" {
		logger.Info("2FA not confirmed", "decision", confirmationDecision, "requestID", cfg.RequestID)
		return false, nil
	}

	return true, nil
}

func send2FAOTPs(ctx workflow.Context, actCtx workflow.Context, cfg TFAConfig, primaryOTP, secondaryOTP string) error {
	switch cfg.Mode {
	case TFAModeSingle, TFAModeSequential:
		return workflow.ExecuteActivity(actCtx, "Send2FAOTP", activities.Send2FAOTPInput{
			RequestID:    cfg.RequestID,
			CustomerID:   cfg.CustomerID,
			OTP:          primaryOTP,
			Channel:      cfg.PrimaryChannel,
			TicketNumber: cfg.TicketNumber,
		}).Get(ctx, nil)
	case TFAModeDual:
		return workflow.ExecuteActivity(actCtx, "SendDual2FAOTP", activities.SendDual2FAOTPInput{
			RequestID:        cfg.RequestID,
			CustomerID:       cfg.CustomerID,
			PrimaryOTP:       primaryOTP,
			SecondaryOTP:     secondaryOTP,
			PrimaryChannel:   cfg.PrimaryChannel,
			SecondaryChannel: cfg.SecondaryChannel,
			TicketNumber:     cfg.TicketNumber,
		}).Get(ctx, nil)
	}
	return nil
}

// ConfirmDualChangePayload is the payload for dual OTP confirmation
type ConfirmDualChangePayload struct {
	PrimaryOTP   string `json:"primary_otp"`
	SecondaryOTP string `json:"secondary_otp"`
}
