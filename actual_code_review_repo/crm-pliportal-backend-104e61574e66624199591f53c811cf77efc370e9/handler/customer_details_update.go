package handler

import (
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	apierrors "gitlab.cept.gov.in/it-2.0-common/n-api-errors"
	log "gitlab.cept.gov.in/it-2.0-common/n-api-log"
	serverHandler "gitlab.cept.gov.in/it-2.0-common/n-api-server/handler"
	serverRoute "gitlab.cept.gov.in/it-2.0-common/n-api-server/route"

	apiclient "customer-service/client"
	resp "customer-service/handler/response"
	"customer-service/repo/postgres"
)

// ─────────────────────────────────────────────────────────────────────────────
// Customer details and contact update (pre-policy corrections from Policy Issue).
//
//	PUT /v1/policyissue/customer/editdetails   name, DOB, gender, Aadhaar, PAN
//	PUT /v1/policyissue/customer/editcontact   mobile, e-mail
//
// Both run the same rules (applyCustomerChange):
//
//   - is_dob_editable false: nothing is changed (eKYC or not); 200 with
//     updated=false, and every field sent listed as ignored.
//   - is_dob_editable true: Policy Issue is asked again
//     (GET /proposals/dob-editability) before anything is written, and its
//     answer wins: false changes nothing, as above. An unreachable or unusable
//     reply refuses the update (fail closed).
//   - eKYC (the customer's flag in customer_core.customer_identity):
//     editdetails changes only edited_pan for an eKYC customer, any other
//     field sent is ignored with a warning; editcontact is not restricted.
//     ekyc_flag is not trusted (a caller could otherwise unlock
//     Aadhaar-verified fields); when it disagrees with the record a warning
//     says so.
//   - A blank value counts as not sent, so a field cannot be cleared here.
//
// Duplicate check (editdetails): an Aadhaar or PAN being saved that already
// belongs to another (non-MERGED) customer is not stored, nothing else is
// updated, and the call fails with 409. If this customer had a different
// number, their own Aadhaar / PAN (whichever matched) is cleared; if the value
// sent is the one they already have (an existing shared value), it is left for
// CID merge. Mobile and e-mail are not duplicate-checked.
//
// Every call is recorded in customer_core.customer_details_update_log
// (migration 068). Only updated_by / updated_at are stamped; no history table.
// ─────────────────────────────────────────────────────────────────────────────

var detailsMobileRe = regexp.MustCompile(`^[6-9][0-9]{9}$`)

// customerDetailsFields is every edited_* field of both endpoints (request
// names), in the order fields are reported back.
var customerDetailsFields = []string{
	"edited_name", "edited_dob", "edited_gender", "edited_aadhar",
	"edited_pan", "edited_mobile", "edited_email",
}

// changeSpec says what differs between the two endpoints.
type changeSpec struct {
	op string // log prefix
	// ekycAllowed are the fields an eKYC customer may still change; nil means
	// every field of the endpoint.
	ekycAllowed []string
}

var (
	detailsChange = changeSpec{op: "UpdateCustomerDetails", ekycAllowed: []string{"edited_pan"}}
	contactChange = changeSpec{op: "UpdateCustomerContact"}
)

// changeCommon holds the fields both requests share.
type changeCommon struct {
	CustomerID    string
	IsDOBEditable *bool
	EKYCFlag      string
	UpdatedBy     string
}

// CustomerDetailsUpdateHandler serves the customer details and contact update endpoints.
type CustomerDetailsUpdateHandler struct {
	*serverHandler.Base
	customerRepo *postgres.CustomerRepository
	policyIssue  *apiclient.PolicyIssueClient
}

// NewCustomerDetailsUpdateHandler constructs the handler (wired via Uber FX).
func NewCustomerDetailsUpdateHandler(customerRepo *postgres.CustomerRepository, policyIssue *apiclient.PolicyIssueClient) *CustomerDetailsUpdateHandler {
	base := serverHandler.New("CustomerDetailsUpdate").
		SetPrefix("/v1").
		AddPrefix("")
	return &CustomerDetailsUpdateHandler{Base: base, customerRepo: customerRepo, policyIssue: policyIssue}
}

