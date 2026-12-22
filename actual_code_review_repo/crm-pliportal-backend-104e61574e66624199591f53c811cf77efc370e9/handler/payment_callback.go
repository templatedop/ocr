// Package handler — PMTGW inbound callback (migration 032).
//
// Kept deliberately thin per the integration doc's explicit instruction: the
// callback handler validates the shared secret, awaits
// PaymentPersistCallbackWorkflow (fast — a single DB write), returns the ACK
// immediately, 200 OK, then — only if final_status == SUCCESS — STARTS
// PaymentAuthorizeWorkflow WITHOUT waiting on it, so the beimscollections
// authorize call (and its retries) run decoupled from this response (see
// docs/PMTGW_Backend_Implementation.md §7).
package handler

import (
	"fmt"
	"net/http"
	"strings"

	"go.temporal.io/sdk/client"

	apierrors "gitlab.cept.gov.in/it-2.0-common/n-api-errors"
	log "gitlab.cept.gov.in/it-2.0-common/n-api-log"
	serverRoute "gitlab.cept.gov.in/it-2.0-common/n-api-server/route"

	resp "customer-service/handler/response"
	"customer-service/workflows"
)

// Callback receives the inbound PMTGW webhook.
func (h *PaymentHandler) Callback(
	sctx *serverRoute.Context,
	req PaymentCallbackRequest,
) (*resp.PaymentCallbackAckResponse, error) {
	configured := h.cfg.GetString("pmtgw.callback.sharedsecret")

	// Read shared secret strictly from HTTP Headers only
	var receivedSecret string
	if v := sctx.Ctx.Value("RequestHeaders"); v != nil {
		if hdrs, ok := v.(http.Header); ok {
			for _, k := range []string{"X-Shared-Secret", "Shared-Secret", "X-Callback-Secret", "X-API-Key", "shared_secret"} {
				if val := strings.TrimSpace(hdrs.Get(k)); val != "" {
					receivedSecret = val
					break
				}
			}
		}
	}

	if configured != "" && receivedSecret != configured {
		log.Error(sctx.Ctx, "Callback: shared secret header mismatch or missing for txn=%s indent=%s", req.TransactionID, req.IndentID)
		return nil, &apierrors.AppError{Code: 401, Message: "Invalid or missing callback shared secret in header."}
	}

	// Step 1: persist + ACK. Awaited — a single fast DB write, per the
	// integration doc's "not to include heavy App/DB logic" instruction.
	persistWorkflowID := fmt.Sprintf("pmtgw-callback-%s-%s", req.TransactionID, req.IndentID)
	persistOptions := client.StartWorkflowOptions{ID: persistWorkflowID, TaskQueue: workflows.TaskQueue}

	we, err := h.tc.ExecuteWorkflow(sctx.Ctx, persistOptions, workflows.PaymentPersistCallbackWorkflow, workflows.PaymentCallbackWorkflowInput{
		Payload: req.ToDTO(),
	})
	if err != nil {
		log.Error(sctx.Ctx, "Callback: failed to start PaymentPersistCallbackWorkflow for %s/%s: %v", req.TransactionID, req.IndentID, err)
		return nil, err
	}

	var result workflows.PaymentCallbackWorkflowResult
	if err := we.Get(sctx.Ctx, &result); err != nil {
		log.Error(sctx.Ctx, "Callback: PaymentPersistCallbackWorkflow failed for %s/%s: %v", req.TransactionID, req.IndentID, err)
		return nil, &apierrors.AppError{Code: 502, Message: "Failed to process payment callback."}
	}

	// The callback only stores the result and ACKs. It does NOT book the collection:
	// booking is started by the status check (ensureAuthorized, from the stored
	// final_status, in payment.go) and re-driven by the reconciliation sweep, so the
	// /v1/collections/authorize call is never made from this endpoint.

	log.Info(sctx.Ctx, "Callback: ACKed txn=%s indent=%s final_status=%s",
		result.TransactionID, result.IndentID, result.FinalStatus)
	return resp.NewPaymentCallbackAckResponse(result.CallbackAckStatus, result.CallbackAckTime), nil
}
