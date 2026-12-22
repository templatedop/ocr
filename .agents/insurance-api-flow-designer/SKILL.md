---
name: Insurance API Flow Designer
description: Map complete frontend user journeys to comprehensive backend API specifications beyond CRUD, including multi-step workflows, event sequences, and state management
---

# Insurance API Flow Designer Skill

## Purpose
Design comprehensive API specifications for complete user journeys in insurance applications, going beyond basic CRUD operations to include multi-step workflows, state transitions, validation sequences, payment flows, and rollback mechanisms.

## When to Use
- Designing APIs for end-to-end user journeys (not just single operations)
- Multi-step processes (quote → KYC → payment → issuance)
- Complex workflows with state management
- Frontend-backend integration planning
- Event-driven user flows
- APIs requiring compensation/rollback logic

## Key Difference from insurance-api-designer
- **insurance-api-designer**: Focus on individual endpoints, CRUD operations, REST/gRPC patterns
- **insurance-api-flow-designer**: Focus on complete journeys, multi-endpoint orchestration, state persistence across steps

## Key Capabilities

### 1. User Journey Mapping
- Identify all steps in a user flow
- Map frontend screens to backend APIs
- Identify state persistence requirements
- Plan for interruption/resumption (save and continue later)

### 2. Multi-Step Workflow APIs
- Initiate workflow
- Progress through steps
- Validate at each step
- Rollback/cancel workflows
- Query workflow status

### 3. State Management
- Session state APIs
- Workflow state persistence
- State transitions and validations
- Resume from checkpoint

### 4. Event Sequence Design
- Events triggered at each step
- Async operations (emails, notifications)
- Event-driven side effects
- Audit trail events

## Output Format

### User Flow Document

```markdown
# API Flow: [Journey Name]

## Journey Overview
**User Goal**: What the user wants to accomplish
**Entry Point**: How user enters this flow (screen, trigger)
**Success Criteria**: What defines successful completion
**Exit Points**: All ways to exit (success, cancel, error)

## Journey Steps

### Step 1: [Step Name]
**Frontend**: [Screen/component]
**User Action**: What user does
**Backend API**: API endpoint(s) called
**State Changes**: What state changes
**Validations**: Rules checked
**Next Step**: Where user goes next
**Error Handling**: What happens on failure

---

## Sequence Diagram

```mermaid
sequenceDiagram
    participant User
    participant Frontend
    participant APIGateway
    participant ServiceA
    participant ServiceB
    participant EventBus
    participant Database
    
    User->>Frontend: Fill quote form
    Frontend->>APIGateway: POST /api/v1/quotes
    APIGateway->>ServiceA: Create quote
    ServiceA->>Database: Save quote (status: DRAFT)
    ServiceA->>EventBus: Publish QuoteCreated
    ServiceA-->>Frontend: Quote ID, next step
    
    Frontend->>User: Show premium calculation
    User->>Frontend: Proceed to KYC
    Frontend->>APIGateway: POST /api/v1/quotes/{id}/proceed-to-kyc
    APIGateway->>ServiceA: Validate quote
    ServiceA->>ServiceB: Initiate KYC
    ServiceB-->>ServiceA: KYC session ID
    ServiceA->>Database: Update quote (status: KYC_PENDING)
    ServiceA-->>Frontend: KYC URL
    
    User->>Frontend: Complete KYC
    Frontend->>APIGateway: POST /api/v1/kyc/{session_id}/submit
    APIGateway->>ServiceB: Submit KYC
    ServiceB->>EventBus: Publish KYCCompleted
    ServiceB-->>Frontend: Success
    
    EventBus->>ServiceA: Consume KYCCompleted
    ServiceA->>Database: Update quote (status: KYC_COMPLETED)
```

## API Endpoints for Flow

### 1. Initiate Quote
```http
POST /api/v1/quotes
Content-Type: application/json

{
  "policy_type": "TERM_LIFE",
  "customer": {
    "name": "John Doe",
    "dob": "1985-05-15",
    "email": "john@example.com"
  },
  "coverage": {
    "sum_assured": 1000000,
    "term_years": 20
  }
}

