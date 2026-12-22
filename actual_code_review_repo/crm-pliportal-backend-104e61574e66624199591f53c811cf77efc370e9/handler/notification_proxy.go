package handler

import (
	"encoding/base64"
	"errors"
	"net/mail"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
	config "gitlab.cept.gov.in/it-2.0-common/api-config"
	apierrors "gitlab.cept.gov.in/it-2.0-common/n-api-errors"
	log "gitlab.cept.gov.in/it-2.0-common/n-api-log"
	serverHandler "gitlab.cept.gov.in/it-2.0-common/n-api-server/handler"
	serverRoute "gitlab.cept.gov.in/it-2.0-common/n-api-server/route"
	govalid "gitlab.cept.gov.in/it-2.0-common/n-api-validation"
	govaliderrors "gitlab.cept.gov.in/it-2.0-common/n-api-validation/validation/errors"

	apiclient "customer-service/client"
	"customer-service/core/constants"
	resp "customer-service/handler/response"
	repo "customer-service/repo/postgres"
)

// ─────────────────────────────────────────────────────────────────────────────
// Notification wrappers for the PLI customer portal
// (docs/MasterData_BankMaster_Wrapper_APIs.md, "Notifications").
//
//	POST /v1/sms-request    -> bemsggateway   (existing-customer notice)
//	POST /v1/email-request  -> bemailgateway  (policy issued / premium receipt)
//
// Unlike the upstream gateways these do NOT accept free text: the caller names
// a template and supplies its variables; the message is rendered server-side
// (notification_templates.go). Both are Public() because the guest-login
// pre-check and the guest purchase / payment funnels call them, so a free-text
// contract would be an open SMS / mail relay under the DOP sender identity.
// ─────────────────────────────────────────────────────────────────────────────

const (
	ntfTemplateExistingCustomer = "EXISTING_CUSTOMER_ID"
	ntfTemplatePolicyIssued     = "POLICY_ISSUED"
	ntfTemplatePremiumReceipt   = "PREMIUM_RECEIPT"

	// ntfMaxAttachmentBytes caps the decoded PDF. A premium receipt is ~11 KB;
	// 1 MiB keeps the base64 request (~1.4 MiB) inside server.bodylimit (2 MiB).
	ntfMaxAttachmentBytes = 1 << 20

	// ntfSMSAccepted is returned whether or not the mobile is registered, so
	// the route cannot be used to test which numbers belong to customers.
	ntfSMSAccepted = "if the mobile number belongs to a registered customer, the Customer ID has been sent by SMS"
)

var (
	ntfMobileRe   = regexp.MustCompile(`^[6-9][0-9]{9}$`)
	ntfFilenameRe = regexp.MustCompile(`[^A-Za-z0-9._\-]`)
)

// ─── Request DTOs ────────────────────────────────────────────────────────────

// SendPortalSMSRequest is the body of POST /v1/sms-request.
type SendPortalSMSRequest struct {
	MobileNumber string `json:"mobile_number" validate:"required,len=10,numeric"`
	Template     string `json:"template" validate:"required,oneof=EXISTING_CUSTOMER_ID"`
}

// EmailAttachmentInput is one base64-encoded PDF.
type EmailAttachmentInput struct {
	Filename string `json:"filename"`
	Base64   string `json:"base64"`
}

// SendPortalEmailRequest is the body of POST /v1/email-request.
//
//	POLICY_ISSUED:   to_mail, proposer_name, policy_number
//	PREMIUM_RECEIPT: to_mail, receipt{...}, optional attachment (PDF)
type SendPortalEmailRequest struct {
	Template     string                `json:"template" validate:"required,oneof=POLICY_ISSUED PREMIUM_RECEIPT"`
	ToMail       string                `json:"to_mail" validate:"required,email"`
	ProposerName string                `json:"proposer_name,omitempty"`
	PolicyNumber string                `json:"policy_number,omitempty"`
	Receipt      *PremiumReceiptInput  `json:"receipt,omitempty"`
	Attachment   *EmailAttachmentInput `json:"attachment,omitempty"`
}

