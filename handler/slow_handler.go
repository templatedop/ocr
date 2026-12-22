package handler

import (
	"context"
	"time"

	log "gitlab.cept.gov.in/it-2.0-common/n-api-log"
)

// slowHandlerThreshold is how long a handler body may run before it is logged.
// Comparing this with the latency the APM reports for the same route tells
// whether the time is spent inside the handler or before/after it
// (middleware, auth, gateway).
const slowHandlerThreshold = 500 * time.Millisecond

// logSlowHandler is meant to be deferred at the top of a handler.
func logSlowHandler(ctx context.Context, op string, start time.Time) {
	if d := time.Since(start); d >= slowHandlerThreshold {
		log.Warn(ctx, "%s: handler body took %s", op, d.Round(time.Millisecond))
	}
}
