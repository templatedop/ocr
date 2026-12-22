//go:build ignore

// This is an archived standalone worker example (func main is commented out).
// Excluded from `go build ./...`; run explicitly with `go run` if needed.
package main

// import (
// 	"context"
// 	"customer-service/activities"
// 	"customer-service/repo/postgres"
// 	"customer-service/workflows"
// 	config "gitlab.cept.gov.in/it-2.0-common/api-config"
// 	dblib "gitlab.cept.gov.in/it-2.0-common/n-api-db"
// 	log "gitlab.cept.gov.in/it-2.0-common/n-api-log"
// 	"go.temporal.io/sdk/client"
// 	"go.temporal.io/sdk/worker"
// 	"time"
// )

// func main() {
// 	ctx := context.Background()
// 	cfg, err := config.NewDefaultConfigFactory().NewConfig()
// 	if err != nil {
// 		log.Fatal(ctx, "Failed to load config", "error", err)
// 	}

// 	dbLogger := log.GetLoggerFactory().NewLogger("db")
// 	dbConfig := dblib.DBConfig{
// 		Host:          cfg.GetString("db.host"),
// 		Port:          cfg.GetInt("db.port"),
// 		User:          cfg.GetString("db.username"),
// 		Password:      cfg.GetString("db.password"),
// 		DBName:        cfg.GetString("db.database"),
// 		Schema:        cfg.GetString("db.schema"),
// 		MaxOpenConns:  cfg.GetInt("db.maxconns"),
// 		MaxIdleConns:  cfg.GetInt("db.minconns"),
// 		MaxConnLife:   time.Duration(cfg.GetInt("db.maxconnlifetime")) * time.Minute,
// 		MaxIdleTime:   time.Duration(cfg.GetInt("db.maxconnidletime")) * time.Minute,
// 		Logger:        dbLogger,
// 	}

// 	db, err := dblib.NewDB(ctx, dbConfig)
// 	if err != nil {
// 		log.Fatal(ctx, "Failed to connect to database", "error", err)
// 	}

// 	log.Info(ctx, "Connected to database")

// 	customerRepo := postgres.NewCustomerRepository(db, cfg)
// 	addressRepo := postgres.NewAddressRepository(db, cfg)
// 	contactRepo := postgres.NewContactRepository(db, cfg)
// 	employmentRepo := postgres.NewEmploymentRepository(db, cfg)
// 	bankAccountRepo := postgres.NewBankAccountRepository(db, cfg)
// 	paymentInstrumentRepo := postgres.NewPaymentInstrumentRepository(db, cfg)
// 	preferenceRepo := postgres.NewPreferenceRepository(db, cfg)
// 	additionalInfoRepo := postgres.NewAdditionalInfoRepository(db, cfg)
// 	roleRepo := postgres.NewRoleRepository(db, cfg)
// 	dedupRepo := postgres.NewDeduplicationRepository(db, cfg)
// 	lookupRepo := postgres.NewLookupRepository(db, cfg)

// 	acts := activities.NewActivities(
// 		customerRepo, addressRepo, contactRepo, employmentRepo,
// 		bankAccountRepo, paymentInstrumentRepo, preferenceRepo, additionalInfoRepo,
// 		roleRepo, dedupRepo, lookupRepo,
// 	)