var (
	_ govalid.Validator = (*SendPortalSMSRequest)(nil)
	_ govalid.Validator = (*SendPortalEmailRequest)(nil)
)

func ntfErr(typ, path, reason string, value any) govaliderrors.ValidationError {
	return govaliderrors.ValidationError{Reason: reason, Path: path, Type: typ, Value: value}
}

// ntfValidRecipient accepts exactly one bare address (no display name, no list).
func ntfValidRecipient(addr string) bool {
	if addr == "" || len(addr) > 254 || strings.ContainsAny(addr, ",;<> \t\r\n") {
		return false
	}
	parsed, err := mail.ParseAddress(addr)
	return err == nil && parsed.Address == addr
}

// Validate implements govalid.Validator.
func (t *SendPortalSMSRequest) Validate() error {
	if t == nil {
		return errors.New("input SendPortalSMSRequest is nil")
	}
	const p = "SendPortalSMSRequest."
	var errs govaliderrors.ValidationErrors
	if !ntfMobileRe.MatchString(strings.TrimSpace(t.MobileNumber)) {
		errs = append(errs, ntfErr("format", p+"MobileNumber", "field MobileNumber must be a valid 10 digit Indian mobile number", t.MobileNumber))
	}
	if strings.TrimSpace(t.Template) != ntfTemplateExistingCustomer {
		errs = append(errs, ntfErr("oneof", p+"Template", "field Template must be EXISTING_CUSTOMER_ID", t.Template))
	}
	if len(errs) > 0 {
		return errs
	}
	return nil
}

// Validate implements govalid.Validator.
func (t *SendPortalEmailRequest) Validate() error {
	if t == nil {
		return errors.New("input SendPortalEmailRequest is nil")
	}
	const p = "SendPortalEmailRequest."
	var errs govaliderrors.ValidationErrors

	if !ntfValidRecipient(strings.TrimSpace(t.ToMail)) {
		errs = append(errs, ntfErr("email", p+"ToMail", "field ToMail must be a single valid e-mail address", t.ToMail))
	}

	switch strings.TrimSpace(t.Template) {
	case ntfTemplatePolicyIssued:
		if !ntfNumberRe.MatchString(strings.TrimSpace(t.PolicyNumber)) {
			errs = append(errs, ntfErr("format", p+"PolicyNumber", "field PolicyNumber is required (letters, digits, / _ -)", t.PolicyNumber))
		}
		if t.Attachment != nil {
			errs = append(errs, ntfErr("excluded", p+"Attachment", "attachments are only accepted for PREMIUM_RECEIPT", ""))
		}
	case ntfTemplatePremiumReceipt:
		if t.Receipt == nil {
			errs = append(errs, ntfErr("required", p+"Receipt", "field Receipt is required for PREMIUM_RECEIPT", ""))
			break
		}
		if !ntfNumberRe.MatchString(strings.TrimSpace(t.Receipt.PolicyNumber)) {
			errs = append(errs, ntfErr("format", p+"Receipt.PolicyNumber", "field Receipt.PolicyNumber is required (letters, digits, / _ -)", t.Receipt.PolicyNumber))
		}
		if !ntfNumberRe.MatchString(strings.TrimSpace(t.Receipt.ReceiptNumber)) {
			errs = append(errs, ntfErr("format", p+"Receipt.ReceiptNumber", "field Receipt.ReceiptNumber is required (letters, digits, / _ -)", t.Receipt.ReceiptNumber))
		}
		if t.Receipt.Amounts.Total <= 0 {
			errs = append(errs, ntfErr("gt", p+"Receipt.Amounts.Total", "field Receipt.Amounts.Total must be greater than 0", float64(t.Receipt.Amounts.Total)))
		}
	default:
		errs = append(errs, ntfErr("oneof", p+"Template", "field Template must be one of POLICY_ISSUED PREMIUM_RECEIPT", t.Template))
	}

	if len(errs) > 0 {
		return errs
	}
	return nil
}