// Routes registers the endpoints.
func (h *CustomerDetailsUpdateHandler) Routes() []serverRoute.Route {
	return []serverRoute.Route{
		serverRoute.PUT("/policyissue/customer/editdetails", h.UpdateDetails).Name("Update Customer Details").UserId("updated_by"),
		serverRoute.PUT("/policyissue/customer/editcontact", h.UpdateContact).Name("Update Customer Contact").UserId("updated_by"),
	}
}

// dobEditabilityReply is the part of the Policy Issue DOB editability reply
// that is used. IsDOBEditable is a pointer so a reply without it is unusable,
// not "not editable".
type dobEditabilityReply struct {
	IsDOBEditable  *bool  `json:"is_dob_editable"`
	Message        string `json:"message"`
	CustomerID     *int64 `json:"customer_id"`
	ProposalNumber string `json:"proposal_number"`
}

// recheckDOBEditable asks Policy Issue whether the customer's DOB may be
// edited. It returns the answer and Policy Issue's message, or an error that
// refuses the update.
func (h *CustomerDetailsUpdateHandler) recheckDOBEditable(sctx *serverRoute.Context, op string, customerID int64) (bool, string, error) {
	env, err := h.policyIssue.GetDOBEditability(upstreamCtx(sctx), customerID, apiclient.DOBEditabilityChannel)
	if err != nil {
		log.Error(sctx.Ctx, "%s: customer_id=%d: DOB editability check: %v", op, customerID, err)
		return false, "", upstreamAppError(policyIssueServiceLabel, err)
	}
	var reply dobEditabilityReply
	if err := json.Unmarshal(env.Data, &reply); err != nil || reply.IsDOBEditable == nil {
		log.Error(sctx.Ctx, "%s: customer_id=%d: unusable DOB editability reply: %v", op, customerID, err)
		return false, "", &apierrors.AppError{Code: 502, Message: policyIssueServiceLabel + " returned an unusable DOB editability response"}
	}
	if reply.CustomerID != nil && *reply.CustomerID != customerID {
		// Seen on dev: customer_id=10115678 answered with customer_id 1011.
		log.Warn(sctx.Ctx, "%s: DOB editability reply is for customer_id=%d, asked for %d (proposal %s)",
			op, *reply.CustomerID, customerID, reply.ProposalNumber)
	}
	return *reply.IsDOBEditable, reply.Message, nil
}

// parsePositiveID parses a numeric id sent as a string.
func parsePositiveID(s string) (int64, bool) {
	n, err := strconv.ParseInt(strings.TrimSpace(s), 10, 64)
	return n, err == nil && n > 0
}

// parseEKYCFlag reads ekyc_flag: sent is false for a blank value, ok is false
// for a value that is not true/false, Y/N, yes/no or 1/0.
func parseEKYCFlag(s string) (value, sent, ok bool) {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "":
		return false, false, true
	case "true", "y", "yes", "1":
		return true, true, true
	case "false", "n", "no", "0":
		return false, true, true
	}
	return false, true, false
}

// sentCustomerDetails returns the trimmed value of every edited_* field of an
// editdetails request; a blank value is not sent.
func sentCustomerDetails(req *UpdateCustomerDetailsRequest) map[string]string {
	sent := make(map[string]string)
	addSent(sent, "edited_name", req.EditedName)
	addSent(sent, "edited_dob", req.EditedDOB)
	addSent(sent, "edited_gender", req.EditedGender)
	addSent(sent, "edited_aadhar", req.EditedAadhar)
	addSent(sent, "edited_pan", req.EditedPAN)
	return sent
}

