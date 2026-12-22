package workflows

import (
	"customer-service/activities"
	"customer-service/core/constants"
	"customer-service/core/dto"
	"strings"
	"time"

	"go.temporal.io/sdk/temporal"
	"go.temporal.io/sdk/workflow"
)

func CustomerCreateWorkflowSplit(
	ctx workflow.Context,
	input dto.CustomerCreateInput,
) (*dto.CustomerCreateOutput, error) {

	logger := workflow.GetLogger(ctx)
	logger.Info("CustomerCreateWorkflow started",
		"idempotency_key", input.IdempotencyKey)

	// 🔹 Activity Options
	ao := workflow.ActivityOptions{
		StartToCloseTimeout: time.Minute,
		RetryPolicy: &temporal.RetryPolicy{
			InitialInterval:    time.Second,
			BackoffCoefficient: 2.0,
			MaximumInterval:    time.Minute,
			MaximumAttempts:    3,
		},
	}
	ctx = workflow.WithActivityOptions(ctx, ao)

	// 🔹 Prepare Dedup Input
	dedupInput := dto.DedupInput{
		FirstName: input.Identity.FirstName,
		LastName:  input.Identity.LastName,
		DOB:       input.Identity.DOB,
	}

	if input.Documents != nil {
		dedupInput.Aadhaar = normalize(input.Documents.Aadhaar)
		dedupInput.PAN = normalize(input.Documents.PAN)

		dedupInput.AadhaarHash = input.Documents.AadhaarHash
		dedupInput.PANHash = input.Documents.PANHash
	}

	// 🔹 eKYC-update path detection.
	// When an existing customer_id is supplied together with eKYC evidence, this
	// request only updates that customer's eKYC. It must NOT create a new
	// customer and must NOT run deduplication.
	//
	// The evidence differs by source: EAADHAR carries a UIDAI vault
	// reference_key, DigiLocker's e-Aadhaar response has none at all, so the
	// source itself is what marks the request as an eKYC update there.
	isEKYCUpdate := input.CustomerID != nil && *input.CustomerID > 0 &&
		input.EKYC &&
		(input.ReferenceKey != "" || input.Source == constants.EKYCSourceDigiLocker)

	var err error

	if isEKYCUpdate {
		// Guard: a reference_key may belong to only one customer. If it is already
		// assigned to a different customer_id, the eKYC has already been done.
		//
		// Only the EAADHAR path can be checked this way — DigiLocker issues no
		// reference_key, so there is nothing to collide on and the guard is
		// skipped rather than run against an empty string (which would match
		// every customer whose reference_key is unset).
		if input.ReferenceKey != "" {
			var ownerCustomerID int64
			err = workflow.ExecuteActivity(
				ctx,
				"CheckReferenceKeyOwner",
				input.ReferenceKey,
			).Get(ctx, &ownerCustomerID)
			if err != nil {
				logger.Error("CheckReferenceKeyOwner failed", "error", err.Error())
				return nil, err
			}

			if ownerCustomerID != 0 && ownerCustomerID != *input.CustomerID {
				logger.Warn("reference_key already assigned to another customer",
					"existing_customer_id", ownerCustomerID,
					"requested_customer_id", *input.CustomerID)

				return &dto.CustomerCreateOutput{
					Status:     "ALREADY_EKYC",
					CustomerID: ownerCustomerID,
					CreatedAt:  time.Now().UTC().Format("2006-01-02 15:04:05"),
				}, nil
			}
		}
	} else {
		// 🔹 Standard create path — run deduplication.
		var dedupOutput *dto.DedupOutput

		childOpts := workflow.ChildWorkflowOptions{
			WorkflowRunTimeout: time.Second * 60,
		}
		ctx = workflow.WithChildOptions(ctx, childOpts)

		err = workflow.ExecuteChildWorkflow(
			ctx,
			CustomerDeduplicationWorkflow,
			dedupInput,
		).Get(ctx, &dedupOutput)

		// 🔒 FAIL CLOSED — if the duplicate check did not run to completion
		// (query error, timeout, worker unavailable), do NOT create the
		// customer. Creating without the check is how duplicates get in.
		if err != nil || dedupOutput == nil {
			errMsg := "deduplication returned no result"
			if err != nil {
				errMsg = err.Error()
			}
			logger.Error("Deduplication check did not complete; customer NOT created",
				"error", errMsg)

			return &dto.CustomerCreateOutput{
				Status:    "DEDUP_FAILED",
				CreatedAt: time.Now().UTC().Format("2006-01-02 15:04:05"),
			}, nil
		}

		// 🔥 HARD BLOCK LOGIC — block creation only when a match both carries an
		// Aadhaar or PAN identity field AND scores >= 35. A name and/or DOB match
		// alone (or a weak identity match below the threshold) is NOT treated as a
		// duplicate and must not stop customer creation.
		const identityBlockThreshold = 35
		if dedupOutput != nil {
			identityMatches := make([]dto.DedupMatch, 0, len(dedupOutput.Matches))
			for _, m := range dedupOutput.Matches {
				if m.Score < identityBlockThreshold {
					continue
				}
				for _, f := range m.MatchedFields {
					if f == "aadhaar" || f == "pan" {
						identityMatches = append(identityMatches, m)
						break
					}
				}
			}

			if len(identityMatches) > 0 {
				// An existing customer already carries this Aadhaar/PAN with a score
				// at or above the block threshold. This is a hard conflict — block
				// creation and return 409 (DUPLICATE) with the matched customers so
				// the caller knows which record conflicts.
				logger.Warn("Aadhaar/PAN identity match >= threshold detected; blocking creation as duplicate",
					"existing_customer_id", identityMatches[0].ExistingCustomerID,
					"score", identityMatches[0].Score)

				return &dto.CustomerCreateOutput{
					Status:        "DUPLICATE",
					DedupWarnings: identityMatches,
					CreatedAt:     time.Now().UTC().Format("2006-01-02 15:04:05"),
				}, nil
			}
		}
	}

	// 🔹 Soft warnings (optional)
	// 🔹 Step 1: Create Customer Master

	var customerID int64
	if input.CustomerID != nil {
		customerID = *input.CustomerID
	}

	// eKYC update: work out what Policy Management needs to hear about while the
	// old values are still stored (compared inside the activity).
	var pmChanges activities.EKYCPMChangesResult
	notifyPM := false
	if isEKYCUpdate {
		pmChanges, notifyPM = ekycPMChanges(ctx, customerID, input)
	}

	action := "CREATE"
	if isEKYCUpdate {

		logger.Info("UPDATE master")
		action = "UPDATE"

		err = workflow.ExecuteActivity(
			ctx,
			"UpdateCustomerMaster",
			input,
		).Get(ctx, &customerID)

	} else {

		err = workflow.ExecuteActivity(
			ctx,
			"CreateCustomerMaster",
			input,
		).Get(ctx, &customerID)
	}

	if err != nil {
		logger.Error("CreateCustomerMaster failed",
			"error", err.Error())
		return nil, err
	}

	logger.Info("Customer master created",
		"customer_id", customerID)

	// 🔹 Step 2: Create Customer Details
	batchInput := dto.CustomerCreateBatchInput{
		CustomerID: customerID,
		Input:      input,
	}

	var kycReqID string
	if isEKYCUpdate {

		logger.Info("UPDATE details")

		err = workflow.ExecuteActivity(
			ctx,
			"UpdateCustomerDetails",
			batchInput,
		).Get(ctx, nil)

	} else {
		err = workflow.ExecuteActivity(
			ctx,
			"CreateCustomerDetails",
			batchInput,
		).Get(ctx, &kycReqID)
	}

	if err != nil {

		logger.Error("CreateCustomerDetails failed",
			"customer_id", customerID,
			"error", err.Error())

		// 🔁 Compensation (Saga) — undo Step 1, but ONLY when Step 1 created the
		// master. On the eKYC-update path the customer already existed and was
		// merely updated, so deleting it here would destroy a live record over a
		// failed detail write. This path is reachable from DigiLocker too, where
		// no reference_key exists to make the request look like an update.
		if isEKYCUpdate {
			logger.Warn("Skipping compensation: customer master pre-existed (eKYC update)",
				"customer_id", customerID)
		} else {
			logger.Warn("Executing compensation: DeleteCustomerMaster")

			_ = workflow.ExecuteActivity(
				ctx,
				"DeleteCustomerMaster",
				customerID,
			).Get(ctx, nil)
		}

		return nil, err
	}

	// 🔹 Step 3 (eKYC update only): Policy Management keeps its own copy of the
	// customer's name and PERMANENT address on each policy. A new customer has no
	// policies yet, so creation sends no signal and writes every field.
	if isEKYCUpdate && notifyPM {
		notifyPMOfEKYCUpdate(ctx, customerID, pmChanges)
	}

	// 🔹 Step 4: Upload Customer Documents & Photo to ECMS via Activity
	var ecmsOutput dto.CustomerECMSUploadOutput
	var warnings []string
	if strings.TrimSpace(input.FileBase64) != "" || strings.TrimSpace(input.PhotoBase64) != "" {
		photoSource := "MANUAL_UPLOAD"
		if isEKYCUpdate || input.EKYC {
			photoSource = "AADHAAR_VERIFIED"
		}
		ecmsInput := dto.CustomerECMSUploadInput{
			CustomerID:        customerID,
			KycReqID:          kycReqID,
			IdempotencyKey:    input.IdempotencyKey,
			IsEKYC:            input.EKYC,
			DocumentType:      input.DocumentType,
			FileName:          input.FileName,
			FileBase64:        input.FileBase64,
			PhotoBase64:       input.PhotoBase64,
			PhotoUploadSource: photoSource,
			CreatedBy:         input.Identity.CreatedBy,
		}

		ecmsAo := workflow.ActivityOptions{
			StartToCloseTimeout: 30 * time.Second,
			RetryPolicy: &temporal.RetryPolicy{
				InitialInterval:    time.Second,
				BackoffCoefficient: 2.0,
				MaximumAttempts:    3,
			},
		}
		ecmsCtx := workflow.WithActivityOptions(ctx, ecmsAo)

		err = workflow.ExecuteActivity(
			ecmsCtx,
			"UploadCustomerDocumentsECMS",
			ecmsInput,
		).Get(ctx, &ecmsOutput)
		if err != nil {
			logger.Warn("UploadCustomerDocumentsECMS activity completed with error", "customer_id", customerID, "error", err.Error())
			warnings = append(warnings, "ECMS upload warning: "+err.Error())
		}
	}

	// 🔹 Success Response
	output := &dto.CustomerCreateOutput{
		CustomerID:    customerID,
		Status:        "ACTIVE",
		Action:        action,
		KycReqID:      kycReqID,
		PhotoUploaded: &ecmsOutput.PhotoUploaded,
		Warnings:      warnings,
		CreatedAt:     time.Now().UTC().Format("2006-01-02 15:04:05"),
	}

	logger.Info("CustomerCreateWorkflow completed",
		"customer_id", customerID)

	return output, nil
}

func normalize(value string) string {
	value = strings.TrimSpace(value)
	value = strings.ReplaceAll(value, "-", "")
	return strings.ToUpper(value)
}