// decodePDFAttachment returns the attachment as a mail part, or an error
// message explaining why it was refused.
func decodePDFAttachment(a *EmailAttachmentInput) (*apiclient.MailAttachment, string) {
	raw := strings.TrimSpace(a.Base64)
	if raw == "" {
		return nil, "attachment is empty"
	}
	if base64.StdEncoding.DecodedLen(len(raw)) > ntfMaxAttachmentBytes+3 {
		return nil, "attachment exceeds 1 MiB"
	}
	content, err := base64.StdEncoding.DecodeString(raw)
	if err != nil {
		return nil, "attachment is not valid base64"
	}
	if len(content) == 0 || len(content) > ntfMaxAttachmentBytes {
		return nil, "attachment exceeds 1 MiB"
	}
	if !strings.HasPrefix(string(content[:min(len(content), 5)]), "%PDF-") {
		return nil, "attachment must be a PDF"
	}
	name := ntfFilenameRe.ReplaceAllString(strings.TrimSpace(a.Filename), "")
	if name == "" {
		name = "receipt.pdf"
	}
	if utf8.RuneCountInString(name) > 100 {
		name = string([]rune(name)[:100])
	}
	if !strings.HasSuffix(strings.ToLower(name), ".pdf") {
		name += ".pdf"
	}
	return &apiclient.MailAttachment{Filename: name, ContentType: "application/pdf", Content: content}, ""
}

// ─── Handler ─────────────────────────────────────────────────────────────────

// NotificationProxyHandler serves the SMS / e-mail notification wrappers.
type NotificationProxyHandler struct {
	*serverHandler.Base

	custRepo  *repo.CustomerRepository
	smsClient *apiclient.SMSClient
	mail      *apiclient.PortalMailClient
	cfg       *config.Config
	now       func() time.Time
}

// NewNotificationProxyHandler constructs the handler (wired via Uber FX).
func NewNotificationProxyHandler(
	custRepo *repo.CustomerRepository,
	smsClient *apiclient.SMSClient,
	mailClient *apiclient.PortalMailClient,
	cfg *config.Config,
) *NotificationProxyHandler {
	base := serverHandler.New("NotificationProxy").
		SetPrefix("/v1").
		AddPrefix("")
	return &NotificationProxyHandler{
		Base:      base,
		custRepo:  custRepo,
		smsClient: smsClient,
		mail:      mailClient,
		cfg:       cfg,
		now:       time.Now,
	}
}

// Routes registers the notification routes.
func (h *NotificationProxyHandler) Routes() []serverRoute.Route {
	return []serverRoute.Route{
		// serverRoute.POST("/sms-request", h.SendPortalSMS).Name("Send Portal SMS (bemsggateway)").
		// 	Public(serverRoute.TokenNotRequired).
		// 	RateLimit("5").
		// 	DependsOn(port.SMSGateway(h.cfg)),
		// serverRoute.POST("/email-request", h.SendPortalEmail).Name("Send Portal E-mail (bemailgateway)").
		// 	Public(serverRoute.TokenNotRequired).
		// 	RateLimit("10").
		// 	DependsOn(port.PortalMailGateway(h.cfg)),
	}
}