// sentCustomerContact returns the trimmed edited_mobile / edited_email of an
// editcontact request; a blank value is not sent.
func sentCustomerContact(req *UpdateCustomerContactRequest) map[string]string {
	sent := make(map[string]string)
	addSent(sent, "edited_mobile", req.EditedMobile)
	addSent(sent, "edited_email", req.EditedEmail)
	return sent
}

func addSent(sent map[string]string, name, v string) {
	if s := strings.TrimSpace(v); s != "" {
		sent[name] = s
	}
}

// orderedFields returns the names in sent, in customerDetailsFields order.
func orderedFields(sent map[string]string) []string {
	var out []string
	for _, f := range customerDetailsFields {
		if _, ok := sent[f]; ok {
			out = append(out, f)
		}
	}
	return out
}

// planCustomerChange splits the sent fields into those to write and those to
// ignore. For an eKYC customer only spec.ekycAllowed may be written (nil: all).
func planCustomerChange(spec changeSpec, sent map[string]string, ekyc bool) (apply, ignored []string) {
	allowed := make(map[string]bool, len(spec.ekycAllowed))
	for _, f := range spec.ekycAllowed {
		allowed[f] = true
	}
	for _, f := range orderedFields(sent) {
		if ekyc && spec.ekycAllowed != nil && !allowed[f] {
			ignored = append(ignored, f)
			continue
		}
		apply = append(apply, f)
	}
	return apply, ignored
}

// splitFullName splits a full name: first word -> first, last word -> last,
// words between -> middle. A one-word name has no middle or last name.
func splitFullName(name string) (first string, middle, last *string) {
	parts := strings.Fields(name)
	first = parts[0]
	if len(parts) > 1 {
		l := parts[len(parts)-1]
		last = &l
	}
	if len(parts) > 2 {
		m := strings.Join(parts[1:len(parts)-1], " ")
		middle = &m
	}
	return first, middle, last
}

// buildCustomerDetailsUpdate validates and normalises the fields to write. It
// returns every validation problem at once.
func buildCustomerDetailsUpdate(customerID, updatedBy int64, sent map[string]string, apply []string) (postgres.CustomerDetailsUpdate, []string) {
	upd := postgres.CustomerDetailsUpdate{CustomerID: customerID, UpdatedBy: updatedBy}
	var problems []string
	str := func(s string) *string { return &s }

	for _, f := range apply {
		v := sent[f]
		switch f {
		case "edited_name":
			first, middle, last := splitFullName(v)
			tooLong := len([]rune(first)) > 100 ||
				(middle != nil && len([]rune(*middle)) > 100) ||
				(last != nil && len([]rune(*last)) > 100)
			if tooLong {
				problems = append(problems, "edited_name: first, middle and last name must each be at most 100 characters")
				continue
			}
			upd.FirstName, upd.MiddleName, upd.LastName = &first, middle, last
		case "edited_dob":
			dob, err := time.Parse("2006-01-02", v)
			if err != nil {
				problems = append(problems, "edited_dob must be a valid date in YYYY-MM-DD format")
				continue
			}
			if err := validateDOBRange(dob); err != nil {
				problems = append(problems, "edited_dob: "+err.Error())
				continue
			}
			upd.DateOfBirth = &dob
		case "edited_gender":
			g := strings.ToUpper(v)
			if g != "MALE" && g != "FEMALE" && g != "OTHER" {
				problems = append(problems, "edited_gender must be one of MALE, FEMALE, OTHER")
				continue
			}
			upd.Gender = str(g)
		case "edited_aadhar":
			a := strings.NewReplacer(" ", "", "-", "").Replace(v)
			if !postgres.IsValidAadhaarValue(a) {
				problems = append(problems, "edited_aadhar must be a valid 12-digit Aadhaar number")
				continue
			}
			upd.Aadhaar = str(a)
		case "edited_pan":
			p := strings.ToUpper(v)
			if !postgres.IsValidPANValue(p) {
				problems = append(problems, "edited_pan must be in the format AAAAA9999A")
				continue
			}
			upd.PAN = str(p)
		case "edited_mobile":
			if !detailsMobileRe.MatchString(v) {
				problems = append(problems, "edited_mobile must be a 10-digit number starting with 6, 7, 8 or 9")
				continue
			}
			upd.Mobile = str(v)
		case "edited_email":
			if len(v) > 255 || !isValidEmail(v) {
				problems = append(problems, "edited_email must be a valid e-mail address")
				continue
			}
			upd.Email = str(v)
		}
	}
	return upd, problems
}

