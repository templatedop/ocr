package handler

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"

	"customer-service/core/domain"
	resp "customer-service/handler/response"
)

func TestIsBillingOrAssignment(t *testing.T) {
	assert.True(t, isBillingOrAssignment("BILLING_METHOD_CHANGE"))
	assert.True(t, isBillingOrAssignment("BILLING_FREQUENCY_CHANGE"))
	assert.True(t, isBillingOrAssignment("POLICY_ASSIGNMENT"))

	assert.False(t, isBillingOrAssignment("ADDRESS_CHANGE"))
	assert.False(t, isBillingOrAssignment("NAME_CHANGE"))
	assert.False(t, isBillingOrAssignment("MOBILE_CHANGE"))
	assert.False(t, isBillingOrAssignment("EMAIL_CHANGE"))
	assert.False(t, isBillingOrAssignment("BANK_DETAIL_CHANGE"))
	assert.False(t, isBillingOrAssignment("MERGE_CUSTOMER_ID"))
	assert.False(t, isBillingOrAssignment("UNMERGE_CUSTOMER_ID"))
	assert.False(t, isBillingOrAssignment("FORM_121"))
	assert.False(t, isBillingOrAssignment("FORM_121_DECLARATION"))
}

func TestPopulateStageHistory_BillingExcluded(t *testing.T) {
	h := &StatusHandler{}
	sr := &domain.ServiceRequest{
		RequestID:    "req-billing-1",
		TicketNumber: "NFS-BFC-20261017-000001",
		RequestType:  "BILLING_FREQUENCY_CHANGE",
		Status:       "COMPLETED",
	}
	data := &resp.RequestDetailData{}

	h.populateStageHistory(context.Background(), sr, data)

	assert.Nil(t, data.StageHistory)
	assert.Nil(t, data.CurrentStage)
}

func TestPopulateStageHistory_AssignmentExcluded(t *testing.T) {
	h := &StatusHandler{}
	sr := &domain.ServiceRequest{
		RequestID:    "req-assign-1",
		TicketNumber: "NFS-PAS-20261017-000001",
		RequestType:  "POLICY_ASSIGNMENT",
		Status:       "COMPLETED",
	}
	data := &resp.RequestDetailData{}

	h.populateStageHistory(context.Background(), sr, data)

	assert.Nil(t, data.StageHistory)
	assert.Nil(t, data.CurrentStage)
}

func TestPopulateStageHistory_NFSCompleted(t *testing.T) {
	h := &StatusHandler{}
	officeID := int64(29660407)
	now := time.Now().UTC()
	sr := &domain.ServiceRequest{
		RequestID:    "req-addr-1",
		TicketNumber: "POST-TKT-2026-000071",
		RequestType:  "ADDRESS_CHANGE",
		Status:       "COMPLETED",
		OfficeID:     &officeID,
		CreatedAt:    now.Add(-2 * time.Hour),
		UpdatedAt:    now,
	}
	data := &resp.RequestDetailData{}

	h.populateStageHistory(context.Background(), sr, data)

	assert.NotNil(t, data.CurrentStage)
	assert.Equal(t, "COMPLETED", *data.CurrentStage)
	assert.NotNil(t, data.QCDecision)
	assert.Equal(t, "APPROVED_FOR_APPROVAL", *data.QCDecision)
	assert.NotNil(t, data.QCRemarks)
	assert.Equal(t, "Verified", *data.QCRemarks)
	assert.NotNil(t, data.ApprovalDecision)
	assert.Equal(t, "APPROVED", *data.ApprovalDecision)
	assert.NotNil(t, data.ApprovalRemarks)
	assert.Equal(t, "OK", *data.ApprovalRemarks)

	assert.Len(t, data.StageHistory, 4)

	// Stage 1: INDEXED
	assert.Equal(t, "INDEXED", data.StageHistory[0].Stage)
	assert.Equal(t, "PENDING", data.StageHistory[0].Status)
	assert.Equal(t, officeID, data.StageHistory[0].ProcessedBy)

	// Stage 2: DATA_ENTRY
	assert.Equal(t, "DATA_ENTRY", data.StageHistory[1].Stage)
	assert.Equal(t, "COMPLETED", data.StageHistory[1].Status)

	// Stage 3: PENDING_QC
	assert.Equal(t, "PENDING_QC", data.StageHistory[2].Stage)
	assert.Equal(t, "ROUTED", data.StageHistory[2].Status)
	assert.Equal(t, "Verified", data.StageHistory[2].Remarks)

	// Stage 4: APPROVAL
	assert.Equal(t, "APPROVAL", data.StageHistory[3].Stage)
	assert.Equal(t, "COMPLETED", data.StageHistory[3].Status)
	assert.Equal(t, "OK", data.StageHistory[3].Remarks)
}