Response 201:
{
  "quote_id": "quote_abc123",
  "status": "DRAFT",
  "annual_premium": 15000,
  "workflow_state": {
    "current_step": "quote_created",
    "next_step": "proceed_to_kyc",
    "allowed_actions": ["edit", "proceed", "cancel"]
  },
  "session_expires_at": "2024-01-15T12:00:00Z"
}
```

### 2. Proceed to KYC
```http
POST /api/v1/quotes/{quote_id}/proceed-to-kyc
Content-Type: application/json

{
  "agreed_to_premium": true,
  "contact_preference": "EMAIL"
}

Response 200:
{
  "quote_id": "quote_abc123",
  "status": "KYC_PENDING",
  "kyc": {
    "session_id": "kyc_xyz789",
    "redirect_url": "https://kyc.service.com/session/xyz789",
    "expires_at": "2024-01-15T13:00:00Z"
  },
  "workflow_state": {
    "current_step": "kyc_pending",
    "next_step": "complete_kyc",
    "allowed_actions": ["cancel"]
  }
}
```

### 3. Complete KYC
```http
POST /api/v1/kyc/{session_id}/submit
Content-Type: application/json

{
  "documents": [
    {
      "type": "AADHAAR",
      "number": "1234-5678-9012",
      "document_url": "s3://bucket/aadhaar.pdf"
    },
    {
      "type": "PAN",
      "number": "ABCDE1234F",
      "document_url": "s3://bucket/pan.pdf"
    }
  ]
}

Response 200:
{
  "kyc_status": "VERIFIED",
  "quote_id": "quote_abc123",
  "workflow_state": {
    "current_step": "kyc_completed",
    "next_step": "proceed_to_payment",
    "allowed_actions": ["proceed", "cancel"]
  }
}
```

### 4. Initiate Payment
```http
POST /api/v1/quotes/{quote_id}/initiate-payment
Content-Type: application/json

{
  "payment_method": "UPI",
  "auto_debit": false
}

Response 200:
{
  "payment_id": "pay_def456",
  "quote_id": "quote_abc123",
  "amount": 15000,
  "currency": "INR",
  "payment_url": "https://payment.gateway.com/pay/def456",
  "expires_at": "2024-01-15T12:30:00Z",
  "workflow_state": {
    "current_step": "payment_pending",
    "next_step": "complete_payment",
    "allowed_actions": ["cancel"]
  }
}
```

### 5. Confirm Payment (Webhook)
```http
POST /api/v1/webhooks/payment-gateway
Content-Type: application/json
X-Signature: sha256=...

{
  "payment_id": "pay_def456",
  "status": "SUCCESS",
  "transaction_id": "txn_789012",
  "amount": 15000,
  "timestamp": "2024-01-15T11:45:00Z"
}

Response 200:
{
  "acknowledged": true
}

Internal: Publishes PaymentCompleted event
```

### 6. Issue Policy (Triggered by PaymentCompleted event)
```http
POST /api/v1/policies (Internal, triggered by event)

Internal workflow:
1. Create policy record
2. Generate policy number
3. Activate policy
4. Publish PolicyIssued event
5. Trigger welcome email
```

### 7. Get Workflow Status
```http
GET /api/v1/quotes/{quote_id}/status

Response 200:
{
  "quote_id": "quote_abc123",
  "status": "PAYMENT_COMPLETED",
  "workflow_state": {
    "current_step": "policy_issuance_in_progress",
    "progress_percentage": 80,
    "estimated_completion": "2024-01-15T12:00:00Z",
    "history": [
      {
        "step": "quote_created",
        "timestamp": "2024-01-15T10:00:00Z",
        "status": "COMPLETED"
      },
      {
        "step": "kyc_completed",
        "timestamp": "2024-01-15T10:30:00Z",
        "status": "COMPLETED"
      },
      {
        "step": "payment_completed",
        "timestamp": "2024-01-15T11:45:00Z",
        "status": "COMPLETED"
      },
      {
        "step": "policy_issuance",
        "timestamp": "2024-01-15T11:46:00Z",
        "status": "IN_PROGRESS"
      }
    ]
  }
}
```

### 8. Cancel Workflow
```http
POST /api/v1/quotes/{quote_id}/cancel
Content-Type: application/json