// duplicateIdentityMessage explains a refused update: cleared fields carried a
// different number that belongs to another customer (this customer's own value
// was removed); shared fields are this customer's own value, which another
// customer also has (left unchanged, to be resolved by CID merge).
func duplicateIdentityMessage(cleared, shared []string) string {
	var parts []string
	if len(cleared) > 0 {
		f, belong, have := strings.Join(cleared, " and "), "belongs", "has"
		if len(cleared) > 1 {
			belong, have = "belong", "have"
		}
		parts = append(parts, fmt.Sprintf(
			"%s already %s to another customer: not saved, and the customer's existing %s %s been removed", f, belong, f, have))
	}
	if len(shared) > 0 {
		f, is, it := strings.Join(shared, " and "), "is", "it"
		if len(shared) > 1 {
			is, it = "are", "them"
		}
		parts = append(parts, fmt.Sprintf(
			"%s on this customer's record %s shared with another customer: left unchanged, resolve %s through CID merge", f, is, it))
	}
	return strings.Join(parts, "; ") + "; no other details were updated"
}

// UpdateDetails handles PUT /v1/policyissue/customer/editdetails.
func (h *CustomerDetailsUpdateHandler) UpdateDetails(
	sctx *serverRoute.Context,
	req UpdateCustomerDetailsRequest,
) (*resp.CustomerDetailsUpdateResponse, error) {
	common := changeCommon{CustomerID: req.CustomerID, IsDOBEditable: req.IsDOBEditable, EKYCFlag: req.EKYCFlag, UpdatedBy: req.UpdatedBy}
	return h.runCustomerChange(sctx, detailsChange, common, sentCustomerDetails(&req))
}

// UpdateContact handles PUT /v1/policyissue/customer/editcontact.
func (h *CustomerDetailsUpdateHandler) UpdateContact(
	sctx *serverRoute.Context,
	req UpdateCustomerContactRequest,
) (*resp.CustomerDetailsUpdateResponse, error) {
	common := changeCommon{CustomerID: req.CustomerID, IsDOBEditable: req.IsDOBEditable, EKYCFlag: req.EKYCFlag, UpdatedBy: req.UpdatedBy}
	return h.runCustomerChange(sctx, contactChange, common, sentCustomerContact(&req))
}

// runCustomerChange applies the rules and records the call, whatever its
// result, in customer_core.customer_details_update_log (migration 068) and as
// one application log line.
func (h *CustomerDetailsUpdateHandler) runCustomerChange(
	sctx *serverRoute.Context,
	spec changeSpec,
	common changeCommon,
	sent map[string]string,
) (*resp.CustomerDetailsUpdateResponse, error) {
	customerID, _ := parsePositiveID(common.CustomerID) // 0 when not numeric
	entry := &postgres.CustomerDetailsUpdateLog{
		CustomerID:    customerID,
		IsDOBEditable: common.IsDOBEditable,
		SentFields:    orderedFields(sent),
	}
	if ub, ok := parsePositiveID(common.UpdatedBy); ok {
		entry.UpdatedBy = &ub
	}
	if v, flagSent, ok := parseEKYCFlag(common.EKYCFlag); flagSent && ok {
		entry.EKYCSent = &v
	}
	out, err := h.applyCustomerChange(sctx, spec, common, sent, entry)
	h.recordDetailsUpdate(sctx, spec.op, entry, out, err)
	return out, err
}

