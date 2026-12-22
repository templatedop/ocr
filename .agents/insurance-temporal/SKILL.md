---
name: Insurance Temporal
description: Temporal workflow orchestration for long-running insurance business processes including policy lifecycle, claims processing, renewal automation, and saga patterns
---

# Insurance Temporal Skill

## Purpose
Design and implement Temporal workflows for long-running, complex insurance business processes that require reliability, state management, compensation logic, and distributed transaction coordination across microservices.

## When to Use
- Long-running workflows (days, weeks, months, years)
- Policy lifecycle orchestration (issuance, renewals, maturity)
- Claims processing workflows
- Premium collection automation
- Saga patterns for distributed transactions
- Workflows requiring human intervention
- Compensation/rollback logic
- Workflows with scheduled activities

## Key Capabilities

### 1. Workflow Orchestration
- Multi-step business processes
- Activities calling microservices
- State persistence
- Retry policies
- Timeout handling
- Versioning strategies

### 2. Saga Patterns
- Distributed transactions across services
- Compensation logic for failures
- Long-running sagas
- Isolation levels

### 3. Signals & Queries
- **Signals**: External events to running workflows
- **Queries**: Inspect workflow state
- **Updates**: Modify running workflows

### 4. Child Workflows
- Decompose complex workflows
- Parallel execution
- Sub-workflow management

### 5. Continue-As-New
- Infinite workflows (policy lifetime tracking)
- Event history management
- Memory optimization

## Output Format

### Temporal Workflow (Go)