{
  "reason": "USER_CANCELLED",
  "refund_if_paid": true
}

Response 200:
{
  "quote_id": "quote_abc123",
  "status": "CANCELLED",
  "refund": {
    "initiated": true,
    "refund_id": "ref_123",
    "estimated_days": 7
  }
}
```

## State Machine for Flow

```mermaid
stateDiagram-v2
    [*] --> DRAFT: Create Quote
    DRAFT --> KYC_PENDING: Proceed to KYC
    DRAFT --> CANCELLED: Cancel
    KYC_PENDING --> KYC_COMPLETED: KYC Verified
    KYC_PENDING --> CANCELLED: Cancel
    KYC_COMPLETED --> PAYMENT_PENDING: Initiate Payment
    KYC_COMPLETED --> CANCELLED: Cancel
    PAYMENT_PENDING --> PAYMENT_COMPLETED: Payment Success
    PAYMENT_PENDING --> PAYMENT_FAILED: Payment Failed
    PAYMENT_PENDING --> CANCELLED: Cancel
    PAYMENT_FAILED --> PAYMENT_PENDING: Retry Payment
    PAYMENT_COMPLETED --> POLICY_ISSUED: Auto Issue
    POLICY_ISSUED --> [*]
    CANCELLED --> [*]
```

## Events Published During Flow

### 1. QuoteCreated
```json
{
  "event_type": "quote.created",
  "data": {
    "quote_id": "quote_abc123",
    "customer_email": "john@example.com",
    "annual_premium": 15000
  }
}
```
**Consumers**: Analytics Service, Email Service (send quote email)

### 2. KYCCompleted
```json
{
  "event_type": "kyc.completed",
  "data": {
    "quote_id": "quote_abc123",
    "kyc_status": "VERIFIED",
    "customer_id": "cust_123"
  }
}
```
**Consumers**: Policy Service (update quote), Notification Service

### 3. PaymentCompleted
```json
{
  "event_type": "payment.completed",
  "data": {
    "quote_id": "quote_abc123",
    "payment_id": "pay_def456",
    "amount": 15000,
    "transaction_id": "txn_789012"
  }
}
```
**Consumers**: Policy Service (issue policy), Accounting Service

### 4. PolicyIssued
```json
{
  "event_type": "policy.issued",
  "data": {
    "policy_id": "pol_123",
    "policy_number": "POL-0000123456",
    "customer_id": "cust_123",
    "quote_id": "quote_abc123"
  }
}
```
**Consumers**: Email Service (welcome email), Document Service (generate PDF)

## Error Handling & Rollback

### Scenario: Payment Failed After Multiple Retries
```http
GET /api/v1/quotes/{quote_id}/status

Response 200:
{
  "status": "PAYMENT_FAILED",
  "workflow_state": {
    "current_step": "payment_failed",
    "allowed_actions": ["retry_payment", "change_payment_method", "cancel"],
    "failure_reason": "INSUFFICIENT_FUNDS",
    "retry_count": 3,
    "max_retries": 3
  }
}
```

### Scenario: Rollback After Policy Issuance Failure
```
1. Payment completed successfully
2. Policy issuance fails (e.g., underwriting rejection)
3. Compensation workflow triggered:
   - Refund payment
   - Update quote status to REJECTED
   - Send rejection email with reason
   - Publish PolicyIssuanceRejected event
```

### Rollback API
```http
POST /api/v1/internal/workflows/{workflow_id}/rollback
Content-Type: application/json

{
  "step_to_rollback_to": "kyc_completed",
  "reason": "UNDERWRITING_REJECTION",
  "actions": ["refund_payment", "notify_customer"]
}
```

## Session Management

### Save Progress
```http
POST /api/v1/quotes/{quote_id}/save-session
Content-Type: application/json

{
  "current_screen": "kyc_upload",
  "form_data": {
    "documents_uploaded": ["aadhaar", "pan"],
    "pending": ["signature"]
  }
}

Response 200:
{
  "session_saved": true,
  "resume_token": "resume_xyz",
  "expires_at": "2024-01-22T10:00:00Z"
}
```

### Resume Progress
```http
GET /api/v1/quotes/{quote_id}/resume?token=resume_xyz