func TestPopulateStageHistory_NFSPendingApproval(t *testing.T) {
	h := &StatusHandler{}
	officeID := int64(29660407)
	now := time.Now().UTC()
	sr := &domain.ServiceRequest{
		RequestID:    "req-name-1",
		TicketNumber: "NFS-NAM-20261017-000001",
		RequestType:  "NAME_CHANGE",
		Status:       "PENDING_APPROVAL",
		OfficeID:     &officeID,
		CreatedAt:    now.Add(-1 * time.Hour),
		UpdatedAt:    now,
	}
	data := &resp.RequestDetailData{}

	h.populateStageHistory(context.Background(), sr, data)

	assert.NotNil(t, data.CurrentStage)
	assert.Equal(t, "APPROVAL", *data.CurrentStage)
	assert.NotNil(t, data.QCDecision)
	assert.Equal(t, "APPROVED_FOR_APPROVAL", *data.QCDecision)
	assert.NotNil(t, data.QCRemarks)
	assert.Equal(t, "Verified", *data.QCRemarks)
	assert.Nil(t, data.ApprovalDecision)
	assert.Nil(t, data.ApprovalRemarks)

	assert.Len(t, data.StageHistory, 4)
	assert.Equal(t, "DATA_ENTRY", data.StageHistory[1].Stage)
	assert.Equal(t, "COMPLETED", data.StageHistory[1].Status)
	assert.Equal(t, "PENDING_QC", data.StageHistory[2].Stage)
	assert.Equal(t, "ROUTED", data.StageHistory[2].Status)
	assert.Equal(t, "APPROVAL", data.StageHistory[3].Stage)
	assert.Equal(t, "PENDING", data.StageHistory[3].Status)
}

func TestPopulateStageHistory_NFSPendingQC(t *testing.T) {
	h := &StatusHandler{}
	officeID := int64(29660407)
	now := time.Now().UTC()
	sr := &domain.ServiceRequest{
		RequestID:    "req-mob-1",
		TicketNumber: "NFS-MOB-20261017-000001",
		RequestType:  "MOBILE_CHANGE",
		Status:       "PENDING_QC",
		OfficeID:     &officeID,
		CreatedAt:    now,
		UpdatedAt:    now,
	}
	data := &resp.RequestDetailData{}

	h.populateStageHistory(context.Background(), sr, data)

	assert.NotNil(t, data.CurrentStage)
	assert.Equal(t, "PENDING_QC", *data.CurrentStage)
	assert.Nil(t, data.QCDecision)
	assert.Nil(t, data.ApprovalDecision)

	assert.Len(t, data.StageHistory, 4)
	assert.Equal(t, "DATA_ENTRY", data.StageHistory[1].Stage)
	assert.Equal(t, "COMPLETED", data.StageHistory[1].Status)
	assert.Equal(t, "PENDING_QC", data.StageHistory[2].Stage)
	assert.Equal(t, "PENDING", data.StageHistory[2].Status)
	assert.Equal(t, "APPROVAL", data.StageHistory[3].Stage)
	assert.Equal(t, "PENDING", data.StageHistory[3].Status)
}