```go
package workflows

import (
    "time"
    "go.temporal.io/sdk/workflow"
    "go.temporal.io/sdk/temporal"
)

// PolicyIssuanceWorkflowInput represents the input for policy issuance
type PolicyIssuanceWorkflowInput struct {
    QuoteID      string
    CustomerID   string
    PolicyType   string
    SumAssured   float64
    TermYears    int
    PremiumMode  string
}

// PolicyIssuanceWorkflowResult represents the output
type PolicyIssuanceWorkflowResult struct {
    PolicyID     string
    PolicyNumber string
    Status       string
    ActivatedAt  time.Time
}

// PolicyIssuanceWorkflow orchestrates the policy issuance process
func PolicyIssuanceWorkflow(ctx workflow.Context, input PolicyIssuanceWorkflowInput) (*PolicyIssuanceWorkflowResult, error) {
    logger := workflow.GetLogger(ctx)
    logger.Info("PolicyIssuanceWorkflow started", "QuoteID", input.QuoteID)
    
    // Set workflow options
    ao := workflow.ActivityOptions{
        StartToCloseTimeout: 10 * time.Minute,
        RetryPolicy: &temporal.RetryPolicy{
            InitialInterval:    time.Second,
            BackoffCoefficient: 2.0,
            MaximumInterval:    time.Minute,
            MaximumAttempts:    3,
        },
    }
    ctx = workflow.WithActivityOptions(ctx, ao)
    
    var result PolicyIssuanceWorkflowResult
    
    // Step 1: Validate quote
    var quoteValid bool
    err := workflow.ExecuteActivity(ctx, ValidateQuoteActivity, input.QuoteID).Get(ctx, &quoteValid)
    if err != nil {
        logger.Error("Quote validation failed", "error", err)
        return nil, err
    }
    if !quoteValid {
        return nil, temporal.NewApplicationError("Invalid quote", "INVALID_QUOTE", nil)
    }
    
    // Step 2: Verify KYC
    var kycVerified bool
    err = workflow.ExecuteActivity(ctx, VerifyKYCActivity, input.CustomerID).Get(ctx, &kycVerified)
    if err != nil {
        logger.Error("KYC verification failed", "error", err)
        return nil, err
    }
    if !kycVerified {
        // Wait for manual KYC verification signal
        logger.Info("Waiting for manual KYC verification")
        var kycSignal KYCVerifiedSignal
        workflow.GetSignalChannel(ctx, "kyc-verified").Receive(ctx, &kycSignal)
        logger.Info("KYC manually verified")
    }
    
    // Step 3: Calculate premium
    var premiumDetails PremiumDetails
    err = workflow.ExecuteActivity(ctx, CalculatePremiumActivity, input).Get(ctx, &premiumDetails)
    if err != nil {
        logger.Error("Premium calculation failed", "error", err)
        return nil, err
    }
    
    // Step 4: Process payment
    var paymentResult PaymentResult
    err = workflow.ExecuteActivity(ctx, ProcessPaymentActivity, PaymentRequest{
        CustomerID: input.CustomerID,
        Amount:     premiumDetails.TotalPremium,
        QuoteID:    input.QuoteID,
    }).Get(ctx, &paymentResult)
    if err != nil {
        logger.Error("Payment processing failed", "error", err)
        // No compensation needed yet (no state changes)
        return nil, err
    }
    
    // Step 5: Create policy
    var policyID string
    err = workflow.ExecuteActivity(ctx, CreatePolicyActivity, CreatePolicyRequest{
        QuoteID:     input.QuoteID,
        CustomerID:  input.CustomerID,
        PolicyType:  input.PolicyType,
        SumAssured:  input.SumAssured,
        TermYears:   input.TermYears,
        PremiumMode: input.PremiumMode,
        PaymentID:   paymentResult.PaymentID,
    }).Get(ctx, &policyID)
    if err != nil {
        logger.Error("Policy creation failed", "error", err)
        // Compensate: Refund payment
        _ = workflow.ExecuteActivity(ctx, RefundPaymentActivity, paymentResult.PaymentID).Get(ctx, nil)
        return nil, err
    }
    
    // Step 6: Underwriting approval (may take days)
    var underwritingDecision UnderwritingDecision
    
    // Start underwriting activity with long timeout
    underwritingAO := workflow.ActivityOptions{
        StartToCloseTimeout: 7 * 24 * time.Hour, // 7 days
        HeartbeatTimeout:    24 * time.Hour,
    }
    underwritingCtx := workflow.WithActivityOptions(ctx, underwritingAO)
    
    err = workflow.ExecuteActivity(underwritingCtx, UnderwritingActivity, policyID).Get(ctx, &underwritingDecision)
    if err != nil {
        logger.Error("Underwriting failed", "error", err)
        // Compensate: Cancel policy and refund
        _ = workflow.ExecuteActivity(ctx, CancelPolicyActivity, policyID).Get(ctx, nil)
        _ = workflow.ExecuteActivity(ctx, RefundPaymentActivity, paymentResult.PaymentID).Get(ctx, nil)
        return nil, err
    }
    
    if !underwritingDecision.Approved {
        logger.Info("Underwriting rejected", "reason", underwritingDecision.Reason)
        // Compensate: Cancel policy and refund
        _ = workflow.ExecuteActivity(ctx, CancelPolicyActivity, policyID).Get(ctx, nil)
        _ = workflow.ExecuteActivity(ctx, RefundPaymentActivity, paymentResult.PaymentID).Get(ctx, nil)
        return nil, temporal.NewApplicationError("Underwriting rejected", "UNDERWRITING_REJECTED", underwritingDecision.Reason)
    }
    
    // Step 7: Activate policy
    var policyNumber string
    err = workflow.ExecuteActivity(ctx, ActivatePolicyActivity, policyID).Get(ctx, &policyNumber)
    if err != nil {
        logger.Error("Policy activation failed", "error", err)
        // Compensate: Cancel policy and refund
        _ = workflow.ExecuteActivity(ctx, CancelPolicyActivity, policyID).Get(ctx, nil)
        _ = workflow.ExecuteActivity(ctx, RefundPaymentActivity, paymentResult.PaymentID).Get(ctx, nil)
        return nil, err
    }
    
    // Step 8: Send welcome email and policy document
    _ = workflow.ExecuteActivity(ctx, SendWelcomeEmailActivity, SendEmailRequest{
        CustomerID:   input.CustomerID,
        PolicyID:     policyID,
        PolicyNumber: policyNumber,
    }).Get(ctx, nil)
    
    // Step 9: Start child workflow for policy lifecycle management
    childWorkflowOptions := workflow.ChildWorkflowOptions{
        WorkflowID: "policy-lifecycle-" + policyID,
    }
    childCtx := workflow.WithChildOptions(ctx, childWorkflowOptions)
    
    childWorkflow := workflow.ExecuteChildWorkflow(childCtx, PolicyLifecycleWorkflow, PolicyLifecycleInput{
        PolicyID:        policyID,
        FirstPremiumPaid: true,
        NextDueDate:      time.Now().AddDate(1, 0, 0), // 1 year
    })
    
    // Don't wait for child workflow to complete (it runs for policy lifetime)
    var childExecution workflow.Execution
    err = childWorkflow.GetChildWorkflowExecution().Get(ctx, &childExecution)
    if err != nil {
        logger.Warn("Failed to start policy lifecycle workflow", "error", err)
    }
    
    result = PolicyIssuanceWorkflowResult{
        PolicyID:     policyID,
        PolicyNumber: policyNumber,
        Status:       "ACTIVE",
        ActivatedAt:  time.Now(),
    }
    
    logger.Info("Policy issuance completed successfully", "PolicyID", policyID, "PolicyNumber", policyNumber)
    return &result, nil
}

// PolicyLifecycleWorkflow manages the entire lifecycle of a policy (years)
func PolicyLifecycleWorkflow(ctx workflow.Context, input PolicyLifecycleInput) error {
    logger := workflow.GetLogger(ctx)
    logger.Info("PolicyLifecycleWorkflow started", "PolicyID", input.PolicyID)
    
    // This workflow runs for the entire policy term (could be 20-30 years)
    // Use Continue-As-New to prevent event history from growing too large
    
    ao := workflow.ActivityOptions{
        StartToCloseTimeout: 5 * time.Minute,
        RetryPolicy: &temporal.RetryPolicy{
            InitialInterval:    time.Second,
            BackoffCoefficient: 2.0,
            MaximumInterval:    time.Minute,
            MaximumAttempts:    5,
        },
    }
    ctx = workflow.WithActivityOptions(ctx, ao)
    
    // Set up signal channels
    premiumPaidChannel := workflow.GetSignalChannel(ctx, "premium-paid")
    policySurrenderChannel := workflow.GetSignalChannel(ctx, "policy-surrender")
    
    // Wait for next premium due date
    timer := workflow.NewTimer(ctx, time.Until(input.NextDueDate))
    
    selector := workflow.NewSelector(ctx)
    
    // Handle premium paid signal
    selector.AddReceive(premiumPaidChannel, func(c workflow.ReceiveChannel, more bool) {
        var premiumPaid PremiumPaidSignal
        c.Receive(ctx, &premiumPaid)
        logger.Info("Premium paid", "PaymentID", premiumPaid.PaymentID)
        input.PremiumsPaid++
        // Reset lapse timer
    })
    
    // Handle surrender signal
    selector.AddReceive(policySurrenderChannel, func(c workflow.ReceiveChannel, more bool) {
        var surrender PolicySurrenderSignal
        c.Receive(ctx, &surrender)
        logger.Info("Policy surrender requested")
        
        // Execute surrender workflow
        _ = workflow.ExecuteActivity(ctx, SurrenderPolicyActivity, input.PolicyID).Get(ctx, nil)
        _ = workflow.ExecuteActivity(ctx, CalculateSurrenderValueActivity, input.PolicyID).Get(ctx, nil)
        // Exit workflow
    })
    
    // Handle timer expiration (premium due)
    selector.AddFuture(timer, func(f workflow.Future) {
        logger.Info("Premium due date reached")
        
        // Check if premium was paid
        var premiumPaid bool
        _ = workflow.ExecuteActivity(ctx, CheckPremiumPaidActivity, input.PolicyID).Get(ctx, &premiumPaid)
        
        if !premiumPaid {
            // Start grace period
            logger.Warn("Premium not paid, grace period started")
            
            // Wait for grace period (30 days)
            gracePeriodTimer := workflow.NewTimer(ctx, 30*24*time.Hour)
            err := gracePeriodTimer.Get(ctx, nil)
            if err == nil {
                // Grace period expired, check again
                _ = workflow.ExecuteActivity(ctx, CheckPremiumPaidActivity, input.PolicyID).Get(ctx, &premiumPaid)
                
                if !premiumPaid {
                    // Lapse policy
                    logger.Error("Premium not paid after grace period, lapsing policy")
                    _ = workflow.ExecuteActivity(ctx, LapsePolicyActivity, input.PolicyID).Get(ctx, nil)
                    return // Exit workflow
                }
            }
        }
        
        // Premium paid, continue to next year
        input.NextDueDate = input.NextDueDate.AddDate(1, 0, 0)
        input.PremiumsPaid++
    })
    
    // Select one event
    selector.Select(ctx)
    
    // Check if policy matured
    if input.PremiumsPaid >= input.TotalPremiums {
        logger.Info("Policy matured")
        _ = workflow.ExecuteActivity(ctx, MaturePolicyActivity, input.PolicyID).Get(ctx, nil)
        return nil // End workflow
    }
    
    // Continue-As-New to prevent event history from growing too large
    // Temporal recommends Continue-As-New after ~10,000 events or ~50MB history
    return workflow.NewContinueAsNewError(ctx, PolicyLifecycleWorkflow, input)
}

// Query handler to get workflow status
func (w *PolicyIssuanceWorkflow) GetStatus(ctx workflow.Context) (*WorkflowStatus, error) {
    // Return current status
    return &WorkflowStatus{
        CurrentStep: w.currentStep,
        Progress:    w.progress,
    }, nil
}
```

