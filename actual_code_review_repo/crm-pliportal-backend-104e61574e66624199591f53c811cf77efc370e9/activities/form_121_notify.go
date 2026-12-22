// Package activities — Form 121 / UIN issued notification.
//
// NotifyUINIssued is fired by Form121DeclarationWorkflow once IssueUIN has
// committed and the request is COMPLETED. It is best-effort end to end: every
// failure is logged and swallowed, because a notification problem must never
// un-issue a UIN (the workflow discards the activity result as well).
//
// Recipient resolution (decision recorded in docs/UIN_Generation.md):
//   - POLICY_HOLDER with a customer_id → the customer master's registered
//     mobile/email (OTP-verified), falling back field-by-field to the contact
//     declared in Part A of the form.
//   - AGENT, or any declaration without a customer_id → the Part A contact
//     (contact_number / email_id, both mandatory at initiation). There is no
//     agent-contact lookup in this service (client.AgentClient only verifies
//     PAN), so the declared contact is the only address we hold for an agent.
//
// Message text lives in form_121_notify_templates.go.
package activities

import (
	"context"
	"strconv"
	"strings"
	"time"

	log "gitlab.cept.gov.in/it-2.0-common/n-api-log"

	"customer-service/core/constants"
	"customer-service/core/domain"
)

// NotifyUINIssuedInput is the input for NotifyUINIssued.
type NotifyUINIssuedInput struct {
	RequestID    string `json:"request_id"`
	TicketNumber string `json:"ticket_number"`
	CustomerID   int64  `json:"customer_id"`
	UIN          string `json:"uin"`
}

// uinRecipient is the resolved addressee of the UIN notification.
type uinRecipient struct {
	Name    string
	Mobile  string
	Email   string
	IsAgent bool
}

// form121NotifyDateLayout is the human date format used in both channels.
const form121NotifyDateLayout = "02-Jan-2006"

// NotifyUINIssued sends the SMS and email confirmation once a UIN has been
// issued (or reused). Always returns nil — see the package comment.
func (a *Form121Activities) NotifyUINIssued(ctx context.Context, in NotifyUINIssuedInput) error {
	decl, err := a.form121Repo.GetByRequestID(ctx, in.RequestID)
	if err != nil {
		log.Error(ctx, "NotifyUINIssued [%s]: failed to fetch declaration: %v", in.RequestID, err)
		return nil
	}

	rcpt := a.resolveUINRecipient(ctx, in, decl)
	if rcpt.Mobile == "" && rcpt.Email == "" {
		log.Warn(ctx, "NotifyUINIssued [%s]: no mobile or email on record — UIN %s not notified", in.RequestID, in.UIN)
		return nil
	}

	fyLabel := formatTaxYearLabel(decl.TaxYear)
	validFromStr, validTillStr := "", ""
	if vf, vt, bErr := domain.TaxYearBounds(decl.TaxYear); bErr == nil {
		validFromStr = vf.Format(form121NotifyDateLayout)
		validTillStr = vt.Format(form121NotifyDateLayout)
	} else {
		// tax_year is validated as 6 numeric chars at initiation, so this is
		// defensive only; the SMS still reads sensibly without a date.
		log.Warn(ctx, "NotifyUINIssued [%s]: cannot derive validity from tax_year %q: %v", in.RequestID, decl.TaxYear, bErr)
		validTillStr = "end of FY " + fyLabel
	}

	declarantLabel := "Policyholder"
	if rcpt.IsAgent {
		declarantLabel = "Agent"
		if decl.AgentCode != nil && *decl.AgentCode != "" {
			declarantLabel = "Agent (" + *decl.AgentCode + ")"
		}
	} else if strings.EqualFold(decl.DeclarantType, "EMPLOYEE") {
		declarantLabel = "Employee"
		if decl.EmployeeID != nil && *decl.EmployeeID > 0 {
			declarantLabel = "Employee (" + strconv.FormatInt(*decl.EmployeeID, 10) + ")"
		}
	}

	smsSent, mailSent := false, false

	// ─── SMS ────────────────────────────────────────────────────────────────
	if rcpt.Mobile != "" {
		templateID := a.uinSMSTemplateID()
		if templateID == "" {
			log.Warn(ctx, "NotifyUINIssued [%s]: DLT template for UIN SMS not configured (constants.TemplateForm121UINIssued is the placeholder and tds.uinissuedsmstemplateid is unset) — SMS skipped", in.RequestID)
		} else {
			msg := buildForm121UINSMS(rcpt.Name, in.TicketNumber, fyLabel, in.UIN, validTillStr)
			if sErr := a.smsClient.SendSMS(ctx, rcpt.Mobile, msg, templateID); sErr != nil {
				log.Error(ctx, "NotifyUINIssued [%s]: SMS failed: %v", in.RequestID, sErr)
			} else {
				smsSent = true
			}
		}
	}

	// ─── Email ──────────────────────────────────────────────────────────────
	if rcpt.Email != "" {
		body := buildForm121UINEmail(
			rcpt.Name, in.TicketNumber, declarantLabel, maskPANForNotification(decl.PANNumber),
			fyLabel, decl.TAN, in.UIN, validFromStr, validTillStr,
			time.Now().Format(form121NotifyDateLayout), decl.DeclarantType,
		)
		if mErr := a.mailClient.SendMail(ctx, rcpt.Email, form121UINEmailSubject, body); mErr != nil {
			log.Error(ctx, "NotifyUINIssued [%s]: email failed: %v", in.RequestID, mErr)
		} else {
			mailSent = true
		}
	}

	log.Info(ctx, "NotifyUINIssued [%s]: uin=%s agent=%t sms=%t email=%t", in.RequestID, in.UIN, rcpt.IsAgent, smsSent, mailSent)
	return nil
}

