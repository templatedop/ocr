package main

import (
	"context"
	"customer-service/bootstrap"

	bootstrapper "gitlab.cept.gov.in/it-2.0-common/n-api-bootstrapper"
)

func main() {
	app := bootstrapper.New().Options(
		bootstrap.FxHandler,
		bootstrap.FxRepo,
		bootstrap.FxActivities,
		bootstrap.FxWorkflows,
		bootstrap.FxTemporal,
		bootstrap.FxMinio, // MinIO client
		bootstrap.FxOTP,   // OTP fixed-value override (test/training envs)
	)
	app.WithContext(context.Background()).Run()
}
