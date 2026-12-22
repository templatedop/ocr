package postgres

import (
	"context"
	"time"

	log "gitlab.cept.gov.in/it-2.0-common/n-api-log"
)

// slowStepThreshold is how long one step of a repository call may take before
// it is logged. It exists to find where a slow request spends its time
// (a database step versus something outside the repository); fast calls log
// nothing.
const slowStepThreshold = 500 * time.Millisecond

// logSlowStep logs op/step when it has taken at least slowStepThreshold since
// start.
func logSlowStep(ctx context.Context, op, step string, start time.Time) {
	if d := time.Since(start); d >= slowStepThreshold {
		log.Warn(ctx, "%s: slow step %q took %s", op, step, d.Round(time.Millisecond))
	}
}
