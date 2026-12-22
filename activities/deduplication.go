package activities

import (
	"context"
	"customer-service/core/dto"
	"time"

	"github.com/google/uuid"
	"go.temporal.io/sdk/activity"
)

// [FR-CUST-014] RunDeduplicationCheck combines deduplication check and logging in single DB round-trip
func (a *Activities) RunDeduplicationCheck(ctx context.Context, input dto.DedupInput) (*dto.DedupOutput, error) {
	logger := activity.GetLogger(ctx)
	logger.Info("RunDeduplicationCheck activity started", "first_name", input.FirstName, "last_name", input.LastName)

	startTime := time.Now()
	eventID := uuid.New().String()

	// Single repository call combining deduplication check and logging
	matches, err := a.deduplicationRepo.RunCheckAndLog(ctx, input, eventID)
	if err != nil {
		// Return the error: an empty result here would read as "no duplicates"
		// and let the caller create a customer that was never checked.
		logger.Error("Deduplication check failed", "error", err.Error())
		return nil, err
	}

	duration := int(time.Since(startTime).Milliseconds())

	output := &dto.DedupOutput{
		MatchesFound: len(matches),
		Matches:      matches,
	}

	logger.Info("RunDeduplicationCheck activity completed", "matches_found", len(matches), "duration_ms", duration)
	return output, nil
}