### Activity Implementations

```go
package activities

import (
    "context"
    "fmt"
)

type Activities struct {
    policyService  PolicyService
    paymentService PaymentService
    kycService     KYCService
    emailService   EmailService
}

func (a *Activities) ValidateQuoteActivity(ctx context.Context, quoteID string) (bool, error) {
    quote, err := a.policyService.GetQuote(ctx, quoteID)
    if err != nil {
        return false, err
    }
    
    // Validate quote hasn't expired
    if quote.ExpiresAt.Before(time.Now()) {
        return false, nil
    }
    
    return true, nil
}

func (a *Activities) VerifyKYCActivity(ctx context.Context, customerID string) (bool, error) {
    kycStatus, err := a.kycService.GetKYCStatus(ctx, customerID)
    if err != nil {
        return false, err
    }
    
    return kycStatus == "VERIFIED", nil
}

func (a *Activities) CalculatePremiumActivity(ctx context.Context, input PolicyIssuanceWorkflowInput) (*PremiumDetails, error) {
    // Calculate base premium
    basePremium := calculateBasePremium(input.SumAssured, input.TermYears, input.PolicyType)
    
    // Add taxes
    gst := basePremium * 0.18
    
    return &PremiumDetails{
        BasePremium:  basePremium,
        GST:          gst,
        TotalPremium: basePremium + gst,
    }, nil
}

func (a *Activities) ProcessPaymentActivity(ctx context.Context, req PaymentRequest) (*PaymentResult, error) {
    result, err := a.paymentService.ProcessPayment(ctx, req)
    if err != nil {
        return nil, fmt.Errorf("payment failed: %w", err)
    }
    
    if result.Status != "SUCCESS" {
        return nil, fmt.Errorf("payment declined: %s", result.FailureReason)
    }
    
    return result, nil
}

func (a *Activities) CreatePolicyActivity(ctx context.Context, req CreatePolicyRequest) (string, error) {
    policy, err := a.policyService.CreatePolicy(ctx, req)
    if err != nil {
        return "", err
    }
    
    return policy.ID, nil
}

func (a *Activities) RefundPaymentActivity(ctx context.Context, paymentID string) error {
    return a.paymentService.RefundPayment(ctx, paymentID)
}

func (a *Activities) CancelPolicyActivity(ctx context.Context, policyID string) error {
    return a.policyService.CancelPolicy(ctx, policyID)
}

func (a *Activities) UnderwritingActivity(ctx context.Context, policyID string) (*UnderwritingDecision, error) {
    // This activity might:
    // 1. Automatically approve low-risk policies
    // 2. Assign to underwriter for manual review
    // 3. Send heartbeats while waiting for approval
    
    // For high-risk policies, wait for manual approval
    // Use activity heartbeat to keep activity alive
    heartbeatTicker := time.NewTicker(1 * time.Hour)
    defer heartbeatTicker.Stop()
    
    for {
        // Check if decision is made
        decision, err := a.policyService.GetUnderwritingDecision(ctx, policyID)
        if err != nil {
            return nil, err
        }
        
        if decision != nil {
            return decision, nil
        }
        
        // Wait and heartbeat
        select {
        case <-heartbeatTicker.C:
            activity.RecordHeartbeat(ctx, "Waiting for underwriting decision")
        case <-ctx.Done():
            return nil, ctx.Err()
        }
    }
}

func (a *Activities) ActivatePolicyActivity(ctx context.Context, policyID string) (string, error) {
    policy, err := a.policyService.ActivatePolicy(ctx, policyID)
    if err != nil {
        return "", err
    }
    
    return policy.PolicyNumber, nil
}

func (a *Activities) SendWelcomeEmailActivity(ctx context.Context, req SendEmailRequest) error {
    return a.emailService.SendWelcomeEmail(ctx, req)
}
```