Response 200:
{
  "quote_id": "quote_abc123",
  "resume_from_screen": "kyc_upload",
  "form_data": {...},
  "workflow_state": {
    "current_step": "kyc_pending",
    "next_actions": ["complete_kyc", "cancel"]
  }
}
```

## API Design Patterns for Flows

### 1. Workflow Initiation
```
POST /resource (creates resource and workflow)
Returns: resource_id, workflow_state
```

### 2. Step Progression
```
POST /resource/{id}/action (advances to next step)
Returns: updated workflow_state
```

### 3. Status Polling
```
GET /resource/{id}/status (get current state)
Returns: workflow_state with history
```

### 4. Webhook for Async Completion
```
POST /webhooks/external-service (receives async completion)
Triggers: Event publishing, state update
```

### 5. Cancellation/Rollback
```
POST /resource/{id}/cancel (cancel entire workflow)
POST /resource/{id}/rollback-step (rollback one step)
```

## Frontend Integration

### React Component Structure
```jsx
// Policy Purchase Flow
function PolicyPurchaseFlow() {
  const [quoteId, setQuoteId] = useState(null);
  const [currentStep, setCurrentStep] = useState('create_quote');
  const [workflowState, setWorkflowState] = useState(null);
  
  useEffect(() => {
    // Poll workflow status
    const interval = setInterval(async () => {
      const status = await fetchWorkflowStatus(quoteId);
      setWorkflowState(status.workflow_state);
      setCurrentStep(status.workflow_state.current_step);
    }, 5000);
    
    return () => clearInterval(interval);
  }, [quoteId]);
  
  const steps = {
    'create_quote': <QuoteForm onSubmit={handleQuoteSubmit} />,
    'kyc_pending': <KYCFlow quoteId={quoteId} />,
    'payment_pending': <PaymentFlow quoteId={quoteId} />,
    'policy_issued': <SuccessScreen quoteId={quoteId} />
  };
  
  return (
    <WorkflowContainer>
      <ProgressBar state={workflowState} />
      {steps[currentStep]}
      <AllowedActions actions={workflowState?.allowed_actions} />
    </WorkflowContainer>
  );
}
```

## Complete Flow Examples

### 1. Policy Purchase Journey
**Steps**: Quote → KYC → Payment → Issuance
**Duration**: 10-30 minutes
**Checkpoints**: After quote, after KYC
**Rollback**: Refund if issuance fails

### 2. Claim Submission Journey
**Steps**: Intimation → Document Upload → Investigation → Approval → Payment
**Duration**: Days to weeks
**Checkpoints**: After each step
**Rollback**: Reject claim, no disbursement

### 3. Policy Renewal Journey
**Steps**: Renewal Notice → Payment → Activation
**Duration**: Minutes
**Checkpoints**: After payment
**Rollback**: Lapse policy if payment fails

## Related Skills

- **insurance-api-designer**: Design individual endpoints used in flows
- **insurance-architect**: Overall system architecture for workflows
- **insurance-temporal**: Implement workflows as Temporal workflows
- **insurance-analyst**: Business rules for validation at each step

## Best Practices

1. **Idempotency**: All step-progression APIs must be idempotent
2. **State Persistence**: Save state after each step
3. **Timeouts**: Set expiration for each step
4. **Resumability**: Allow users to resume interrupted flows
5. **Status API**: Provide real-time status polling
6. **Events**: Publish events at every state transition
7. **Compensation**: Plan rollback logic upfront
8. **Validation**: Validate at each step, not just at end
9. **User Feedback**: Clear progress indicators and next steps
10. **Error Recovery**: Provide retry mechanisms for transient failures

## Example Usage

**Prompt**:
```
Use $insurance-api-flow-designer to map the complete claim submission 
journey from claim intimation → document upload → investigation → 
approval → payment disbursement. Include status polling APIs, 
checkpoint saving, and rollback mechanisms if claim is rejected.
```

**Output**:
- Complete sequence diagram
- API spec for each step
- State machine diagram
- Event schemas
- Error handling and rollback APIs
- Frontend integration guide
- Session management APIs