// recordDetailsUpdate fills the result into entry, writes the log line and
// stores the log row. A failure to store the row is logged, never returned.
func (h *CustomerDetailsUpdateHandler) recordDetailsUpdate(
	sctx *serverRoute.Context,
	op string,
	entry *postgres.CustomerDetailsUpdateLog,
	out *resp.CustomerDetailsUpdateResponse,
	err error,
) {
	if err != nil {
		entry.HTTPStatus, entry.Message = 500, err.Error()
		var appErr *apierrors.AppError
		if errors.As(err, &appErr) {
			entry.HTTPStatus, entry.Message = int(appErr.Code), appErr.Message
		}
		switch entry.HTTPStatus {
		case 404:
			entry.Outcome = "NOT_FOUND"
		case 409:
			entry.Outcome = "DUPLICATE_REJECTED"
		case 422:
			entry.Outcome = "VALIDATION_FAILED"
		default:
			entry.Outcome = "FAILED"
		}
	} else if out != nil {
		d := out.Data
		entry.HTTPStatus, entry.Message = out.StatusCode, out.Message
		entry.UpdatedFields, entry.IgnoredFields, entry.Warnings = d.UpdatedFields, d.IgnoredFields, d.Warnings
		switch {
		case !d.IsDOBEditable:
			entry.Outcome = "NOT_EDITABLE"
		case !d.Updated:
			entry.Outcome = "NOTHING_UPDATED"
		case len(d.Warnings) > 0:
			entry.Outcome = "UPDATED_WITH_WARNINGS"
		default:
			entry.Outcome = "UPDATED"
		}
	}

	line := op + ": customer_id=%d outcome=%s status=%d sent=[%s] updated=[%s] ignored=[%s] cleared=[%s] shared=[%s] duplicate_of=%v message=%q warnings=%q"
	args := []any{entry.CustomerID, entry.Outcome, entry.HTTPStatus,
		strings.Join(entry.SentFields, ","), strings.Join(entry.UpdatedFields, ","), strings.Join(entry.IgnoredFields, ","),
		strings.Join(entry.ClearedFields, ","), strings.Join(entry.SharedFields, ","), entry.DuplicateCustomerIDs,
		entry.Message, entry.Warnings}
	if err != nil || len(entry.Warnings) > 0 {
		log.Warn(sctx.Ctx, line, args...)
	} else {
		log.Info(sctx.Ctx, line, args...)
	}

	if logErr := h.customerRepo.InsertCustomerDetailsUpdateLog(sctx.Ctx, *entry); logErr != nil {
		log.Error(sctx.Ctx, "%s: customer_id=%d: store update log: %v", op, entry.CustomerID, logErr)
	}
}