// 	registry := workflows.NewRegistry()
// 	registry.RegisterWorkflow("CustomerCreateWorkflow", workflows.CustomerCreateWorkflow)
// 	registry.RegisterWorkflow("CustomerGetWorkflow", workflows.CustomerGetWorkflow)
// 	registry.RegisterWorkflow("CustomerSearchWorkflow", workflows.CustomerSearchWorkflow)
// 	registry.RegisterWorkflow("CustomerUpdateIdentityWorkflow", workflows.CustomerUpdateIdentityWorkflow)
// 	registry.RegisterWorkflow("CustomerUpdateDocRefsWorkflow", workflows.CustomerUpdateDocRefsWorkflow)
// 	registry.RegisterWorkflow("CustomerUpdateFlagWorkflow", workflows.CustomerUpdateFlagWorkflow)
// 	registry.RegisterWorkflow("CustomerAddressWorkflow", workflows.CustomerAddressWorkflow)
// 	registry.RegisterWorkflow("CustomerContactWorkflow", workflows.CustomerContactWorkflow)
// 	registry.RegisterWorkflow("CustomerEmploymentWorkflow", workflows.CustomerEmploymentWorkflow)
// 	registry.RegisterWorkflow("CustomerBankAccountWorkflow", workflows.CustomerBankAccountWorkflow)
// 	registry.RegisterWorkflow("CustomerPaymentInstrumentWorkflow", workflows.CustomerPaymentInstrumentWorkflow)
// 	registry.RegisterWorkflow("CustomerPreferenceWorkflow", workflows.CustomerPreferenceWorkflow)
// 	registry.RegisterWorkflow("CustomerAdditionalInfoWorkflow", workflows.CustomerAdditionalInfoWorkflow)
// 	registry.RegisterWorkflow("CustomerRoleWorkflow", workflows.CustomerRoleWorkflow)
// 	registry.RegisterWorkflow("CustomerExistsWorkflow", workflows.CustomerExistsCheckWorkflow)
// 	registry.RegisterWorkflow("CustomerBulkLookupWorkflow", workflows.CustomerBulkLookupWorkflow)
// 	registry.RegisterWorkflow("CustomerDeduplicationWorkflow", workflows.CustomerDeduplicationWorkflow)

// 	temporalClient, err := client.Dial(client.Options{
// 		HostPort:  cfg.GetString("temporal.hostPort"),
// 		Namespace: cfg.GetString("temporal.namespace"),
// 	})
// 	if err != nil {
// 		log.Fatal(ctx, "Failed to connect to Temporal", "error", err)
// 	}

// 	taskQueue := cfg.GetString("temporal.taskQueue")
// 	log.Info(ctx, "Starting Temporal worker", "task_queue", taskQueue)

// 	w := worker.New(temporalClient, taskQueue, worker.Options{})

// 	registry.RegisterWithWorker(w)

// 	w.RegisterActivity(acts.CreateCustomer)
// 	w.RegisterActivity(acts.GetCustomerByID)
// 	w.RegisterActivity(acts.GetCustomerByNumber)
// 	w.RegisterActivity(acts.SearchCustomers)
// 	w.RegisterActivity(acts.CheckCustomerExists)
// 	w.RegisterActivity(acts.BulkLookupCustomers)
// 	w.RegisterActivity(acts.UpdateCustomerIdentity)
// 	w.RegisterActivity(acts.UpdateDocumentRefs)
// 	w.RegisterActivity(acts.UpdateKYCStatus)
// 	w.RegisterActivity(acts.UpdateAMLStatus)
// 	w.RegisterActivity(acts.UpdateFraudFlag)
// 	w.RegisterActivity(acts.RunDeduplicationCheck)
// 	w.RegisterActivity(acts.CreateAddress)
// 	w.RegisterActivity(acts.GetAddresses)
// 	w.RegisterActivity(acts.UpdateAddress)
// 	w.RegisterActivity(acts.CreateContact)
// 	w.RegisterActivity(acts.GetContacts)
// 	w.RegisterActivity(acts.UpdateContact)
// 	w.RegisterActivity(acts.CreateEmployment)
// 	w.RegisterActivity(acts.GetEmployment)
// 	w.RegisterActivity(acts.UpdateEmployment)
// 	w.RegisterActivity(acts.CreateBankAccount)
// 	w.RegisterActivity(acts.GetBankAccounts)
// 	w.RegisterActivity(acts.UpdateBankAccount)
// 	w.RegisterActivity(acts.CreatePaymentInstrument)
// 	w.RegisterActivity(acts.GetPaymentInstruments)
// 	w.RegisterActivity(acts.UpdatePaymentInstrument)
// 	w.RegisterActivity(acts.GetPreferences)
// 	w.RegisterActivity(acts.UpdatePreferences)
// 	w.RegisterActivity(acts.UpdateAdditionalInfo)
// 	w.RegisterActivity(acts.GetAdditionalInfo)
// 	w.RegisterActivity(acts.AddCustomerRole)
// 	w.RegisterActivity(acts.GetCustomerRoles)
// 	w.RegisterActivity(acts.DeactivateCustomerRole)

// 	if err := w.Run(worker.InterruptCh()); err != nil {
// 		log.Fatal(ctx, "Worker failed", "error", err)
// 	}
// }
