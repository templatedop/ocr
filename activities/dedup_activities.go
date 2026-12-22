package activities

import (
	"context"
	"customer-service/core/workflowdto"
	repo "customer-service/repo/postgres"
)

// DedupActivities — duplicate detection by Aadhaar/PAN hash and name+DOB
type DedupActivities struct {
	Repo *repo.CustomerCPCRepository
}

//─── FindDuplicates ──────────────────────────────────────────────

func (a *DedupActivities) FindDuplicates(
	ctx context.Context,
	input workflowdto.DedupInput,
) (workflowdto.DedupOutput, error) {
	return a.Repo.FindDuplicates(ctx, input)
}
