package bootstrap

import (
	"context"
	"customer-service/activities"
	"customer-service/handler"
	"customer-service/repo/postgres"
	"customer-service/utils"
	"customer-service/workflows"
	"errors"

	apiclient "customer-service/client"

	"github.com/minio/minio-go/v7"
	"github.com/minio/minio-go/v7/pkg/credentials"
	config "gitlab.cept.gov.in/it-2.0-common/api-config"
	serverHandler "gitlab.cept.gov.in/it-2.0-common/n-api-server/handler"
	"go.temporal.io/api/serviceerror"
	"go.temporal.io/sdk/activity"
	"go.temporal.io/sdk/client"
	"go.temporal.io/sdk/worker"
	"go.uber.org/fx"
)

// FxRepo provides all repositories
var FxRepo = fx.Module(
	"RepoModule",
	fx.Provide(
		postgres.NewCustomerRepository,
		postgres.NewAddressRepository,
		postgres.NewContactRepository,
		postgres.NewEmploymentRepository,
		postgres.NewBankAccountRepository,
		postgres.NewPaymentInstrumentRepository,
		postgres.NewPreferenceRepository,
		postgres.NewConsentNoticeRepository,
		postgres.NewAdditionalInfoRepository,
		postgres.NewRoleRepository,
		postgres.NewDeduplicationRepository,
		postgres.NewLookupRepository,
		//nfs
		postgres.NewServiceRequestRepository,
		postgres.NewAddressChangeRepository,
		postgres.NewDocumentUploadRepository,
		postgres.NewAuditLogRepository,
		// Phase 2 — Name Change
		postgres.NewNameChangeRepository,
		// Phase 3 — Policy Lookup for PM Notification
		postgres.NewPolicyLookupRepository,
		// Phase 3 — Mobile Change
		postgres.NewMobileChangeRepository,
		// Phase 3 — Email Change
		postgres.NewEmailChangeRepository,
		// Bank Detail Change (migration 030)
		postgres.NewBankDetailChangeRepository,
		// Manual PAN Change (migration 063)
		postgres.NewPANChangeRepository,
		// Form 121 / UIN (migration 035) — this service is the UIN system of record.
		postgres.NewForm121Repository,
		//cpc and onboarding
		postgres.NewCustomerCPCRepository,
		postgres.NewCPCApplicationRepository,
		// CID Merge / Unmerge
		postgres.NewMergeRepository,
		postgres.NewOTPRepository,
		postgres.NewCustomerLeadRepository,
		// PMTGW Payment Gateway (migration 032)
		postgres.NewPaymentTransactionRepository,
		postgres.NewPaymentGatewayAPILogRepository,
		// SBI e-Mandate / e-NACH mandate registration (migration 038)
		postgres.NewEnachMandateRepository,
		postgres.NewEnachAPILogRepository,
	),
)

// FxActivities provides activities
var FxActivities = fx.Module(
	"ActivitiesModule",
	fx.Provide(
		activities.NewActivities,
	),
)

// FxWorkflows provides workflow registry
var FxWorkflows = fx.Module(
	"WorkflowsModule",
	fx.Provide(
		func() *workflows.Registry {
			registry := workflows.NewRegistry()

			// Register all 17 workflows
			registry.RegisterWorkflow("CustomerCreateWorkflow", workflows.CustomerCreateWorkflow)
			registry.RegisterWorkflow("CustomerCreateSplitWorkflow", workflows.CustomerCreateWorkflowSplit)
			registry.RegisterWorkflow("CustomerGetWorkflow", workflows.CustomerGetWorkflow)
			registry.RegisterWorkflow("CustomerSearchWorkflow", workflows.CustomerSearchWorkflow)
			registry.RegisterWorkflow("CustomerUpdateIdentityWorkflow", workflows.CustomerUpdateIdentityWorkflow)
			registry.RegisterWorkflow("CustomerUpdateDocRefsWorkflow", workflows.CustomerUpdateDocRefsWorkflow)
			registry.RegisterWorkflow("CustomerUpdateFlagWorkflow", workflows.CustomerUpdateFlagWorkflow)
			registry.RegisterWorkflow("CustomerAddressWorkflow", workflows.CustomerAddressWorkflow)
			registry.RegisterWorkflow("CustomerContactWorkflow", workflows.CustomerContactWorkflow)
			registry.RegisterWorkflow("CustomerEmploymentWorkflow", workflows.CustomerEmploymentWorkflow)
			registry.RegisterWorkflow("CustomerBankAccountWorkflow", workflows.CustomerBankAccountWorkflow)
			registry.RegisterWorkflow("CustomerPaymentInstrumentWorkflow", workflows.CustomerPaymentInstrumentWorkflow)
			registry.RegisterWorkflow("CustomerPreferenceWorkflow", workflows.CustomerPreferenceWorkflow)
			registry.RegisterWorkflow("CustomerAdditionalInfoWorkflow", workflows.CustomerAdditionalInfoWorkflow)
			registry.RegisterWorkflow("CustomerRoleWorkflow", workflows.CustomerRoleWorkflow)
			registry.RegisterWorkflow("CustomerExistsWorkflow", workflows.CustomerExistsCheckWorkflow)
			registry.RegisterWorkflow("CustomerBulkLookupWorkflow", workflows.CustomerBulkLookupWorkflow)
			registry.RegisterWorkflow("CustomerDeduplicationWorkflow", workflows.CustomerDeduplicationWorkflow)

			registry.RegisterWorkflow("AadhaarNameChangeWorkflow", workflows.AadhaarNameChangeWorkflow)
			registry.RegisterWorkflow("ManualNameChangeWorkflow", workflows.ManualNameChangeWorkflow)
			registry.RegisterWorkflow("WithdrawalWorkflow", workflows.WithdrawalWorkflow)
			registry.RegisterWorkflow("AadhaarAddressChangeWorkflow", workflows.AadhaarAddressChangeWorkflow)
			registry.RegisterWorkflow("ManualAddressChangeWorkflow", workflows.ManualAddressChangeWorkflow)
			registry.RegisterWorkflow("MobileChangeWorkflow", workflows.MobileChangeWorkflow)
			registry.RegisterWorkflow("EmailChangeWorkflow", workflows.EmailChangeWorkflow)
			// Manual (no-OTP) contact change — indexing → data entry → QC →
			// approval (migration 043). Reuses the mobile / email change
			// activities already registered below; no new activity is needed.
			registry.RegisterWorkflow("ManualMobileChangeWorkflow", workflows.ManualMobileChangeWorkflow)
			registry.RegisterWorkflow("ManualEmailChangeWorkflow", workflows.ManualEmailChangeWorkflow)
			registry.RegisterWorkflow("ManualBankDetailChangeWorkflow", workflows.ManualBankDetailChangeWorkflow)
			registry.RegisterWorkflow("ManualPANChangeWorkflow", workflows.ManualPANChangeWorkflow)
			registry.RegisterWorkflow("EKYCBankDetailChangeWorkflow", workflows.EKYCBankDetailChangeWorkflow)
			// Billing method / frequency change — mobile OTP + email OTP → Policy Management (migration 044)
			registry.RegisterWorkflow("BillingChangeWorkflow", workflows.BillingChangeWorkflow)
			// Policy assignment / re-assignment — mobile OTP + email OTP → Policy Management (migration 045)
			registry.RegisterWorkflow("AssignmentWorkflow", workflows.AssignmentWorkflow)
			registry.RegisterWorkflow("PolicyMappingWorkflow", workflows.PolicyMappingWorkflow)
			registry.RegisterWorkflow("Form121DeclarationWorkflow", workflows.Form121DeclarationWorkflow)

			//onboarding and cpc
			registry.RegisterWorkflow("CustomerOnboardingWorkflow", workflows.CustomerOnboardingWorkflow)
			registry.RegisterWorkflow("CustomerCPCDeduplicationWorkflow", workflows.CustomerCPCDeduplicationWorkflow)

			// CID Merge / Unmerge
			registry.RegisterWorkflow("AadhaarMergeWorkflow", workflows.AadhaarMergeWorkflow)
			registry.RegisterWorkflow("ManualMergeWorkflow", workflows.ManualMergeWorkflow)
			registry.RegisterWorkflow("AadhaarUnmergeWorkflow", workflows.AadhaarUnmergeWorkflow)
			registry.RegisterWorkflow("ManualUnmergeWorkflow", workflows.ManualUnmergeWorkflow)

			// PMTGW Payment Gateway (migration 032)
			registry.RegisterWorkflow("PaymentIndentWorkflow", workflows.PaymentIndentWorkflow)
			registry.RegisterWorkflow("PaymentPersistCallbackWorkflow", workflows.PaymentPersistCallbackWorkflow)
			registry.RegisterWorkflow("PaymentAuthorizeWorkflow", workflows.PaymentAuthorizeWorkflow)
			registry.RegisterWorkflow("PaymentStatusCheckWorkflow", workflows.PaymentStatusCheckWorkflow)
			registry.RegisterWorkflow("PaymentReconcileWorkflow", workflows.PaymentReconcileWorkflow)

			// SBI e-Mandate / e-NACH mandate registration (migration 038).
			// EnachReconciliationWorkflow is additionally started on a cron
			// schedule in the lifecycle hook below — it is what satisfies the
			// SRGD's requirement to run Double Verification irrespective of
			// whether a browser response was received.
			registry.RegisterWorkflow("EnachInitiateWorkflow", workflows.EnachInitiateWorkflow)
			registry.RegisterWorkflow("EnachResponseWorkflow", workflows.EnachResponseWorkflow)
			registry.RegisterWorkflow("EnachDoubleVerificationWorkflow", workflows.EnachDoubleVerificationWorkflow)
			registry.RegisterWorkflow("EnachReconciliationWorkflow", workflows.EnachReconciliationWorkflow)
			return registry
		},
	),
)

