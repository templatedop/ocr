package main

// import (
// 	"context"
// 	"encoding/json"
// 	"log"
// 	"time"

// 	"customer-service/core/dto"
// 	"go.temporal.io/sdk/client"
// )

// func main() {
// 	c, err := client.Dial(client.Options{
// 		HostPort:  "localhost:7233",
// 		Namespace: "default",
// 	})
// 	if err != nil {
// 		log.Fatalf("Failed to connect to Temporal: %v", err)
// 	}
// 	defer c.Close()

// 	testInput := dto.CustomerCreateInput{
// 		IdempotencyKey: "test-worker-" + time.Now().Format("20060102-150405"),
// 		ProductType:    "PLI",
// 		Identity: dto.CustomerIdentityInput{
// 			FirstName:            "Test",
// 			LastName:             "Worker",
// 			DOB:                  "1990-01-01",
// 			Gender:               "MALE",
// 			InsuredProposerSame:  true,
// 		},
// 		Documents: &dto.DocumentRefsInput{
// 			AadhaarMasked: "1234-5678-9012",
// 			PANNumber:     "ABCDE1234F",
// 		},
// 		Addresses: []dto.AddressInput{
// 			{
// 				AddressType: "PERMANENT",
// 				Line1:       "123 Main Street",
// 				City:        "Mumbai",
// 				District:    "Mumbai",
// 				State:       "Maharashtra",
// 				Country:     "India",
// 				PinCode:     "400001",
// 			},
// 		},
// 		Contacts: []dto.ContactInput{
// 			{
// 				ContactType:  "MOBILE",
// 				ContactValue: "+919876543210",
// 				IsPrimary:    true,
// 			},
// 		},
// 	}

// 	options := client.StartWorkflowOptions{
// 		ID:        "test-worker-" + time.Now().Format("20060102-150405"),
// 		TaskQueue: "customer-tq",
// 	}

// 	log.Printf("Starting workflow: %s", options.ID)

// 	we, err := c.ExecuteWorkflow(context.Background(), options, "CustomerCreateWorkflow", testInput)
// 	if err != nil {
// 		log.Fatalf("Failed to start workflow: %v", err)
// 	}

// 	log.Printf("Workflow started, Run ID: %s", we.GetRunID())

// 	var result dto.CustomerCreateOutput
// 	err = we.Get(context.Background(), &result)
// 	if err != nil {
// 		log.Fatalf("Workflow failed: %v", err)
// 	}

// 	log.Printf("Workflow completed! Customer ID: %d", result.CustomerID)
// }

// func toJSON(v interface{}) string {
// 	b, _ := json.MarshalIndent(v, "", "  ")
// 	return string(b)
// }
