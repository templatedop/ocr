//go:build ignore

// This is an archived standalone worker example (func main is commented out).
// Excluded from `go build ./...`; run explicitly with `go run` if needed.
package main

import (
	"encoding/json"
)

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
// 		IdempotencyKey: "test-worker-ping-" + time.Now().Format("20060102-150405"),
// 		ProductType:    "PLI",
// 		Identity: dto.CustomerIdentityInput{
// 			FirstName:            "Test",
// 			LastName:             "Worker",
// 			DOB:                  "1990-01-01",
// 			Gender:               "MALE",
// 			InsuredProposerSame:  true,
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
// 		ID:        "test-worker-ping-" + time.Now().Format("20060102-150405"),
// 		TaskQueue: "customer-tq",
// 	}

// 	log.Printf("Starting workflow: %s", options.ID)
// 	log.Printf("Input: %s", toJSON(testInput))

// 	we, err := c.ExecuteWorkflow(context.Background(), options, "CustomerCreateWorkflow", testInput)
// 	if err != nil {
// 		log.Fatalf("Failed to start workflow: %v", err)
// 	}

// 	log.Printf("Workflow started: %s", we.GetID())
// 	log.Printf("Run ID: %s", we.GetRunID())

// 	var result dto.CustomerCreateOutput
// 	err = we.Get(context.Background(), &result)
// 	if err != nil {
// 		log.Fatalf("Workflow failed: %v", err)
// 	}

// 	log.Printf("Workflow completed successfully!")
// 	log.Printf("Customer ID: %d", result.CustomerID)
// }

func toJSON(v interface{}) string {
	b, _ := json.MarshalIndent(v, "", "  ")
	return string(b)
}