func TestPopulateStageHistory_NFSDataEntryInProgress(t *testing.T) {
	h := &StatusHandler{}
	officeID := int64(29660407)
	now := time.Now().UTC()
	sr := &domain.ServiceRequest{
		RequestID:    "req-mob-2",
		TicketNumber: "NFS-MOB-20261017-000002",
		RequestType:  "MOBILE_CHANGE",
		Status:       "DATA_ENTRY_IN_PROGRESS",
		OfficeID:     &officeID,
		CreatedAt:    now,
		UpdatedAt:    now,
	}
	data := &resp.RequestDetailData{}

	h.populateStageHistory(context.Background(), sr, data)

	assert.NotNil(t, data.CurrentStage)
	assert.Equal(t, "DATA_ENTRY", *data.CurrentStage)
	assert.Nil(t, data.QCDecision)
	assert.Nil(t, data.ApprovalDecision)

	assert.Len(t, data.StageHistory, 4)
	assert.Equal(t, "DATA_ENTRY", data.StageHistory[1].Stage)
	assert.Equal(t, "IN_PROGRESS", data.StageHistory[1].Status)
	assert.Equal(t, "PENDING_QC", data.StageHistory[2].Stage)
	assert.Equal(t, "PENDING", data.StageHistory[2].Status)
	assert.Equal(t, "APPROVAL", data.StageHistory[3].Stage)
	assert.Equal(t, "PENDING", data.StageHistory[3].Status)
}

func TestPopulateStageHistory_NFSRejected(t *testing.T) {
	h := &StatusHandler{}
	officeID := int64(29660407)
	reason := "Documents invalid"
	now := time.Now().UTC()
	sr := &domain.ServiceRequest{
		RequestID:       "req-bank-1",
		TicketNumber:    "NFS-BNK-20261017-000001",
		RequestType:     "BANK_DETAIL_CHANGE",
		Status:          "REJECTED",
		OfficeID:        &officeID,
		ApprovedBy:      &officeID,
		RejectionReason: &reason,
		CreatedAt:       now.Add(-2 * time.Hour),
		UpdatedAt:       now,
	}
	data := &resp.RequestDetailData{}

	h.populateStageHistory(context.Background(), sr, data)

	assert.NotNil(t, data.CurrentStage)
	assert.Equal(t, "REJECTED", *data.CurrentStage)
	assert.NotNil(t, data.ApprovalDecision)
	assert.Equal(t, "REJECTED", *data.ApprovalDecision)
	assert.NotNil(t, data.ApprovalRemarks)
	assert.Equal(t, "Documents invalid", *data.ApprovalRemarks)

	assert.Len(t, data.StageHistory, 4)
	assert.Equal(t, "APPROVAL", data.StageHistory[3].Stage)
	assert.Equal(t, "REJECTED", data.StageHistory[3].Status)
	assert.Equal(t, "Documents invalid", data.StageHistory[3].Remarks)
}

func TestPopulateStageHistory_AadhaarCompleted(t *testing.T) {
	h := &StatusHandler{}
	officeID := int64(10000758)
	now := time.Now().UTC()
	completedAt := now.Add(1 * time.Minute)
	sr := &domain.ServiceRequest{
		RequestID:    "req-aadhaar-1",
		TicketNumber: "NFS-NAM-20260825-000001",
		RequestType:  "NAME_CHANGE",
		AuthMethod:   "AADHAAR",
		Status:       "COMPLETED",
		OfficeID:     &officeID,
		CreatedAt:    now,
		CompletedAt:  &completedAt,
		UpdatedAt:    completedAt,
	}
	data := &resp.RequestDetailData{}

	h.populateStageHistory(context.Background(), sr, data)

	assert.NotNil(t, data.CurrentStage)
	assert.Equal(t, "COMPLETED", *data.CurrentStage)
	assert.Nil(t, data.QCDecision)
	assert.Nil(t, data.ApprovalDecision)

	assert.Len(t, data.StageHistory, 2)
	assert.Equal(t, "INDEXED", data.StageHistory[0].Stage)
	assert.Equal(t, "PENDING", data.StageHistory[0].Status)
	assert.Equal(t, officeID, data.StageHistory[0].ProcessedBy)

	assert.Equal(t, "AADHAAR_VERIFICATION", data.StageHistory[1].Stage)
	assert.Equal(t, "COMPLETED", data.StageHistory[1].Status)
	assert.Equal(t, "Verified via Aadhaar OTP", data.StageHistory[1].Remarks)
}

