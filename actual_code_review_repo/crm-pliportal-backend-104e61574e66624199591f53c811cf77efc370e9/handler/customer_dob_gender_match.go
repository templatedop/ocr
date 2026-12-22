package handler

import (
	"errors"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	apierrors "gitlab.cept.gov.in/it-2.0-common/n-api-errors"
	log "gitlab.cept.gov.in/it-2.0-common/n-api-log"
	serverHandler "gitlab.cept.gov.in/it-2.0-common/n-api-server/handler"
	serverRoute "gitlab.cept.gov.in/it-2.0-common/n-api-server/route"

	resp "customer-service/handler/response"
	"customer-service/repo/postgres"
)

// ─────────────────────────────────────────────────────────────────────────────
// Customer date of birth + gender match.
//
//	POST /v1/customer/dob-gender/match   (body: MatchCustomerDOBGenderRequest)
//
// Read-only. Answers matched=true only when both the date of birth and the
// gender sent equal customer_master.date_of_birth and customer_master.gender,
// compared the same way as the eKYC update checks (ensureEKYCDOBMatches /
// ensureEKYCGenderMatches): DOB as YYYY-MM-DD, gender trimmed and case
// insensitive. A DOB or gender missing on record is a mismatch. POST keeps the
// date of birth out of URLs and access logs; neither value is logged.
// ─────────────────────────────────────────────────────────────────────────────

// CustomerDOBGenderMatchHandler serves the DOB + gender match endpoint.
type CustomerDOBGenderMatchHandler struct {
	*serverHandler.Base
	customerRepo *postgres.CustomerRepository
}

// NewCustomerDOBGenderMatchHandler constructs the handler (wired via Uber FX).
func NewCustomerDOBGenderMatchHandler(customerRepo *postgres.CustomerRepository) *CustomerDOBGenderMatchHandler {
	base := serverHandler.New("CustomerDOBGenderMatch").
		SetPrefix("/v1").
		AddPrefix("")
	return &CustomerDOBGenderMatchHandler{Base: base, customerRepo: customerRepo}
}

// Routes registers the endpoint.
func (h *CustomerDOBGenderMatchHandler) Routes() []serverRoute.Route {
	return []serverRoute.Route{
		serverRoute.POST("/customer/dob-gender/match", h.MatchDOBGender).Name("Match Customer DOB and Gender").UserId("user_id"),
	}
}

// dobGenderMatches compares the values sent with the ones on record.
func dobGenderMatches(dob, gender, recordedDOB, recordedGender string) bool {
	recordedGender = strings.ToUpper(strings.TrimSpace(recordedGender))
	return recordedDOB != "" && recordedGender != "" &&
		dob == recordedDOB &&
		strings.ToUpper(strings.TrimSpace(gender)) == recordedGender
}

// MatchDOBGender handles POST /v1/customer/dob-gender/match.
func (h *CustomerDOBGenderMatchHandler) MatchDOBGender(
	sctx *serverRoute.Context,
	req MatchCustomerDOBGenderRequest,
) (*resp.CustomerDOBGenderMatchResponse, error) {
	dob, err := time.Parse("2006-01-02", strings.TrimSpace(req.DateOfBirth))
	if err != nil {
		return nil, &apierrors.AppError{Code: 422, Message: "date_of_birth must be a valid date in YYYY-MM-DD format"}
	}
	if strings.TrimSpace(req.Gender) == "" {
		return nil, &apierrors.AppError{Code: 422, Message: "gender is required"}
	}

	recordedDOB, err := h.customerRepo.GetDateOfBirth(sctx.Ctx, req.CustomerID)
	if err == nil {
		var recordedGender string
		recordedGender, err = h.customerRepo.GetGender(sctx.Ctx, req.CustomerID)
		if err == nil {
			matched := dobGenderMatches(dob.Format("2006-01-02"), req.Gender, recordedDOB, recordedGender)
			log.Info(sctx.Ctx, "MatchCustomerDOBGender: customer_id=%d matched=%t", req.CustomerID, matched)
			return resp.NewCustomerDOBGenderMatchResponse(req.CustomerID, matched), nil
		}
	}
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, &apierrors.AppError{Code: 404, Message: "customer not found"}
	}
	log.Error(sctx.Ctx, "MatchCustomerDOBGender: customer_id=%d: read record: %v", req.CustomerID, err)
	return nil, &apierrors.AppError{Code: 500, Message: "failed to read customer details"}
}
