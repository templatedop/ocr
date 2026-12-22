package activities

// Missing-documents send-back activities (migration 053), shared by the manual
// name change (WF-NFS-004) and manual address change (WF-NFS-002) workflows.
// Registered in bootstrap/bootstrapper.go under the names used by
// workflows/missing_documents.go:
//   MarkDocumentsMissing, SendMissingDocNotification, AutoWithdrawMissingDocs,
//   CancelMissingDocs.

import (
	"context"
	"fmt"
	"html"
	"strings"
	"time"

	log "gitlab.cept.gov.in/it-2.0-common/n-api-log"

	"customer-service/client"
	"customer-service/core/constants"
	"customer-service/core/domain"
	"customer-service/repo/postgres"
)

// MissingDocumentActivities implements the missing-documents send-back steps.
type MissingDocumentActivities struct {
	srRepo     *postgres.ServiceRequestRepository
	custRepo   *postgres.CustomerRepository
	smsClient  *client.SMSClient
	mailClient *client.MailClient
}

// NewMissingDocumentActivities constructs MissingDocumentActivities.
func NewMissingDocumentActivities(
	srRepo *postgres.ServiceRequestRepository,
	custRepo *postgres.CustomerRepository,
	smsClient *client.SMSClient,
	mailClient *client.MailClient,
) *MissingDocumentActivities {
	return &MissingDocumentActivities{
		srRepo:     srRepo,
		custRepo:   custRepo,
		smsClient:  smsClient,
		mailClient: mailClient,
	}
}

// MarkDocumentsMissingInput is the input for MarkDocumentsMissing.
type MarkDocumentsMissingInput struct {
	RequestID   string   `json:"request_id"`
	Stage       string   `json:"stage"` // DATA_ENTRY | QC | APPROVER
	DocTypes    []string `json:"doc_types"`
	RequestedBy string   `json:"requested_by"`
	Remarks     string   `json:"remarks,omitempty"`
	Channel     string   `json:"channel"`
	OfficeID    int64    `json:"office_id,omitempty"`
}

// MarkDocumentsMissingResult is the result of MarkDocumentsMissing.
// Skipped is true when the request was no longer in PENDING_QC / PENDING_APPROVAL
// (for example the customer withdrew it at the same moment), so nothing was changed.
type MarkDocumentsMissingResult struct {
	Round   int  `json:"round"`
	Skipped bool `json:"skipped,omitempty"`
}

// MissingDocNotificationInput is the input for SendMissingDocNotification.
type MissingDocNotificationInput struct {
	RequestID    string    `json:"request_id"`
	CustomerID   int64     `json:"customer_id"`
	TicketNumber string    `json:"ticket_number"`
	RequestType  string    `json:"request_type"`
	Channel      string    `json:"channel"`
	Kind         string    `json:"kind"` // REQUESTED | REMINDER | AUTO_WITHDRAWN
	Deadline     time.Time `json:"deadline"`
	// DocTypes is used for AUTO_WITHDRAWN (the types that were never received).
	// For REQUESTED and REMINDER the pending rows are read from the database.
	DocTypes []string `json:"doc_types,omitempty"`
}

// AutoWithdrawMissingDocsInput is the input for AutoWithdrawMissingDocs.
type AutoWithdrawMissingDocsInput struct {
	RequestID  string `json:"request_id"`
	ExpiryDays int    `json:"expiry_days"`
}

// Outcomes of AutoWithdrawMissingDocs (AutoWithdrawMissingDocsResult.Outcome).
const (
	AutoWithdrawOutcomeWithdrawn        = postgres.AutoWithdrawDone             // withdrawn now
	AutoWithdrawOutcomeAlreadyWithdrawn = postgres.AutoWithdrawAlreadyWithdrawn // withdrawn by an earlier attempt of this activity
	AutoWithdrawOutcomeDocsReceived     = postgres.AutoWithdrawDocsReceived     // every document was confirmed in time
	AutoWithdrawOutcomeNotApplicable    = postgres.AutoWithdrawNotApplicable    // the request moved on some other way
)

// AutoWithdrawMissingDocsResult is the result of AutoWithdrawMissingDocs.
type AutoWithdrawMissingDocsResult struct {
	Outcome         string   `json:"outcome"`
	PendingDocTypes []string `json:"pending_doc_types,omitempty"`
}

// CancelMissingDocsInput is the input for CancelMissingDocs.
type CancelMissingDocsInput struct {
	RequestID string `json:"request_id"`
	Reason    string `json:"reason"`
}

// istZone is used to print deadline dates in SMS / email.
var istZone = time.FixedZone("IST", 5*3600+30*60)