// FxTemporal provides Temporal client and worker
var FxTemporal = fx.Module(
	"TemporalModule",
	fx.Provide(
		// SMS Client
		func(cfg *config.Config) *apiclient.SMSClient {
			return apiclient.NewSMSClient(
				cfg.GetString("client.external.notification.sms.baseurl"),
				cfg.GetDuration("client.external.notification.sms.timeout"),
				cfg.GetString("client.external.notification.sms.applicationid"),
				cfg.GetString("client.external.notification.sms.facilityid"),
				cfg.GetString("client.external.notification.sms.senderid"),
				cfg.GetString("client.external.notification.sms.entityid"),
			)
		},

		// EMAIL Client
		func(cfg *config.Config) *apiclient.MailClient {
			return apiclient.NewMailClient(
				cfg.GetString("client.external.notification.email.baseurl"),
				cfg.GetDuration("client.external.notification.email.timeout"),
				cfg.GetString("client.external.notification.email.applicationid"),
				cfg.GetString("client.external.notification.email.facilityid"),
				//cfg.GetString("client.external.notification.email.senderid"),
				//cfg.GetString("client.external.notification.email.entityid"),
			)
		},

		// Role Management / Keycloak Client (Keycloak user provisioning)
		func(cfg *config.Config) *apiclient.RoleMgmtClient {
			return apiclient.NewRoleMgmtClient(
				cfg.GetString("client.external.rolemgmt.createplicustomeruser"),
				cfg.GetDuration("client.external.rolemgmt.timeout"),
			)
		},

		// PMTGW Payment Gateway client (migration 032)
		func(cfg *config.Config) *apiclient.PMTGWClient {
			return apiclient.NewPMTGWClient(
				cfg.GetString("pmtgw.baseurl"),
				cfg.GetString("pmtgw.checkouturl"),
				cfg.GetString("pmtgw.apikey"),
				int64(cfg.GetInt("pmtgw.applicationid")),
				cfg.GetDuration("pmtgw.timeout"),
			)
		},

		// SBI e-Mandate client (migration 038).
		//
		// Returns an error ONLY for a malformed enach.fieldnames override — that
		// means a deployment set out to correct the wire contract and got it
		// wrong, and booting with the wrong field names would send bad requests
		// to a live bank. A MISSING merchant key is deliberately NOT fatal: the
		// SBI-issued key is a Phase 0 deliverable that will not exist in dev or
		// early SIT, and every other journey must still start. e-NACH alone then
		// reports itself unavailable (503).
		func(cfg *config.Config) (*apiclient.SBIEMandateClient, error) {
			return apiclient.NewSBIEMandateClient(apiclient.SBIEMandateConfig{
				PostURL:           cfg.GetString("enach.posturl"),
				DVURL:             cfg.GetString("enach.dvurl"),
				ReturnURL:         cfg.GetString("enach.returnurl"),
				MerchantCode:      cfg.GetString("enach.merchantcode"),
				KeyPath:           cfg.GetString("enach.keypath"),
				KeyInline:         cfg.GetString("enach.key"),
				IncludeReturnURL:  cfg.GetBool("enach.returnurlinencdata"),
				FieldNameOverride: cfg.GetString("enach.fieldnames"),
				Timeout:           cfg.GetDuration("enach.timeout"),
			})
		},

		// beimscollections client — AuthorizeCollectionActivity (migration 032)
		func(cfg *config.Config) *apiclient.CollectionsClient {
			c := apiclient.NewCollectionsClient(
				cfg.GetString("beimscollections.baseurl"),
				cfg.GetDuration("beimscollections.timeout"),
			)
			c.LogRequest = cfg.GetBool("beimscollections.logrequest")
			return c
		},

		// agent client — PAN-to-Agent mapping verification
		func(cfg *config.Config) *apiclient.AgentClient {
			return apiclient.NewAgentClient(
				cfg.GetString("agent.baseurl"),
				cfg.GetDuration("agent.timeout"),
			)
		},

		// payroll client — Form 121 EMPLOYEE PAN verification
		// (GET /bank-details/{employee_id}, X-API-Key)
		func(cfg *config.Config) *apiclient.PayrollClient {
			return apiclient.NewPayrollClient(
				cfg.GetString("payroll.baseurl"),
				cfg.GetString("payroll.apikey"),
				cfg.GetDuration("payroll.timeout"),
			)
		},

		// Policy Management write client — billing method / frequency change
		// apply after the two-factor gate (migration 044). Shares the
		// policymgmt config block used by the read-side aggregator.
		func(cfg *config.Config) *apiclient.PolicyMgmtClient {
			return apiclient.NewPolicyMgmtClient(
				cfg.GetString("policymgmt.baseurl"),
				cfg.GetDuration("policymgmt.timeout"),
			)
		},
		// taxation client — Deductor / TAN lookup by office_id
		func(cfg *config.Config) *apiclient.TaxationClient {
			return apiclient.NewTaxationClient(
				cfg.GetString("taxation.baseurl"),
				cfg.GetDuration("taxation.timeout"),
			)
		},
		// bemasterdata client — office reference-data wrappers
		// (/v1/offices/limited-details, /v1/offices/pincode-ho, /v1/offices2/urban-rural).
		func(cfg *config.Config) *apiclient.MasterDataClient {
			return apiclient.NewMasterDataClient(
				cfg.GetString("bemasterdata.baseurl"),
				cfg.GetDuration("bemasterdata.timeout"),
			)
		},
		// bebankreconciliation client — CDDO bank master wrapper (/v1/cddo-bankmaster/:ifsc_code).
		func(cfg *config.Config) *apiclient.BankReconClient {
			return apiclient.NewBankReconClient(
				cfg.GetString("bebankreconciliation.baseurl"),
				cfg.GetDuration("bebankreconciliation.timeout"),
			)
		},
		// bepis client — employee / advisor details wrapper (/v1/advisor-emp-details/:employee_id).
		func(cfg *config.Config) *apiclient.BepisClient {
			return apiclient.NewBepisClient(
				cfg.GetString("bepis.baseurl"),
				cfg.GetDuration("bepis.timeout"),
			)
		},
		// Finacle Core Banking FIXML client — account inquiry wrapper
		// (/v1/core-banking/accounts/:account_number).
		//
		// Never returns an error: a MISSING credential is deliberately NOT
		// fatal, same precedent as the SBI e-Mandate merchant key just above —
		// dev/early-SIT must still boot with every other journey working, and
		// the account inquiry wrapper alone reports itself unavailable (503)
		// until an operator supplies finacle.userid/finacle.password(path).
		func(cfg *config.Config) (*apiclient.FinacleClient, error) {
			return apiclient.NewFinacleClient(apiclient.FinacleConfig{
				PostURL:        cfg.GetString("finacle.posturl"),
				ChannelID:      cfg.GetString("finacle.channelid"),
				ServiceVersion: cfg.GetString("finacle.serviceversion"),
				BankID:         cfg.GetString("finacle.bankid"),
				UserID:         cfg.GetString("finacle.userid"),
				Password:       cfg.GetString("finacle.password"),
				PasswordPath:   cfg.GetString("finacle.passwordpath"),
				ContentType:    cfg.GetString("finacle.contenttype"),
				Timeout:        cfg.GetDuration("finacle.timeout"),
			})
		},
		// beimspolicyissue client — office lookup wrapper (/v1/office).
		func(cfg *config.Config) *apiclient.PolicyIssueClient {
			return apiclient.NewPolicyIssueClient(
				cfg.GetString("beimspolicyissue.baseurl"),
				cfg.GetDuration("beimspolicyissue.timeout"),
			)
		},
		// bemailgateway client for portal notification e-mails (/v1/email-request).
		func(cfg *config.Config) *apiclient.PortalMailClient {
			return apiclient.NewPortalMailClient(
				cfg.GetString("mailgateway.baseurl"),
				cfg.GetString("mailgateway.applicationid"),
				cfg.GetString("mailgateway.facilityid"),
				cfg.GetString("mailgateway.priority"),
				cfg.GetDuration("mailgateway.timeout"),
			)
		},
		func(cfg *config.Config) (client.Client, error) {
			temporalHost := cfg.GetString("temporal.host")
			temporalPort := cfg.GetString("temporal.port")
			temporalNamespace := cfg.GetString("temporal.namespace")

			return client.Dial(client.Options{
				HostPort:  temporalHost + ":" + temporalPort,
				Namespace: temporalNamespace,
			})
		},
		func(c client.Client, cfg *config.Config, registry *workflows.Registry, acts *activities.Activities,
			srRepo *postgres.ServiceRequestRepository, nameRepo *postgres.NameChangeRepository,
			addrRepo *postgres.AddressChangeRepository, policyRepo *postgres.PolicyLookupRepository,
			addressRepo *postgres.AddressRepository,
			bankRepo *postgres.BankDetailChangeRepository,
			panRepo *postgres.PANChangeRepository,
			bankAcctRepo *postgres.BankAccountRepository,
			employmentRepo *postgres.EmploymentRepository,
			form121Repo *postgres.Form121Repository,
			mcRepo *postgres.MobileChangeRepository, ecRepo *postgres.EmailChangeRepository, auditRepo *postgres.AuditLogRepository,
			custRepo *postgres.CustomerRepository, docRepo *postgres.DocumentUploadRepository, otpRepo *postgres.OTPRepository, kyc *activities.KYCActivities,
			custAct *activities.CustomerActivities,
			dedupAct *activities.DedupActivities,
			mergeRepo *postgres.MergeRepository,
			smsClient *apiclient.SMSClient,
			mailClient *apiclient.MailClient,
			paymentTxnRepo *postgres.PaymentTransactionRepository,
			paymentLogRepo *postgres.PaymentGatewayAPILogRepository,
			pmtgwClient *apiclient.PMTGWClient,
			collectionsClient *apiclient.CollectionsClient,
			enachMandateRepo *postgres.EnachMandateRepository,
			enachLogRepo *postgres.EnachAPILogRepository,
			sbiEMandateClient *apiclient.SBIEMandateClient,
			policyMgmtClient *apiclient.PolicyMgmtClient,
			lc fx.Lifecycle,
		) (worker.Worker, error) {
			taskQueue := cfg.GetString("temporal.taskQueue")
			if taskQueue == "" {
				taskQueue = "customer-tq" // Default task queue
			}

			w := worker.New(c, taskQueue, worker.Options{})

			// Register all workflows from registry
			registry.RegisterWithWorker(w)

			// Register all activities
			w.RegisterActivity(acts.CreateCustomer)
			w.RegisterActivity(acts.CreateCustomerMaster)
			w.RegisterActivity(acts.UpdateCustomerMaster)
			w.RegisterActivity(acts.CreateCustomerDetails)
			w.RegisterActivity(acts.UpdateCustomerDetails)
			w.RegisterActivity(acts.UploadCustomerDocumentsECMS)
			w.RegisterActivity(acts.EKYCChangesForPM) // eKYC update → Policy Management change check
			w.RegisterActivity(acts.CheckReferenceKeyOwner)
			w.RegisterActivity(acts.DeleteCustomerMaster)
			w.RegisterActivity(acts.GetCustomerByID)
			w.RegisterActivity(acts.GetCustomerByNumber)
			w.RegisterActivity(acts.SearchCustomers)
			w.RegisterActivity(acts.CheckCustomerExists)
			w.RegisterActivity(acts.BulkLookupCustomers)
			w.RegisterActivity(acts.UpdateCustomerIdentity)
			w.RegisterActivity(acts.UpdateDocumentRefs)
			w.RegisterActivity(acts.UpdateKYCStatus)
			w.RegisterActivity(acts.UpdateAMLStatus)
			w.RegisterActivity(acts.UpdateFraudFlag)
			w.RegisterActivity(acts.RunDeduplicationCheck)
			w.RegisterActivity(acts.CreateAddress)
			w.RegisterActivity(acts.GetAddresses)
			w.RegisterActivity(acts.UpdateAddress)
			w.RegisterActivity(acts.CreateContact)
			w.RegisterActivity(acts.GetContacts)
			w.RegisterActivity(acts.UpdateContact)
			w.RegisterActivity(acts.CreateEmployment)
			w.RegisterActivity(acts.GetEmployment)
			w.RegisterActivity(acts.UpdateEmployment)
			w.RegisterActivity(acts.CreateBankAccount)
			w.RegisterActivity(acts.GetBankAccounts)
			w.RegisterActivity(acts.UpdateBankAccount)
			w.RegisterActivity(acts.CreatePaymentInstrument)
			w.RegisterActivity(acts.GetPaymentInstruments)
			w.RegisterActivity(acts.UpdatePaymentInstrument)
			w.RegisterActivity(acts.GetPreferences)
			w.RegisterActivity(acts.UpdatePreference)
			w.RegisterActivity(acts.CreatePreference)
			w.RegisterActivity(acts.UpdateAdditionalInfo)
			w.RegisterActivity(acts.GetAdditionalInfo)
			w.RegisterActivity(acts.AddCustomerRole)
			w.RegisterActivity(acts.GetCustomerRoles)
			w.RegisterActivity(acts.DeactivateCustomerRole)
			//cpc and onboarding
			w.RegisterActivity(kyc.UploadKYCDocuments)
			w.RegisterActivity(kyc.DeleteKYCDocuments)
			w.RegisterActivity(kyc.StageCPCApplication)
			w.RegisterActivity(kyc.FinalizeCPCApplication)
			//w.RegisterActivity(custAct.CreateCustomerMaster)
			//w.RegisterActivity(custAct.CreateCustomerDetails)
			//w.RegisterActivity(custAct.DeleteCustomerMaster)
			w.RegisterActivity(dedupAct.FindDuplicates)
			nameAct := activities.NewNameChangeActivities(srRepo, nameRepo, auditRepo, custRepo, docRepo, smsClient, mailClient, *cfg, c)
			w.RegisterActivity(nameAct)
			// Register mobile change activities
			mobileAct := activities.NewMobileChangeActivities(srRepo, mcRepo, custRepo, otpRepo, smsClient, mailClient, cfg)
			w.RegisterActivityWithOptions(mobileAct.LoadMobileChangeRequest, activity.RegisterOptions{Name: "LoadMobileChangeRequest"})
			w.RegisterActivityWithOptions(mobileAct.SendOTP, activity.RegisterOptions{Name: "SendOTP"})
			w.RegisterActivityWithOptions(mobileAct.VerifyOTP, activity.RegisterOptions{Name: "VerifyOTP"})
			w.RegisterActivityWithOptions(mobileAct.MobileUpdateStatus, activity.RegisterOptions{Name: "MobileUpdateStatus"})
			w.RegisterActivityWithOptions(mobileAct.UpdateMobileData, activity.RegisterOptions{Name: "UpdateMobileData"})
			w.RegisterActivityWithOptions(mobileAct.CustomerMobileUpdate, activity.RegisterOptions{Name: "CustomerMobileUpdate"})
			w.RegisterActivityWithOptions(mobileAct.SendMobileChangeSuccessNotification, activity.RegisterOptions{Name: "SendMobileChangeSuccessNotification"})

			// Register email change activities
			emailAct := activities.NewEmailChangeActivities(srRepo, ecRepo, custRepo, otpRepo, smsClient, mailClient, cfg)
			w.RegisterActivityWithOptions(emailAct.LoadEmailChangeRequest, activity.RegisterOptions{Name: "LoadEmailChangeRequest"})
			//w.RegisterActivityWithOptions(emailAct.SendOTP, activity.RegisterOptions{Name: "SendOTP"})
			//w.RegisterActivityWithOptions(emailAct.VerifyOTP, activity.RegisterOptions{Name: "VerifyOTP"})
			w.RegisterActivityWithOptions(emailAct.EmailUpdateStatus, activity.RegisterOptions{Name: "EmailUpdateStatus"})
			w.RegisterActivityWithOptions(emailAct.UpdateEmailData, activity.RegisterOptions{Name: "UpdateEmailData"})
			w.RegisterActivityWithOptions(emailAct.CustomerEmailUpdate, activity.RegisterOptions{Name: "CustomerEmailUpdate"})
			w.RegisterActivityWithOptions(emailAct.SendEmailChangeSuccessNotification, activity.RegisterOptions{Name: "SendEmailChangeSuccessNotification"})
			// CID Merge / Unmerge activities
			mergeAct := activities.NewMergeActivities(srRepo, mergeRepo, custRepo, cfg, &c)
			w.RegisterActivityWithOptions(mergeAct.StoreWorkflowState, activity.RegisterOptions{Name: "CIDStoreWorkflowState"})
			w.RegisterActivityWithOptions(mergeAct.RequestAadhaarOTP, activity.RegisterOptions{Name: "CIDRequestAadhaarOTP"})
			w.RegisterActivityWithOptions(mergeAct.VerifyAadhaarOTP, activity.RegisterOptions{Name: "CIDVerifyAadhaarOTP"})
			w.RegisterActivityWithOptions(mergeAct.AssignToCPC, activity.RegisterOptions{Name: "CIDAssignToCPC"})
			w.RegisterActivityWithOptions(mergeAct.UpdateStatus, activity.RegisterOptions{Name: "CIDUpdateStatus"})
			w.RegisterActivityWithOptions(mergeAct.ValidateDocuments, activity.RegisterOptions{Name: "CIDValidateDocuments"})
			w.RegisterActivityWithOptions(mergeAct.ExecuteMerge, activity.RegisterOptions{Name: "ExecuteMerge"})
			w.RegisterActivityWithOptions(mergeAct.ExecuteUnmerge, activity.RegisterOptions{Name: "ExecuteUnmerge"})
			w.RegisterActivityWithOptions(mergeAct.EvaluateUnmergeEligibility, activity.RegisterOptions{Name: "EvaluateUnmergeEligibility"})
			w.RegisterActivityWithOptions(mergeAct.EvaluatePortalControls, activity.RegisterOptions{Name: "CIDEvaluatePortalControls"})
			w.RegisterActivityWithOptions(mergeAct.ValidateMerge, activity.RegisterOptions{Name: "CIDValidateMerge"})
			w.RegisterActivityWithOptions(mergeAct.GenerateAckReceipt, activity.RegisterOptions{Name: "CIDGenerateAckReceipt"})
			w.RegisterActivityWithOptions(mergeAct.Escalate, activity.RegisterOptions{Name: "CIDEscalate"})

			addrAct := activities.NewAddressChangeActivities(srRepo, addrRepo, auditRepo, custRepo, smsClient, mailClient, cfg, &c)
			w.RegisterActivityWithOptions(addrAct.StoreWorkflowState, activity.RegisterOptions{Name: "StoreWorkflowState"})
			w.RegisterActivityWithOptions(addrAct.ValidateAddressRequest, activity.RegisterOptions{Name: "ValidateAddressRequest"})
			w.RegisterActivityWithOptions(addrAct.CreateAddressServiceRequest, activity.RegisterOptions{Name: "CreateAddressServiceRequest"})
			w.RegisterActivityWithOptions(addrAct.RequestAadhaarOTP, activity.RegisterOptions{Name: "RequestAadhaarOTP"})
			w.RegisterActivityWithOptions(addrAct.VerifyAadhaarOTP, activity.RegisterOptions{Name: "VerifyAadhaarOTP"})
			w.RegisterActivityWithOptions(addrAct.Send2FAOTP, activity.RegisterOptions{Name: "Send2FAOTP"})
			w.RegisterActivityWithOptions(addrAct.SendDual2FAOTP, activity.RegisterOptions{Name: "SendDual2FAOTP"})
			w.RegisterActivityWithOptions(addrAct.UpdateAddressData, activity.RegisterOptions{Name: "UpdateAddressData"})
			w.RegisterActivityWithOptions(addrAct.AssignToCPC, activity.RegisterOptions{Name: "AssignToCPC"})
			// w.RegisterActivityWithOptions(addrAct.UpdateStatus, activity.RegisterOptions{Name: "UpdateStatus"})
			w.RegisterActivityWithOptions(addrAct.UpdateStatus, activity.RegisterOptions{Name: "AddressUpdateStatus"})
			w.RegisterActivityWithOptions(addrAct.CustomerAddressUpdate, activity.RegisterOptions{Name: "CustomerAddressUpdate"})
			w.RegisterActivityWithOptions(addrAct.GenerateAckReceipt, activity.RegisterOptions{Name: "GenerateAckReceipt"})
			w.RegisterActivityWithOptions(addrAct.Escalate, activity.RegisterOptions{Name: "Escalate"})
			w.RegisterActivityWithOptions(addrAct.SendAddressChangeNotification, activity.RegisterOptions{Name: "SendAddressChangeNotification"})
			// Bank Detail eKYC 2FA activities (reuse RequestAadhaarOTP / VerifyAadhaarOTP
			// / Send2FAOTP / StoreWorkflowState registered by addrAct above).
			bankAct := activities.NewBankDetailActivities(srRepo, bankRepo, bankAcctRepo, custRepo, *cfg)
			w.RegisterActivityWithOptions(bankAct.ApplyBankDetailChange, activity.RegisterOptions{Name: "ApplyBankDetailChange"})
			w.RegisterActivityWithOptions(bankAct.BankUpdateStatus, activity.RegisterOptions{Name: "BankUpdateStatus"})

			// Manual PAN change activities (migration 063). Reuses StoreWorkflowState /
			// Escalate / GenerateAckReceipt (addrAct) and the missing-documents activities.
			panAct := activities.NewPANChangeActivities(srRepo, panRepo)
			w.RegisterActivityWithOptions(panAct.ApplyPANChange, activity.RegisterOptions{Name: "ApplyPANChange"})
			w.RegisterActivityWithOptions(panAct.PANUpdateStatus, activity.RegisterOptions{Name: "PANUpdateStatus"})

			// Billing method / frequency change activities (migration 044). Reuses
			// Send2FAOTP / StoreWorkflowState registered by addrAct above.
			billingAct := activities.NewBillingChangeActivities(srRepo, policyMgmtClient)
			w.RegisterActivityWithOptions(billingAct.ApplyBillingChange, activity.RegisterOptions{Name: "ApplyBillingChange"})
			w.RegisterActivityWithOptions(billingAct.BillingUpdateStatus, activity.RegisterOptions{Name: "BillingUpdateStatus"})

			// Policy assignment / re-assignment activities (migration 045). Same
			// shape as the billing journey; reuses Send2FAOTP / StoreWorkflowState.
			assignmentAct := activities.NewAssignmentActivities(srRepo, policyMgmtClient)
			w.RegisterActivityWithOptions(assignmentAct.ApplyAssignment, activity.RegisterOptions{Name: "ApplyAssignment"})
			w.RegisterActivityWithOptions(assignmentAct.AssignmentUpdateStatus, activity.RegisterOptions{Name: "AssignmentUpdateStatus"})

			// Form 121 / UIN activities (migration 035). Reuses StoreWorkflowState
			// registered by addrAct above.
			form121Act := activities.NewForm121Activities(srRepo, form121Repo, custRepo, smsClient, mailClient, *cfg)
			w.RegisterActivityWithOptions(form121Act.Form121UpdateStatus, activity.RegisterOptions{Name: "Form121UpdateStatus"})
			w.RegisterActivityWithOptions(form121Act.IssueUIN, activity.RegisterOptions{Name: "IssueUIN"})
			w.RegisterActivityWithOptions(form121Act.NotifyUINIssued, activity.RegisterOptions{Name: "NotifyUINIssued"})

			withdrawAct := activities.NewWithdrawalActivities(srRepo, auditRepo, custRepo, smsClient, mailClient, *cfg)
			w.RegisterActivityWithOptions(withdrawAct.CheckWithdrawalEligibility, activity.RegisterOptions{Name: "CheckWithdrawalEligibility"})
			w.RegisterActivityWithOptions(withdrawAct.ProcessWithdrawal, activity.RegisterOptions{Name: "ProcessWithdrawal"})
			w.RegisterActivityWithOptions(withdrawAct.UpdateStatus, activity.RegisterOptions{Name: "WithdrawalUpdateStatus"})
			w.RegisterActivityWithOptions(withdrawAct.SendWithdrawalNotification, activity.RegisterOptions{Name: "SendWithdrawalNotification"})

			pmAct := activities.NewPMNotificationActivities(c, policyRepo)
			w.RegisterActivityWithOptions(pmAct.LookupAffectedPolicies, activity.RegisterOptions{Name: "LookupAffectedPolicies"})
			w.RegisterActivityWithOptions(pmAct.RegisterPolicyCustomerMapping, activity.RegisterOptions{Name: "RegisterPolicyCustomerMapping"})
			w.RegisterActivityWithOptions(pmAct.NotifyPolicyManagement, activity.RegisterOptions{Name: "NotifyPolicyManagement"})

			// Manual PAN change → Policy Management (PAN_CHANGE). Reads the approved PAN
			// from pan_change_detail so it never enters the workflow history.
			panAct.SetPolicyManagementNotifier(pmAct)
			w.RegisterActivityWithOptions(panAct.PANNotifyPolicyManagement, activity.RegisterOptions{Name: "PANNotifyPolicyManagement"})

			// Missing-documents send-back (migration 053), shared by the manual name
			// change (WF-NFS-004) and manual address change (WF-NFS-002) workflows.
			missingDocAct := activities.NewMissingDocumentActivities(srRepo, custRepo, smsClient, mailClient)
			w.RegisterActivityWithOptions(missingDocAct.MarkDocumentsMissing, activity.RegisterOptions{Name: "MarkDocumentsMissing"})
			w.RegisterActivityWithOptions(missingDocAct.SendMissingDocNotification, activity.RegisterOptions{Name: "SendMissingDocNotification"})
			w.RegisterActivityWithOptions(missingDocAct.AutoWithdrawMissingDocs, activity.RegisterOptions{Name: "AutoWithdrawMissingDocs"})
			w.RegisterActivityWithOptions(missingDocAct.CancelMissingDocs, activity.RegisterOptions{Name: "CancelMissingDocs"})
			policyMappingAct := activities.NewPolicyMappingActivities(policyRepo, addressRepo, bankAcctRepo, employmentRepo)
			w.RegisterActivityWithOptions(policyMappingAct.ProcessPolicyMapping, activity.RegisterOptions{Name: "ProcessPolicyMapping"})
			w.RegisterActivityWithOptions(policyMappingAct.UpdatePolicyMapping, activity.RegisterOptions{Name: "UpdatePolicyMapping"})
			w.RegisterActivityWithOptions(policyMappingAct.ValidatePolicyMappingInput, activity.RegisterOptions{Name: "ValidatePolicyMappingInput"})

			// PMTGW Payment Gateway activities (migration 032)
			paymentAct := activities.NewPaymentActivities(paymentTxnRepo, paymentLogRepo, pmtgwClient, collectionsClient, cfg)
			w.RegisterActivityWithOptions(paymentAct.CreateIndentActivity, activity.RegisterOptions{Name: "CreateIndentActivity"})
			w.RegisterActivityWithOptions(paymentAct.PersistCallbackActivity, activity.RegisterOptions{Name: "PersistCallbackActivity"})
			w.RegisterActivityWithOptions(paymentAct.AuthorizeCollectionActivity, activity.RegisterOptions{Name: "AuthorizeCollectionActivity"})
			w.RegisterActivityWithOptions(paymentAct.CheckTransactionStatusActivity, activity.RegisterOptions{Name: "CheckTransactionStatusActivity"})
			w.RegisterActivityWithOptions(paymentAct.FindPaymentReconcileCandidatesActivity, activity.RegisterOptions{Name: "FindPaymentReconcileCandidatesActivity"})
			w.RegisterActivityWithOptions(paymentAct.ArmUnpaidRefundActivity, activity.RegisterOptions{Name: "ArmUnpaidRefundActivity"})

			// SBI e-Mandate / e-NACH activities (migration 038)
			enachAct := activities.NewEnachActivities(enachMandateRepo, enachLogRepo, srRepo, sbiEMandateClient, cfg)
			w.RegisterActivityWithOptions(enachAct.BuildMandateRequestActivity, activity.RegisterOptions{Name: "BuildMandateRequestActivity"})
			w.RegisterActivityWithOptions(enachAct.PersistMandateResponseActivity, activity.RegisterOptions{Name: "PersistMandateResponseActivity"})
			w.RegisterActivityWithOptions(enachAct.DoubleVerificationActivity, activity.RegisterOptions{Name: "DoubleVerificationActivity"})
			w.RegisterActivityWithOptions(enachAct.MarkVerificationExpiredActivity, activity.RegisterOptions{Name: "MarkVerificationExpiredActivity"})
			w.RegisterActivityWithOptions(enachAct.FindReconciliationCandidatesActivity, activity.RegisterOptions{Name: "FindReconciliationCandidatesActivity"})

			lc.Append(fx.Hook{
				OnStart: func(ctx context.Context) error {
					go w.Run(worker.InterruptCh())

					// Bootstrap a singleton PolicyMappingWorkflow execution used for signal-driven processing.
					if err := startPolicyMappingWorkflow(ctx, c, taskQueue); err != nil {
						return err
					}

					// e-NACH reconciliation sweep (migration 038). Deliberately
					// non-fatal: failing to schedule the sweep must not stop the
					// service, but it DOES mean mandates with no bank response
					// go unverified, so it is logged as an error inside.
					// TEMPORARILY DISABLED: e-NACH reconciliation sweep is not scheduled.
					// startEnachReconciliationWorkflow(ctx, c, cfg, taskQueue)

					// PMTGW payment sweep (off unless pmtgw.reconcile.enabled).
					startPaymentReconcileWorkflow(ctx, c, cfg, taskQueue)

					return nil
				},
				OnStop: func(ctx context.Context) error {
					w.Stop()
					return nil
				},
			})

			return w, nil
		},
	),
	fx.Invoke(
		func(w worker.Worker) {
			// Worker will be started in lifecycle hook, so no need to start it here
		},
	),
)

