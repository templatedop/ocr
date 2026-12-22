// Package handler — Customer ID (CID) authorization context helpers.
//
// The N-API gateway propagates the authenticated actor's identity into the
// request context as HTTP headers (see n-api-server route.fromGinCtx, which sets
// the "RequestHeaders" context value). The CID merge/unmerge journeys read the
// actor id, role and (for the portal) the authenticated customer id from those
// headers rather than trusting client-supplied body/query fields:
//
//	X-User-Id      → the staff/operator user id (audit actor)
//	X-User-Role    → the actor's role (authorization)
//	X-Customer-Id  → the authenticated portal customer id (ownership)
//
// This is the framework-native authentication boundary; business handlers must
// resolve authorization from it instead of from request payloads (BR-CIDM-009,
// BR-CIDM-017, FR-CIDM-005/010/012).
package handler

import (
	"net/http"
	"strconv"
	"strings"

	serverRoute "gitlab.cept.gov.in/it-2.0-common/n-api-server/route"
)

// requestHeadersCtxKey is the context key under which n-api-server stores the
// inbound *http.Header for downstream use.
const requestHeadersCtxKey = "RequestHeaders"

// cidHeaders returns the propagated inbound request headers, or an empty set.
func cidHeaders(sctx *serverRoute.Context) http.Header {
	if v := sctx.Ctx.Value(requestHeadersCtxKey); v != nil {
		if h, ok := v.(http.Header); ok {
			return h
		}
	}
	return http.Header{}
}

// cidActorRole returns the authenticated actor's role (upper-cased), or "".
func cidActorRole(sctx *serverRoute.Context) string {
	return strings.ToUpper(strings.TrimSpace(cidHeaders(sctx).Get("X-User-Role")))
}

// cidActorID returns the authenticated actor's user id, or "".
func cidActorID(sctx *serverRoute.Context) string {
	return strings.TrimSpace(cidHeaders(sctx).Get("X-User-Id"))
}

// cidAuthCustomerID returns the authenticated portal customer id from the
// X-Customer-Id header. ok is false when the header is absent or invalid.
func cidAuthCustomerID(sctx *serverRoute.Context) (int64, bool) {
	raw := strings.TrimSpace(cidHeaders(sctx).Get("X-Customer-Id"))
	if raw == "" {
		return 0, false
	}
	id, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || id <= 0 {
		return 0, false
	}
	return id, true
}

// cidIsSupervisor reports whether the role is permitted to initiate an unmerge
// (BR-CIDM-009 / FR-CIDM-005: CPC Supervisor, Divisional Head or admin only).
func cidIsSupervisor(role string) bool {
	switch role {
	case "CPC_SUPERVISOR", "DIVISIONAL_HEAD", "ADMIN", "SUPERVISOR", "CIRCLE_HEAD":
		return true
	default:
		return false
	}
}