// SendPortalSMS handles POST /v1/sms-request.
//
// EXISTING_CUSTOMER_ID: the guest-login pre-check found a CRM customer on the
// mobile. The customer and their name are re-read here from our own records —
// the caller supplies only the mobile — so the SMS can only ever carry the
// Customer ID registered on that same number.
func (h *NotificationProxyHandler) SendPortalSMS(
	sctx *serverRoute.Context,
	req SendPortalSMSRequest,
) (*resp.NotificationResponse, error) {
	if err := req.Validate(); err != nil {
		return nil, err
	}
	mobile := strings.TrimSpace(req.MobileNumber)
	accepted := resp.NewNotificationResponse(ntfSMSAccepted, nil)

	customerID, err := h.custRepo.GetCustomerIDByMobile(sctx.Ctx, mobile)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			log.Info(sctx.Ctx, "SendPortalSMS: no customer on mobile %s; nothing sent", maskLeadMobile(mobile))
			return accepted, nil
		}
		log.Error(sctx.Ctx, "SendPortalSMS: customer lookup failed for %s: %v", maskLeadMobile(mobile), err)
		return nil, err
	}

	customer, err := h.custRepo.FindByCustomerID(sctx.Ctx, customerID)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			log.Info(sctx.Ctx, "SendPortalSMS: customer %d not active; nothing sent", customerID)
			return accepted, nil
		}
		log.Error(sctx.Ctx, "SendPortalSMS: customer %d lookup failed: %v", customerID, err)
		return nil, err
	}

	middle := ""
	if customer.MiddleName != nil {
		middle = *customer.MiddleName
	}
	name := strings.Join(strings.Fields(strings.Join([]string{customer.FirstName, middle, customer.LastName}, " ")), " ")

	if err := h.smsClient.SendSMS(sctx.Ctx, mobile, buildExistingCustomerSMS(name, customerID), constants.TemplateCustomerAlreadyExists); err != nil {
		// Same reply as a successful send: a different status here would tell
		// the caller the number IS registered.
		log.Error(sctx.Ctx, "SendPortalSMS: SMS to customer %d failed: %v", customerID, err)
		return accepted, nil
	}
	log.Info(sctx.Ctx, "SendPortalSMS: existing-customer notice sent to customer %d", customerID)
	return accepted, nil
}

// SendPortalEmail handles POST /v1/email-request.
//
// Status codes the portal acts on: 200 sent; 422 refused here (validation or
// an unusable attachment); 502 / 4xx the gateway answered and refused; 503 the
// gateway could not be reached (the mail may still be in flight — do not
// resend).
func (h *NotificationProxyHandler) SendPortalEmail(
	sctx *serverRoute.Context,
	req SendPortalEmailRequest,
) (*resp.NotificationResponse, error) {
	if err := req.Validate(); err != nil {
		return nil, err
	}
	to := strings.TrimSpace(req.ToMail)

	var subject, body, ref string
	var files []apiclient.MailAttachment

	switch strings.TrimSpace(req.Template) {
	case ntfTemplatePolicyIssued:
		policyNo := strings.TrimSpace(req.PolicyNumber)
		subject = buildPolicyIssuedSubject(policyNo)
		body = buildPolicyIssuedMessage(req.ProposerName, policyNo)
		ref = "policy " + policyNo
	case ntfTemplatePremiumReceipt:
		r := *req.Receipt
		r.PolicyNumber = strings.TrimSpace(r.PolicyNumber)
		r.ReceiptNumber = strings.TrimSpace(r.ReceiptNumber)
		subject = buildPremiumReceiptSubject(r.PolicyNumber, r.ReceiptNumber)
		body = buildPremiumReceiptMessage(r, h.now())
		ref = "policy " + r.PolicyNumber + " receipt " + r.ReceiptNumber
		if req.Attachment != nil {
			file, reason := decodePDFAttachment(req.Attachment)
			if file == nil {
				return nil, &apierrors.AppError{Code: 422, Message: reason}
			}
			files = append(files, *file)
		}
	}

	env, err := h.mail.SendEmail(sctx.Ctx, to, subject, body, files)
	if err != nil {
		log.Error(sctx.Ctx, "SendPortalEmail: %s e-mail for %s failed: %v", req.Template, ref, err)
		return nil, upstreamAppError("mail gateway", err)
	}
	log.Info(sctx.Ctx, "SendPortalEmail: %s e-mail for %s submitted (attachments=%d)", req.Template, ref, len(files))
	return resp.NewNotificationResponse(env.Message, env.Data), nil
}