func startPolicyMappingWorkflow(ctx context.Context, tc client.Client, taskQueue string) error {
	options := client.StartWorkflowOptions{
		ID:        "policy-mapping-workflow",
		TaskQueue: taskQueue,
	}

	_, err := tc.ExecuteWorkflow(
		ctx,
		options,
		workflows.PolicyMappingWorkflow,
		[]workflows.PolicyMappingWorkflowInput(nil),
	)
	if err == nil {
		return nil
	}

	var alreadyStartedErr *serviceerror.WorkflowExecutionAlreadyStarted
	if errors.As(err, &alreadyStartedErr) {
		// Singleton workflow already running; treat as success during bootstrap.
		return nil
	}

	return err
}

// FxHandler provides all HTTP handler implementations via Uber FX.
var FxHandler = fx.Module(
	"Handlermodule",
	fx.Provide(
		// Phase 1 — Address Change (CORE-001..004)
		fx.Annotate(
			handler.NewAddressChangeHandler,
			fx.As(new(serverHandler.Handler)),
			fx.ResultTags(serverHandler.ServerControllersGroupTag),
		),
		// Phase 2 — Name Change (CORE-005..010)
		fx.Annotate(
			handler.NewNameChangeHandler,
			fx.As(new(serverHandler.Handler)),
			fx.ResultTags(serverHandler.ServerControllersGroupTag),
		),
		// Phase 3 — Lookup + Validation (LU-001..008, VA-001..003)
		fx.Annotate(
			handler.NewLookupHandler,
			fx.As(new(serverHandler.Handler)),
			fx.ResultTags(serverHandler.ServerControllersGroupTag),
		),
		// Phase 3 — Status (ST-001..005)
		fx.Annotate(
			handler.NewStatusHandler,
			fx.As(new(serverHandler.Handler)),
			fx.ResultTags(serverHandler.ServerControllersGroupTag),
		),
		// Phase 3 — Document Management (DM-001..005)
		fx.Annotate(
			handler.NewDocumentHandler,
			fx.As(new(serverHandler.Handler)),
			fx.ResultTags(serverHandler.ServerControllersGroupTag),
		),
		// Phase 3 — CPC Operations (CPC-001..006)
		fx.Annotate(
			handler.NewCPCHandler,
			fx.As(new(serverHandler.Handler)),
			fx.ResultTags(serverHandler.ServerControllersGroupTag),
		),
		// Phase 3 — Mobile Change (WF-NFS-006)
		fx.Annotate(
			handler.NewMobileChangeHandler,
			fx.As(new(serverHandler.Handler)),
			fx.ResultTags(serverHandler.ServerControllersGroupTag),
		),
		// Phase 3 — Email Change (WF-NFS-007)
		fx.Annotate(
			handler.NewEmailChangeHandler,
			fx.As(new(serverHandler.Handler)),
			fx.ResultTags(serverHandler.ServerControllersGroupTag),
		),
		// Manual (no-OTP) Mobile Change — indexing → data entry → QC → approval
		// (migration 043). Runs alongside the OTP journey above.
		fx.Annotate(
			handler.NewManualMobileChangeHandler,
			fx.As(new(serverHandler.Handler)),
			fx.ResultTags(serverHandler.ServerControllersGroupTag),
		),
		// Manual (no-OTP) Email Change — indexing → data entry → QC → approval
		// (migration 043). Runs alongside the OTP journey above.
		fx.Annotate(
			handler.NewManualEmailChangeHandler,
			fx.As(new(serverHandler.Handler)),
			fx.ResultTags(serverHandler.ServerControllersGroupTag),
		),
		// Bank Detail Change (ADD / UPDATE / DEACTIVATE — migration 030)
		fx.Annotate(
			handler.NewBankDetailHandler,
			fx.As(new(serverHandler.Handler)),
			fx.ResultTags(serverHandler.ServerControllersGroupTag),
		),
		// Manual PAN Change — indexing → data entry → QC → approval (migration 063)
		fx.Annotate(
			handler.NewPANChangeHandler,
			fx.As(new(serverHandler.Handler)),
			fx.ResultTags(serverHandler.ServerControllersGroupTag),
		),
		// Billing Method / Frequency Change — mobile + email OTP 2FA (migration 044)
		fx.Annotate(
			handler.NewBillingChangeHandler,
			fx.As(new(serverHandler.Handler)),
			fx.ResultTags(serverHandler.ServerControllersGroupTag),
		),
		// Policy Assignment / Re-assignment — mobile + email OTP 2FA (migration 045)
		fx.Annotate(
			handler.NewAssignmentHandler,
			fx.As(new(serverHandler.Handler)),
			fx.ResultTags(serverHandler.ServerControllersGroupTag),
		),
		// Form 121 / UIN (migration 035) — this service is the UIN system of record.
		fx.Annotate(
			handler.NewForm121Handler,
			fx.As(new(serverHandler.Handler)),
			fx.ResultTags(serverHandler.ServerControllersGroupTag),
		),
		fx.Annotate(
			handler.NewPolicyMappingHandler,
			fx.As(new(serverHandler.Handler)),
			fx.ResultTags(serverHandler.ServerControllersGroupTag),
		),

		fx.Annotate(
			handler.NewOtpHandler,
			fx.As(new(serverHandler.Handler)),
			fx.ResultTags(serverHandler.ServerControllersGroupTag),
		),
		// Customer lead capture via mobile OTP (migration 047) — no service request
		fx.Annotate(
			handler.NewCustomerLeadHandler,
			fx.As(new(serverHandler.Handler)),
			fx.ResultTags(serverHandler.ServerControllersGroupTag),
		),
		//customer onboarding
		fx.Annotate(
			handler.NewCustomerOnboardingHandler,
			fx.As(new(serverHandler.Handler)),
			fx.ResultTags(serverHandler.ServerControllersGroupTag),
		),
		fx.Annotate(
			handler.NewCPCApplicationHandler,
			fx.As(new(serverHandler.Handler)),
			fx.ResultTags(serverHandler.ServerControllersGroupTag),
		),
		// EKYC Customer Creation
		fx.Annotate(
			handler.NewCustomerHandler,
			fx.As(new(serverHandler.Handler)),
			fx.ResultTags(serverHandler.ServerControllersGroupTag),
		),
		// Aadhaar OTP-gen wrapper (AO-001)
		fx.Annotate(
			handler.NewAadhaarOTPHandler,
			fx.As(new(serverHandler.Handler)),
			fx.ResultTags(serverHandler.ServerControllersGroupTag),
		),
		// CID Merge (FR-CIDM-001..004)
		fx.Annotate(
			handler.NewCIDMergeHandler,
			fx.As(new(serverHandler.Handler)),
			fx.ResultTags(serverHandler.ServerControllersGroupTag),
		),
		// CID Unmerge (FR-CIDM-005..007)
		fx.Annotate(
			handler.NewCIDUnmergeHandler,
			fx.As(new(serverHandler.Handler)),
			fx.ResultTags(serverHandler.ServerControllersGroupTag),
		),
		// CID Portal (my-cids)
		fx.Annotate(
			handler.NewPortalCIDHandler,
			fx.As(new(serverHandler.Handler)),
			fx.ResultTags(serverHandler.ServerControllersGroupTag),
		),
		// PMTGW Payment Gateway (migration 032)
		fx.Annotate(
			handler.NewPaymentHandler,
			fx.As(new(serverHandler.Handler)),
			fx.ResultTags(serverHandler.ServerControllersGroupTag),
		),
		// SBI e-Mandate / e-NACH mandate registration (migration 038)
		fx.Annotate(
			handler.NewEnachHandler,
			fx.As(new(serverHandler.Handler)),
			fx.ResultTags(serverHandler.ServerControllersGroupTag),
		),
		// Reference-data wrappers: bemasterdata offices, bebankreconciliation bank
		// master, betaxation deductor, bepis employee details.
		fx.Annotate(
			handler.NewMasterDataProxyHandler,
			fx.As(new(serverHandler.Handler)),
			fx.ResultTags(serverHandler.ServerControllersGroupTag),
		),
		// Finacle Core Banking account inquiry wrapper (FIXML AcctInq).
		fx.Annotate(
			handler.NewFinacleAccountInquiryHandler,
			fx.As(new(serverHandler.Handler)),
			fx.ResultTags(serverHandler.ServerControllersGroupTag),
		),
		// Notification wrappers: templated SMS (bemsggateway) and e-mail (bemailgateway).
		fx.Annotate(
			handler.NewNotificationProxyHandler,
			fx.As(new(serverHandler.Handler)),
			fx.ResultTags(serverHandler.ServerControllersGroupTag),
		),
		// Registration step 1 wrapper: policy verification (beimspolicymgmt).
		fx.Annotate(
			handler.NewPolicyVerifyProxyHandler,
			fx.As(new(serverHandler.Handler)),
			fx.ResultTags(serverHandler.ServerControllersGroupTag),
		),
		// Customer details update (PUT /v1/customer/:customer_id/details).
		fx.Annotate(
			handler.NewCustomerDetailsUpdateHandler,
			fx.As(new(serverHandler.Handler)),
			fx.ResultTags(serverHandler.ServerControllersGroupTag),
		),
		// Customer DOB + gender match (POST /v1/customer/dob-gender/match).
		fx.Annotate(
			handler.NewCustomerDOBGenderMatchHandler,
			fx.As(new(serverHandler.Handler)),
			fx.ResultTags(serverHandler.ServerControllersGroupTag),
		),
		// Office lookup wrapper (beimspolicyissue).
		fx.Annotate(
			handler.NewPolicyIssueOfficeHandler,
			fx.As(new(serverHandler.Handler)),
			fx.ResultTags(serverHandler.ServerControllersGroupTag),
		),
	),
)