func TestPopulateStageHistory_AadhaarPending(t *testing.T) {
	h := &StatusHandler{}
	officeID := int64(10000758)
	now := time.Now().UTC()
	sr := &domain.ServiceRequest{
		RequestID:    "req-aadhaar-2",
		TicketNumber: "NFS-NAM-20260825-000002",
		RequestType:  "NAME_CHANGE",
		AuthMethod:   "AADHAAR",
		Status:       "CREATED",
		OfficeID:     &officeID,
		CreatedAt:    now,
		UpdatedAt:    now,
	}
	data := &resp.RequestDetailData{}

	h.populateStageHistory(context.Background(), sr, data)

	assert.NotNil(t, data.CurrentStage)
	assert.Equal(t, "AADHAAR_VERIFICATION", *data.CurrentStage)
	assert.Nil(t, data.QCDecision)
	assert.Nil(t, data.ApprovalDecision)

	assert.Len(t, data.StageHistory, 2)
	assert.Equal(t, "INDEXED", data.StageHistory[0].Stage)
	assert.Equal(t, "PENDING", data.StageHistory[0].Status)

	assert.Equal(t, "AADHAAR_VERIFICATION", data.StageHistory[1].Stage)
	assert.Equal(t, "PENDING", data.StageHistory[1].Status)
	assert.Empty(t, data.StageHistory[1].CompletedAt)
}

func TestPopulateStageHistory_OTPCompleted(t *testing.T) {
	h := &StatusHandler{}
	officeID := int64(10000078)
	now := time.Now().UTC()
	completedAt := now.Add(1 * time.Minute)
	sr := &domain.ServiceRequest{
		RequestID:    "ffd60aaa-cf84-465c-bf3d-fa40a143d287",
		TicketNumber: "NFS-MCC-20260829-000004",
		RequestType:  "MOBILE_CHANGE",
		AuthMethod:   "OTP",
		Status:       "COMPLETED",
		OfficeID:     &officeID,
		CreatedAt:    now,
		CompletedAt:  &completedAt,
		UpdatedAt:    completedAt,
	}
	data := &resp.RequestDetailData{}

	h.populateStageHistory(context.Background(), sr, data)

	assert.NotNil(t, data.CurrentStage)
	assert.Equal(t, "COMPLETED", *data.CurrentStage)
	assert.Nil(t, data.QCDecision)
	assert.Nil(t, data.ApprovalDecision)

	assert.Len(t, data.StageHistory, 2)
	assert.Equal(t, "INDEXED", data.StageHistory[0].Stage)
	assert.Equal(t, "PENDING", data.StageHistory[0].Status)
	assert.Equal(t, officeID, data.StageHistory[0].ProcessedBy)

	assert.Equal(t, "OTP_VERIFICATION", data.StageHistory[1].Stage)
	assert.Equal(t, "COMPLETED", data.StageHistory[1].Status)
	assert.Equal(t, "Verified via OTP", data.StageHistory[1].Remarks)
}

func TestPopulateStageHistory_OTPPending(t *testing.T) {
	h := &StatusHandler{}
	officeID := int64(10000078)
	now := time.Now().UTC()
	sr := &domain.ServiceRequest{
		RequestID:    "req-email-otp-1",
		TicketNumber: "NFS-ECC-20260829-000005",
		RequestType:  "EMAIL_CHANGE",
		AuthMethod:   "OTP",
		Status:       "CREATED",
		OfficeID:     &officeID,
		CreatedAt:    now,
		UpdatedAt:    now,
	}
	data := &resp.RequestDetailData{}

	h.populateStageHistory(context.Background(), sr, data)

	assert.NotNil(t, data.CurrentStage)
	assert.Equal(t, "OTP_VERIFICATION", *data.CurrentStage)
	assert.Nil(t, data.QCDecision)
	assert.Nil(t, data.ApprovalDecision)

	assert.Len(t, data.StageHistory, 2)
	assert.Equal(t, "INDEXED", data.StageHistory[0].Stage)
	assert.Equal(t, "PENDING", data.StageHistory[0].Status)

	assert.Equal(t, "OTP_VERIFICATION", data.StageHistory[1].Stage)
	assert.Equal(t, "PENDING", data.StageHistory[1].Status)
	assert.Empty(t, data.StageHistory[1].CompletedAt)
}