## Workflow Patterns

### 1. Saga Pattern (Compensation)
```go
// Execute activities with compensation
step1Result, err := executeWithCompensation(ctx, Step1Activity, compensateStep1)
if err != nil {
    return err
}

step2Result, err := executeWithCompensation(ctx, Step2Activity, compensateStep2)
if err != nil {
    compensateStep1(ctx, step1Result)
    return err
}
```

### 2. Parallel Execution
```go
// Execute multiple activities in parallel
futures := []workflow.Future{
    workflow.ExecuteActivity(ctx, Activity1, input1),
    workflow.ExecuteActivity(ctx, Activity2, input2),
    workflow.ExecuteActivity(ctx, Activity3, input3),
}

// Wait for all to complete
for _, future := range futures {
    err := future.Get(ctx, nil)
    if err != nil {
        return err
    }
}
```

### 3. Human-in-the-Loop
```go
// Wait for manual approval signal
var approvalSignal ApprovalSignal
workflow.GetSignalChannel(ctx, "manual-approval").Receive(ctx, &approvalSignal)

if !approvalSignal.Approved {
    return temporal.NewApplicationError("Rejected", "MANUAL_REJECTION", nil)
}
```

### 4. Timer & Cron
```go
// Wait for specific duration
timer := workflow.NewTimer(ctx, 24*time.Hour)
err := timer.Get(ctx, nil)

// Cron workflow (renewal reminders)
func RenewalReminderWorkflow(ctx workflow.Context) error {
    // Send reminder
    _ = workflow.ExecuteActivity(ctx, SendReminderActivity, nil).Get(ctx, nil)
    
    // Schedule next execution (cron schedule in workflow options)
    return nil
}
```

## Related Skills

- **insurance-analyst**: Business rules define workflow steps
- **insurance-architect**: Saga patterns for distributed transactions
- **insurance-api-flow-designer**: Frontend flows map to Temporal workflows
- **insurance-implementation-generator**: Generate Temporal workflow code

## Best Practices

1. **Determinism**: Workflows must be deterministic
2. **Idempotency**: Activities must be idempotent
3. **Retry Policies**: Set appropriate retry policies
4. **Timeouts**: Set StartToCloseTimeout for all activities
5. **Heartbeats**: Long-running activities should heartbeat
6. **Signals**: Use signals for external events
7. **Queries**: Use queries to inspect workflow state
8. **Continue-As-New**: Use for infinite/long-running workflows
9. **Versioning**: Plan for workflow versioning
10. **Compensation**: Always implement compensation logic

## Example Usage

**Prompt**:
```
Use $insurance-temporal to design a claim processing workflow 
with activities for document verification, investigation, 
approval, and payment. Include compensation logic if claim 
is rejected, and human-in-the-loop for manual reviews.
```

**Output**:
- Complete workflow definition (Go)
- Activity implementations
- Signal handlers
- Compensation logic
- Retry policies
- Timeout configurations
- State machine diagram