// ═══════════════════════════════════════════════════════════════════
// FxMinio — MinIO client + activities that depend on it
// ═══════════════════════════════════════════════════════════════════

var FxMinio = fx.Module(
	"Miniomodule",
	fx.Provide(
		newMinioClient,
		newKYCActivities,
		newCustomerActivities,
		newDedupActivities,
	),
)

// ═══════════════════════════════════════════════════════════════════
// FxOTP - wires the OTP-fixing override for non-prod environments.
//
// otp.fixedvalue is read once at startup. When set (test/training configs
// only - "123456"), every OTP this service generates (customer verification,
// email/mobile/address/name change 2FA, etc, anything going through
// utils.GenerateOTP) comes back as that fixed value instead of a random one.
// Left unset (dev/sit/prod configs), GenerateOTP behaves exactly as before.
// ═══════════════════════════════════════════════════════════════════

var FxOTP = fx.Module(
	"OTPModule",
	fx.Invoke(
		func(cfg *config.Config) {
			utils.SetFixedOTP(cfg.GetString("otp.fixedvalue"))
		},
	),
)

func newMinioClient(cfg *config.Config) (*minio.Client, error) {
	url := cfg.GetString("minio.url")
	accessKey := cfg.GetString("minio.access_key")
	secretKey := cfg.GetString("minio.secret_key")
	useSSL := cfg.GetBool("minio.use_ssl")

	c, err := minio.New(url, &minio.Options{
		Creds:  credentials.NewStaticV4(accessKey, secretKey, ""),
		Secure: useSSL,
	})
	if err != nil {
		return nil, err
	}
	return c, nil
}

func newKYCActivities(
	cfg *config.Config,
	m *minio.Client,
	cpcRepo *postgres.CPCApplicationRepository,
) *activities.KYCActivities {
	return &activities.KYCActivities{
		MinioClient: m,
		Bucket:      cfg.GetString("minio.bucket"),
		CPCRepo:     cpcRepo,
	}
}

func newCustomerActivities(
	custRepo *postgres.CustomerCPCRepository,
) *activities.CustomerActivities {
	return &activities.CustomerActivities{
		Repo: custRepo,
	}
}

func newDedupActivities(
	custRepo *postgres.CustomerCPCRepository,
) *activities.DedupActivities {
	return &activities.DedupActivities{
		Repo: custRepo,
	}
}
