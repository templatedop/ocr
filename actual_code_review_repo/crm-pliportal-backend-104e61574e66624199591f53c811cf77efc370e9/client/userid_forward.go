package client

import (
	"context"
	"net/http"

	"gitlab.cept.gov.in/it-2.0-common/n-api-server/util/constants"
)

// forwardUserID copies the caller's x-user-id (put on the request context by
// n-api-server) onto an outgoing request to another IT 2.0 service.
//
// Resty and net/http do not forward it automatically (API Security SOP 3.6).
//
// It is deliberately best-effort: when the context carries no x-user-id (GET
// routes, public routes, Temporal activities running outside the request) the
// call proceeds without the header instead of failing. Use it only for
// internal services; never for third parties (UIDAI, SBI e-mandate, ...).
func forwardUserID(ctx context.Context, req *http.Request) {
	if ctx == nil || req == nil {
		return
	}
	if uid, ok := ctx.Value(constants.RequestUserIDContextKey).(string); ok && uid != "" {
		req.Header.Set(string(constants.RequestUserIDContextKey), uid)
	}
}

// ForwardUserID is the exported form of forwardUserID for callers outside this
// package (handlers) that build their own requests to internal IT 2.0 services.
func ForwardUserID(ctx context.Context, req *http.Request) {
	forwardUserID(ctx, req)
}