// MarkDocumentsMissing sets PENDING_DOCUMENTS / DOCUMENTS_MISSING and inserts one
// PENDING row per requested document type.
func (a *MissingDocumentActivities) MarkDocumentsMissing(ctx context.Context, in MarkDocumentsMissingInput) (*MarkDocumentsMissingResult, error) {
	var officeID *int64
	if in.OfficeID != 0 {
		o := in.OfficeID
		officeID = &o
	}
	round, skipped, err := a.srRepo.SetDocumentsMissing(ctx, postgres.SetDocumentsMissingInput{
		RequestID:   in.RequestID,
		Stage:       in.Stage,
		DocTypes:    in.DocTypes,
		RequestedBy: in.RequestedBy,
		Remarks:     in.Remarks,
		Channel:     in.Channel,
		OfficeID:    officeID,
	})
	if err != nil {
		return nil, fmt.Errorf("MarkDocumentsMissing: %w", err)
	}
	if skipped {
		log.Info(ctx, "MarkDocumentsMissing: request %s is no longer in QC / approval; send-back by %s skipped", in.RequestID, in.Stage)
		return &MarkDocumentsMissingResult{Skipped: true}, nil
	}
	log.Info(ctx, "MarkDocumentsMissing: request %s sent back by %s (round %d) for %v", in.RequestID, in.Stage, round, in.DocTypes)
	return &MarkDocumentsMissingResult{Round: round}, nil
}

// AutoWithdrawMissingDocs withdraws the request when the missing documents were
// not received by the deadline. The outcome says what was found, so a retry after
// a committed withdrawal, or a last-moment confirmation, is handled by the workflow.
func (a *MissingDocumentActivities) AutoWithdrawMissingDocs(ctx context.Context, in AutoWithdrawMissingDocsInput) (*AutoWithdrawMissingDocsResult, error) {
	pending, err := a.srRepo.PendingMissingDocTypes(ctx, in.RequestID)
	if err != nil {
		return nil, fmt.Errorf("AutoWithdrawMissingDocs: load pending: %w", err)
	}
	days := in.ExpiryDays
	if days <= 0 {
		days = constants.MissingDocsDefaultExpiryDays
	}
	reason := fmt.Sprintf("Auto-withdrawn: required documents not received within %d days", days)
	outcome, err := a.srRepo.AutoWithdrawMissingDocs(ctx, in.RequestID, reason)
	if err != nil {
		return nil, fmt.Errorf("AutoWithdrawMissingDocs: %w", err)
	}
	log.Info(ctx, "AutoWithdrawMissingDocs: request %s outcome %s (pending %v)", in.RequestID, outcome, pending)
	return &AutoWithdrawMissingDocsResult{Outcome: outcome, PendingDocTypes: pending}, nil
}

// CancelMissingDocs closes the PENDING missing-document rows of a request that was
// withdrawn while its documents were awaited.
func (a *MissingDocumentActivities) CancelMissingDocs(ctx context.Context, in CancelMissingDocsInput) error {
	reason := in.Reason
	if reason == "" {
		reason = "WITHDRAWN"
	}
	if err := a.srRepo.CancelPendingMissingDocs(ctx, in.RequestID, reason); err != nil {
		return fmt.Errorf("CancelMissingDocs: %w", err)
	}
	return nil
}