func TestPopulateStageHistory_CPChannel(t *testing.T) {
	h := &StatusHandler{}
	officeID := int64(29660407)
	now := time.Now().UTC()
	sr := &domain.ServiceRequest{
		RequestID:    "req-cp-1",
		TicketNumber: "NFS-NAM-20261021-000001",
		RequestType:  "NAME_CHANGE",
		AuthMethod:   "MANUAL",
		Channel:      "CP",
		Status:       "COMPLETED",
		OfficeID:     &officeID,
		CreatedAt:    now.Add(-2 * time.Hour),
		UpdatedAt:    now,
	}
	data := &resp.RequestDetailData{}

	h.populateStageHistory(context.Background(), sr, data)

	assert.NotNil(t, data.CurrentStage)
	assert.Equal(t, "COMPLETED", *data.CurrentStage)
	assert.NotNil(t, data.QCDecision)
	assert.Equal(t, "APPROVED_FOR_APPROVAL", *data.QCDecision)
	assert.NotNil(t, data.ApprovalDecision)
	assert.Equal(t, "APPROVED", *data.ApprovalDecision)

	// CP channel has exactly 3 stages: INDEXED, PENDING_QC, APPROVAL (DATA_ENTRY is skipped)
	assert.Len(t, data.StageHistory, 3)
	assert.Equal(t, "INDEXED", data.StageHistory[0].Stage)
	assert.Equal(t, "PENDING_QC", data.StageHistory[1].Stage)
	assert.Equal(t, "ROUTED", data.StageHistory[1].Status)
	assert.Equal(t, "APPROVAL", data.StageHistory[2].Stage)
	assert.Equal(t, "COMPLETED", data.StageHistory[2].Status)
}

func TestPopulateStageHistory_IMSChannel(t *testing.T) {
	h := &StatusHandler{}
	officeID := int64(29660407)
	now := time.Now().UTC()
	sr := &domain.ServiceRequest{
		RequestID:    "req-ims-1",
		TicketNumber: "NFS-NAM-20261021-000002",
		RequestType:  "NAME_CHANGE",
		AuthMethod:   "MANUAL",
		Channel:      "IMS",
		Status:       "COMPLETED",
		OfficeID:     &officeID,
		CreatedAt:    now.Add(-2 * time.Hour),
		UpdatedAt:    now,
	}
	data := &resp.RequestDetailData{}

	h.populateStageHistory(context.Background(), sr, data)

	assert.NotNil(t, data.CurrentStage)
	assert.Equal(t, "COMPLETED", *data.CurrentStage)

	// IMS channel has all 4 stages: INDEXED, DATA_ENTRY, PENDING_QC, APPROVAL
	assert.Len(t, data.StageHistory, 4)
	assert.Equal(t, "INDEXED", data.StageHistory[0].Stage)
	assert.Equal(t, "DATA_ENTRY", data.StageHistory[1].Stage)
	assert.Equal(t, "COMPLETED", data.StageHistory[1].Status)
	assert.Equal(t, "PENDING_QC", data.StageHistory[2].Stage)
	assert.Equal(t, "ROUTED", data.StageHistory[2].Status)
	assert.Equal(t, "APPROVAL", data.StageHistory[3].Stage)
	assert.Equal(t, "COMPLETED", data.StageHistory[3].Status)
}

func TestStrDeref_WithNilAndNonNil(t *testing.T) {
	assert.Equal(t, "", strDeref(nil))
	s := "test@example.com"
	assert.Equal(t, "test@example.com", strDeref(&s))
}

func TestEmailDetailSummary_NilOldEmail(t *testing.T) {
	detail := domain.EmailChangeDetail{
		DetailID:  "det-1",
		RequestID: "req-1",
		OldEmail:  nil,
		NewEmail:  "new@example.com",
	}
	summary := resp.EmailDetailSummary{
		OldEmailID: strDeref(detail.OldEmail),
		NewEmailID: detail.NewEmail,
	}
	assert.Equal(t, "", summary.OldEmailID)
	assert.Equal(t, "new@example.com", summary.NewEmailID)
}

func TestMobileDetailSummary_NilOldMobile(t *testing.T) {
	detail := domain.MobileChangeDetail{
		DetailID:        "det-2",
		RequestID:       "req-2",
		OldMobileNumber: nil,
		NewMobileNumber: "9876543210",
	}
	summary := resp.MobileDetailSummary{
		OldMobileNumber: strDeref(detail.OldMobileNumber),
		NewMobileNumber: detail.NewMobileNumber,
	}
	assert.Equal(t, "", summary.OldMobileNumber)
	assert.Equal(t, "9876543210", summary.NewMobileNumber)
}