// applyCustomerChange applies the rules; entry collects what the log needs
// beyond the response.
func (h *CustomerDetailsUpdateHandler) applyCustomerChange(
	sctx *serverRoute.Context,
	spec changeSpec,
	common changeCommon,
	sent map[string]string,
	entry *postgres.CustomerDetailsUpdateLog,
) (*resp.CustomerDetailsUpdateResponse, error) {
	customerID, ok := parsePositiveID(common.CustomerID)
	if !ok {
		return nil, &apierrors.AppError{Code: 422, Message: "customer_id must be a numeric customer ID"}
	}
	updatedBy, ok := parsePositiveID(common.UpdatedBy)
	if !ok {
		return nil, &apierrors.AppError{Code: 422, Message: "updated_by (the caller's numeric user id) is required to record who updated the customer details"}
	}

	storedEKYC, err := h.customerRepo.GetCustomerEKYC(sctx.Ctx, customerID)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, &apierrors.AppError{Code: 404, Message: "customer not found"}
		}
		log.Error(sctx.Ctx, "%s: customer_id=%d: read eKYC: %v", spec.op, customerID, err)
		return nil, &apierrors.AppError{Code: 500, Message: "failed to read customer details"}
	}
	entry.EKYC = &storedEKYC

	data := resp.CustomerDetailsUpdateData{
		CustomerID:    customerID,
		EKYC:          storedEKYC,
		IsDOBEditable: *common.IsDOBEditable,
	}
	var warnings []string
	switch flag, flagSent, flagOK := parseEKYCFlag(common.EKYCFlag); {
	case flagSent && !flagOK:
		warnings = append(warnings, fmt.Sprintf(
			"ekyc_flag %q is not true or false; the customer's recorded eKYC (%t) was used", strings.TrimSpace(common.EKYCFlag), storedEKYC))
	case flagSent && flag != storedEKYC:
		warnings = append(warnings, fmt.Sprintf(
			"ekyc_flag sent as %t but the customer's record says %t; the recorded value was used", flag, storedEKYC))
	}

	// Not editable: nothing changes.
	if !*common.IsDOBEditable {
		data.IgnoredFields = orderedFields(sent)
		data.Warnings = warnings
		return resp.NewCustomerDetailsUpdateResponse(
			"No changes made: customer details cannot be edited (is_dob_editable is false)", data), nil
	}

	if len(sent) == 0 {
		return nil, &apierrors.AppError{Code: 422, Message: "no fields to update were sent"}
	}

	// Recheck with Policy Issue before anything is written: its answer wins.
	editable, piMessage, err := h.recheckDOBEditable(sctx, spec.op, customerID)
	if err != nil {
		return nil, err
	}
	if !editable {
		data.IsDOBEditable = false
		data.IgnoredFields = orderedFields(sent)
		if piMessage != "" {
			warnings = append(warnings, "Policy Issue: "+piMessage)
		}
		data.Warnings = warnings
		return resp.NewCustomerDetailsUpdateResponse(
			"No changes made: Policy Issue reports the customer details cannot be edited", data), nil
	}

	// eKYC decides which of the sent fields may be written.
	apply, ignored := planCustomerChange(spec, sent, storedEKYC)
	data.IgnoredFields = ignored
	if len(ignored) > 0 {
		warnings = append(warnings, fmt.Sprintf(
			"customer eKYC is completed, so only %s can be updated; ignored: %s",
			strings.Join(spec.ekycAllowed, ", "), strings.Join(ignored, ", ")))
	}
	if len(apply) == 0 {
		data.Warnings = warnings
		return resp.NewCustomerDetailsUpdateResponse(
			"No changes made: none of the fields sent can be updated for this customer", data), nil
	}

	// An error from here on still records what the rules decided.
	entry.IgnoredFields, entry.Warnings = ignored, warnings

	upd, problems := buildCustomerDetailsUpdate(customerID, updatedBy, sent, apply)
	if len(problems) > 0 {
		return nil, &apierrors.AppError{Code: 422, Message: strings.Join(problems, "; ")}
	}

	res, err := h.customerRepo.UpsertCustomerDetails(sctx.Ctx, upd)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, &apierrors.AppError{Code: 404, Message: "customer not found"}
		}
		log.Error(sctx.Ctx, "%s: customer_id=%d: upsert: %v", spec.op, customerID, err)
		if tErr := TranslatePGError(err); tErr != err {
			return nil, tErr
		}
		return nil, &apierrors.AppError{Code: 500, Message: "failed to update customer details"}
	}
	if res.Refused() {
		entry.ClearedFields, entry.SharedFields = res.ClearedFields, res.SharedFields
		entry.DuplicateCustomerIDs = res.DuplicateCustomerIDs
		return nil, &apierrors.AppError{Code: 409, Message: duplicateIdentityMessage(res.ClearedFields, res.SharedFields)}
	}

	data.Updated = true
	data.UpdatedFields = apply
	data.Warnings = warnings

	message := "Customer details updated successfully"
	if len(warnings) > 0 {
		message = "Customer details updated with warnings"
	}
	return resp.NewCustomerDetailsUpdateResponse(message, data), nil
}