// SendMissingDocNotification sends the SMS and email for a missing-documents event.
// Delivery failures are logged and never fail the workflow.
func (a *MissingDocumentActivities) SendMissingDocNotification(ctx context.Context, in MissingDocNotificationInput) error {
	docTypes := in.DocTypes
	if in.Kind != constants.MissingDocNotificationAutoWithdrawn {
		pending, err := a.srRepo.PendingMissingDocTypes(ctx, in.RequestID)
		if err != nil {
			log.Error(ctx, "SendMissingDocNotification: load pending for %s: %v", in.RequestID, err)
			return nil
		}
		docTypes = pending
	}
	if len(docTypes) == 0 && in.Kind != constants.MissingDocNotificationAutoWithdrawn {
		log.Info(ctx, "SendMissingDocNotification: nothing pending for %s; %s skipped", in.RequestID, in.Kind)
		return nil
	}

	customer, err := a.custRepo.FindByCustomerIDWithDetails(ctx, in.CustomerID)
	if err != nil {
		log.Error(ctx, "SendMissingDocNotification: customer %d not found for %s: %v", in.CustomerID, in.RequestID, err)
		return nil
	}

	name := strings.TrimSpace(customer.FirstName)
	if name == "" {
		name = "Customer"
	}
	reqLabel := constants.SMSRequestTypeLabel(in.RequestType)
	place := constants.SMSSubmitPlace(in.Channel)
	smsName := constants.SMSName(name)
	smsLabel := constants.SMSShortRequestTypeLabel(in.RequestType)
	smsAction := constants.SMSSubmitAction(in.Channel)
	deadline := in.Deadline.In(istZone).Format(constants.SMSDeadlineDateFormat)
	count := len(docTypes)

	var templateID, smsText, subject, intro string
	switch in.Kind {
	case constants.MissingDocNotificationRequested:
		templateID = constants.TemplateDocumentsRequired
		smsText = fmt.Sprintf(constants.SMSDocumentsRequiredFormat, smsName, count, smsLabel, in.TicketNumber, smsAction, deadline)
		subject = fmt.Sprintf("PLI/RPLI %s request %s - documents required", reqLabel, in.TicketNumber)
		intro = fmt.Sprintf("The following document(s) are required to process your PLI/RPLI %s request. Please submit them %s by <b>%s</b>, failing which the request will be closed.",
			html.EscapeString(reqLabel), html.EscapeString(place), deadline)
	case constants.MissingDocNotificationReminder:
		templateID = constants.TemplateDocumentsReminder
		smsText = fmt.Sprintf(constants.SMSDocumentsReminderFormat, smsName, count, smsLabel, in.TicketNumber, smsAction, deadline)
		subject = fmt.Sprintf("Reminder: PLI/RPLI %s request %s - documents pending", reqLabel, in.TicketNumber)
		intro = fmt.Sprintf("This is a reminder that the following document(s) are still pending for your PLI/RPLI %s request. Please submit them %s by <b>%s</b>, failing which the request will be closed.",
			html.EscapeString(reqLabel), html.EscapeString(place), deadline)
	case constants.MissingDocNotificationAutoWithdrawn:
		templateID = constants.TemplateRequestClosedDocsNotReceived
		smsText = fmt.Sprintf(constants.SMSRequestClosedDocsNotReceivedFormat, smsName, smsLabel, in.TicketNumber, deadline)
		subject = fmt.Sprintf("PLI/RPLI %s request %s - closed", reqLabel, in.TicketNumber)
		intro = fmt.Sprintf("Your PLI/RPLI %s request has been closed as the required documents were not received by <b>%s</b>. You may submit a fresh request.",
			html.EscapeString(reqLabel), deadline)
	default:
		log.Error(ctx, "SendMissingDocNotification: unknown kind %q for %s", in.Kind, in.RequestID)
		return nil
	}

	// SMS: skipped until the DLT template ID is issued.
	if strings.TrimSpace(customer.Mobile) != "" {
		if templateID == constants.TemplatePlaceholder {
			log.Info(ctx, "SendMissingDocNotification: DLT template for %s not issued yet; SMS skipped for %s", in.Kind, in.RequestID)
		} else if err := a.smsClient.SendSMS(ctx, customer.Mobile, smsText, templateID); err != nil {
			log.Error(ctx, "SendMissingDocNotification: SMS failed for %s: %v", in.RequestID, err)
		}
	}

	if strings.TrimSpace(customer.Email) != "" {
		var items strings.Builder
		for _, d := range docTypes {
			items.WriteString("<li>")
			items.WriteString(html.EscapeString(domain.NFSDocLabel(d)))
			// A category (Address Proof) is satisfied by any one of its documents.
			if accepted := domain.NFSDocAcceptedTypes(in.RequestType, d); len(accepted) > 0 {
				items.WriteString(" - self-attested copy of any one of the following:<ul>")
				for _, a := range accepted {
					items.WriteString("<li>")
					items.WriteString(html.EscapeString(domain.NFSDocLabel(a)))
					items.WriteString("</li>")
				}
				items.WriteString("</ul>")
			}
			items.WriteString("</li>")
		}
		listHTML := ""
		if items.Len() > 0 {
			listHTML = "<ul>" + items.String() + "</ul>"
		}
		body := fmt.Sprintf(`<html><body>
<p>Dear <b>%s</b>,</p>
<p>%s</p>
%s
<p><b>Ticket Number:</b> %s</p>
<p>If you did not initiate this request, please contact your nearest post office.</p>
<br>Regards,<br>Postal Life Insurance
</body></html>`,
			html.EscapeString(strings.TrimSpace(customer.FirstName+" "+customer.LastName)),
			intro, listHTML, html.EscapeString(in.TicketNumber))
		if err := a.mailClient.SendMail(ctx, customer.Email, subject, body); err != nil {
			log.Error(ctx, "SendMissingDocNotification: email failed for %s: %v", in.RequestID, err)
		}
	}

	if in.Kind == constants.MissingDocNotificationReminder {
		if err := a.srRepo.MarkMissingDocReminderSent(ctx, in.RequestID); err != nil {
			log.Error(ctx, "SendMissingDocNotification: reminder count not updated for %s: %v", in.RequestID, err)
		}
	}
	return nil
}
