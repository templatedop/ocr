package activities

import (
	"customer-service/client"
	"customer-service/repo/postgres"

	config "gitlab.cept.gov.in/it-2.0-common/api-config"
	dblib "gitlab.cept.gov.in/it-2.0-common/n-api-db"
)

type Activities struct {
	db                    *dblib.DB
	cfg                   *config.Config
	customerRepo          *postgres.CustomerRepository
	addressRepo           *postgres.AddressRepository
	contactRepo           *postgres.ContactRepository
	employmentRepo        *postgres.EmploymentRepository
	bankAccountRepo       *postgres.BankAccountRepository
	paymentInstrumentRepo *postgres.PaymentInstrumentRepository
	preferenceRepo        *postgres.PreferenceRepository
	additionalInfoRepo    *postgres.AdditionalInfoRepository
	roleRepo              *postgres.RoleRepository
	deduplicationRepo     *postgres.DeduplicationRepository
	lookupRepo            *postgres.LookupRepository
	smsClient             *client.SMSClient
	mailClient            *client.MailClient
	docRepo               *postgres.DocumentUploadRepository
}

func NewActivities(
	db *dblib.DB,
	cfg *config.Config,
	customerRepo *postgres.CustomerRepository,
	addressRepo *postgres.AddressRepository,
	contactRepo *postgres.ContactRepository,
	employmentRepo *postgres.EmploymentRepository,
	bankAccountRepo *postgres.BankAccountRepository,
	paymentInstrumentRepo *postgres.PaymentInstrumentRepository,
	preferenceRepo *postgres.PreferenceRepository,
	additionalInfoRepo *postgres.AdditionalInfoRepository,
	roleRepo *postgres.RoleRepository,
	deduplicationRepo *postgres.DeduplicationRepository,
	lookupRepo *postgres.LookupRepository,
	smsClient *client.SMSClient,
	mailClient *client.MailClient,
	docRepo *postgres.DocumentUploadRepository,
) *Activities {
	return &Activities{
		db:                    db,
		cfg:                   cfg,
		customerRepo:          customerRepo,
		addressRepo:           addressRepo,
		contactRepo:           contactRepo,
		employmentRepo:        employmentRepo,
		bankAccountRepo:       bankAccountRepo,
		paymentInstrumentRepo: paymentInstrumentRepo,
		preferenceRepo:        preferenceRepo,
		additionalInfoRepo:    additionalInfoRepo,
		roleRepo:              roleRepo,
		deduplicationRepo:     deduplicationRepo,
		lookupRepo:            lookupRepo,
		smsClient:             smsClient,
		mailClient:            mailClient,
		docRepo:               docRepo,
	}
}