// resolveUINRecipient picks the addressee per the rules in the package comment.
func (a *Form121Activities) resolveUINRecipient(ctx context.Context, in NotifyUINIssuedInput, decl *domain.Form121Declaration) uinRecipient {
	r := uinRecipient{IsAgent: strings.EqualFold(decl.DeclarantType, "AGENT")}

	// Declared contact (Part A) — always available, used as the base.
	if decl.DeclarantName != nil {
		r.Name = strings.TrimSpace(*decl.DeclarantName)
	}
	if decl.ContactNumber != nil {
		r.Mobile = strings.TrimSpace(*decl.ContactNumber)
	}
	if decl.EmailID != nil {
		r.Email = strings.TrimSpace(*decl.EmailID)
	}

	// Policyholder with a customer record: prefer the registered (verified)
	// contact, field by field.
	customerID := in.CustomerID
	if customerID == 0 && decl.CustomerID != nil {
		customerID = *decl.CustomerID
	}
	if !r.IsAgent && customerID > 0 {
		customer, err := a.custRepo.FindByCustomerIDWithDetails(ctx, customerID)
		if err != nil {
			log.Warn(ctx, "NotifyUINIssued [%s]: customer %d lookup failed, using declared contact: %v", in.RequestID, customerID, err)
		} else {
			if n := strings.TrimSpace(getFullName(customer)); n != "" {
				r.Name = n
			}
			if m := strings.TrimSpace(customer.Mobile); m != "" {
				r.Mobile = m
			}
			if e := strings.TrimSpace(customer.Email); e != "" {
				r.Email = e
			}
		}
	}

	if r.Name == "" {
		r.Name = "Declarant"
	}
	return r
}

// uinSMSTemplateID returns the DLT template ID for the UIN-issued SMS: the
// config override tds.uinissuedsmstemplateid if set, else the compiled
// constant. Returns "" when only the placeholder is available, so the caller
// skips the SMS instead of sending a message DLT will reject.
func (a *Form121Activities) uinSMSTemplateID() string {
	if v := strings.TrimSpace(a.cfg.GetString("tds.uinissuedsmstemplateid")); v != "" && v != constants.TemplatePlaceholder {
		return v
	}
	if constants.TemplateForm121UINIssued != "" && constants.TemplateForm121UINIssued != constants.TemplatePlaceholder {
		return constants.TemplateForm121UINIssued
	}
	return ""
}
