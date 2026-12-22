# Specification-Driven Development Pattern

## Overview
This skill implements specification-driven development where structured, machine-readable specifications guide AI agent behavior and code generation. Transforms vague prompts into explicit, versioned specifications that serve as executable contracts between intent and implementation.

## When to Use This Skill

**Trigger Phrases:**
- "Create a spec for [feature/service]"
- "Generate from specification"
- "Spec-driven development"
- "Define the contract first"
- "Write specification before code"
- "Turn requirements into executable spec"

**Use Cases:**
1. **API Development:** OpenAPI/Swagger specs drive code generation
2. **Microservice Implementation:** Service specs define interfaces and behavior
3. **Database Schemas:** DDL specs guide migration generation
4. **Integration Testing:** Contract specs validate service interactions
5. **Documentation:** Specs become living documentation
6. **Team Alignment:** Specs serve as source of truth

**DO NOT Use For:**
- Quick prototypes or experiments
- Well-understood, simple CRUD operations
- One-off scripts or utilities
- Exploratory coding where requirements are unknown

## Core Pattern

### Problem
"Vibe coding" with prompts leads to:
- Ambiguous requirements
- Inconsistent implementations
- Difficulty tracking changes
- Hard to review before execution
- No single source of truth

### Solution
**Specification-First Workflow:**

```mermaid
graph LR
    A[Requirements] --> B[Write Specification]
    B --> C[Review & Approve Spec]
    C --> D[Generate Implementation]
    D --> E[Validate Against Spec]
    E --> F{Passes?}
    F -->|No| D
    F -->|Yes| G[Deploy]
    
    H[Spec Changes] --> C
```

**Process:**
1. Translate intent into structured specification
2. Review spec (easier than reviewing code)
3. Generate implementation from spec
4. Validate implementation matches spec
5. Spec becomes living documentation

**Result:** Repeatable, auditable, version-controlled development

## Specification Types

### 1. OpenAPI/Swagger (API Contracts)

```yaml
# specs/policy-service-api.yaml
openapi: 3.0.0
info:
  title: Policy Service API
  version: 2.0.0
  description: |
    Manages insurance policy lifecycle.
    Spec-driven implementation ensures API contract compliance.

servers:
  - url: https://api.insurance.com/v2
    description: Production
  - url: https://api-staging.insurance.com/v2
    description: Staging

paths:
  /policies:
    post:
      operationId: createPolicy
      summary: Create new insurance policy
      tags: [Policies]
      security:
        - BearerAuth: []
      requestBody:
        required: true
        content:
          application/json:
            schema:
              $ref: '#/components/schemas/CreatePolicyRequest'
      responses:
        '201':
          description: Policy created
          content:
            application/json:
              schema:
                $ref: '#/components/schemas/Policy'
        '400':
          $ref: '#/components/responses/BadRequest'
        '401':
          $ref: '#/components/responses/Unauthorized'

components:
  schemas:
    CreatePolicyRequest:
      type: object
      required:
        - product_id
        - effective_date
        - customer_id
      properties:
        product_id:
          type: string
          format: uuid
          description: Insurance product identifier
        effective_date:
          type: string
          format: date
          description: Policy start date
        customer_id:
          type: string
          format: uuid
        coverage_amount:
          type: number
          minimum: 1000
          maximum: 10000000
        
    Policy:
      type: object
      properties:
        id:
          type: string
          format: uuid
        policy_number:
          type: string
          pattern: '^POL-[0-9]{4}-[0-9]{6}$'
        status:
          type: string
          enum: [draft, active, suspended, cancelled]
        created_at:
          type: string
          format: date-time
```

### 2. Service Specification (Microservice Contract)

```yaml
# specs/policy-service-spec.yaml
service:
  name: policy-service
  version: 2.0.0
  description: Policy lifecycle management service
  
  runtime:
    language: go
    version: "1.23"
    framework: n-api-template
    
  dependencies:
    services:
      - name: customer-service
        version: "^1.5.0"
        endpoints: [/customers/:id]
      - name: billing-service
        version: "^2.0.0"
        endpoints: [/billing/invoices]
        
    databases:
      - name: policies_db
        type: postgresql
        version: "16"
        schema_file: specs/policy-schema.sql
        
    external:
      - name: payment-gateway
        type: rest
        spec: specs/payment-gateway-api.yaml

  architecture:
    pattern: clean-architecture
    layers:
      - handler    # HTTP/gRPC handlers
      - service    # Business logic
      - repository # Data access
      - domain     # Domain models
      
  workflows:
    orchestrator: temporal
    workflows:
      - name: PolicyIssuanceWorkflow
        spec_file: specs/workflows/policy-issuance.yaml
      - name: PolicyRenewalWorkflow
        spec_file: specs/workflows/policy-renewal.yaml
        
  events:
    publisher: kafka
    topics:
      - name: policy.created
        schema: specs/events/policy-created.avro
      - name: policy.updated
        schema: specs/events/policy-updated.avro

  api:
    type: rest
    spec_file: specs/policy-service-api.yaml
    
  deployment:
    platform: kubernetes
    replicas: 3
    resources:
      requests:
        memory: "512Mi"
        cpu: "500m"
      limits:
        memory: "1Gi"
        cpu: "1000m"
```

### 3. Temporal Workflow Specification

```yaml
# specs/workflows/policy-issuance.yaml
workflow:
  name: PolicyIssuanceWorkflow
  version: 1.0.0
  description: Orchestrates policy creation with validation and notifications
  
  input:
    type: object
    properties:
      policy_data:
        $ref: '../schemas/create-policy-request.json'
      
  steps:
    - id: validate_customer
      type: activity
      activity: ValidateCustomerActivity
      input:
        customer_id: ${workflow.input.policy_data.customer_id}
      timeout: 30s
      retry:
        max_attempts: 3
        backoff: exponential
        
    - id: calculate_premium
      type: activity
      activity: CalculatePremiumActivity
      input:
        product_id: ${workflow.input.policy_data.product_id}
        coverage: ${workflow.input.policy_data.coverage_amount}
      timeout: 60s
      
    - id: create_policy_record
      type: activity
      activity: CreatePolicyActivity
      input:
        policy_data: ${workflow.input.policy_data}
        premium: ${steps.calculate_premium.output.amount}
      timeout: 30s
      
    - id: generate_documents
      type: activity
      activity: GenerateDocumentsActivity
      input:
        policy_id: ${steps.create_policy_record.output.policy_id}
      timeout: 120s
      parallel: true
      
    - id: send_notifications
      type: activity
      activity: SendNotificationActivity
      input:
        policy_id: ${steps.create_policy_record.output.policy_id}
        customer_email: ${steps.validate_customer.output.email}
      timeout: 30s
      
  error_handling:
    - on: CustomerValidationError
      action: return_error
      
    - on: PremiumCalculationError
      action: retry_with_fallback
      fallback:
        activity: ManualPremiumReviewActivity
        
    - on: any
      action: compensate
      compensation_steps:
        - DeletePolicyActivity
        - RefundPaymentActivity
        - NotifyFailureActivity
        
  signals:
    - name: CancelIssuance
      handler: handleCancellation
      
  queries:
    - name: GetIssuanceStatus
      handler: getStatus
      
  output:
    type: object
    properties:
      policy_id:
        type: string
      policy_number:
        type: string
      status:
        type: string
```

### 4. Database Specification (DDL)

```sql
-- specs/policy-schema.sql
-- Specification-driven database schema
-- Version: 2.0.0

-- Policies table with partitioning strategy
CREATE TABLE IF NOT EXISTS policies (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    policy_number VARCHAR(50) UNIQUE NOT NULL,
    customer_id UUID NOT NULL REFERENCES customers(id),
    product_id UUID NOT NULL REFERENCES products(id),
    
    -- Policy details
    status VARCHAR(20) NOT NULL CHECK (status IN ('draft', 'active', 'suspended', 'cancelled')),
    effective_date DATE NOT NULL,
    expiration_date DATE NOT NULL,
    coverage_amount DECIMAL(15,2) NOT NULL CHECK (coverage_amount >= 1000),
    premium_amount DECIMAL(15,2) NOT NULL,
    
    -- Audit fields
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    created_by UUID NOT NULL,
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_by UUID NOT NULL,
    version INTEGER NOT NULL DEFAULT 1,
    
    -- Soft delete
    deleted_at TIMESTAMPTZ,
    
    CONSTRAINT valid_dates CHECK (expiration_date > effective_date)
) PARTITION BY RANGE (created_at);

-- Indexes as per specification
CREATE INDEX idx_policies_customer ON policies(customer_id) WHERE deleted_at IS NULL;
CREATE INDEX idx_policies_status ON policies(status) WHERE deleted_at IS NULL;
CREATE INDEX idx_policies_effective ON policies(effective_date) WHERE deleted_at IS NULL;
CREATE INDEX idx_policies_number ON policies(policy_number);

-- Partition tables (monthly)
CREATE TABLE policies_2024_01 PARTITION OF policies
    FOR VALUES FROM ('2024-01-01') TO ('2024-02-01');
CREATE TABLE policies_2024_02 PARTITION OF policies
    FOR VALUES FROM ('2024-02-01') TO ('2024-03-01');
-- ... additional partitions

-- Triggers
CREATE TRIGGER update_policies_timestamp
    BEFORE UPDATE ON policies
    FOR EACH ROW
    EXECUTE FUNCTION update_updated_at_column();

-- Comments (specification documentation)
COMMENT ON TABLE policies IS 'Insurance policy master table. Partitioned by created_at for performance.';
COMMENT ON COLUMN policies.policy_number IS 'Unique policy number in format POL-YYYY-NNNNNN';
COMMENT ON COLUMN policies.coverage_amount IS 'Maximum coverage amount in USD';
```

### 5. Integration Test Specification

```yaml
# specs/integration-tests/policy-creation-flow.yaml
test_suite:
  name: Policy Creation Flow
  description: Integration tests for complete policy creation workflow
  
  setup:
    services:
      - policy-service
      - customer-service
      - billing-service
    databases:
      - policies_db
      - customers_db
    fixtures:
      - fixtures/customers.yaml
      - fixtures/products.yaml
      
  tests:
    - name: successful_policy_creation
      description: Create policy with valid customer and product
      steps:
        - action: POST /policies
          payload:
            product_id: "prod-001"
            customer_id: "cust-001"
            effective_date: "2025-01-01"
            coverage_amount: 100000
          expect:
            status: 201
            body:
              policy_number: matches("^POL-[0-9]{4}-[0-9]{6}$")
              status: "active"
              coverage_amount: 100000
              
        - action: GET /policies/${response.id}
          expect:
            status: 200
            body:
              id: ${previous.id}
              status: "active"
              
        - action: verify_database
          table: policies
          where:
            id: ${response.id}
          expect:
            count: 1
            
        - action: verify_event_published
          topic: policy.created
          expect:
            event:
              policy_id: ${response.id}
              event_type: "PolicyCreated"
              
    - name: invalid_customer_rejection
      description: Reject policy creation for non-existent customer
      steps:
        - action: POST /policies
          payload:
            product_id: "prod-001"
            customer_id: "invalid-uuid"
            effective_date: "2025-01-01"
            coverage_amount: 100000
          expect:
            status: 400
            body:
              error_code: "INVALID_CUSTOMER"
```

## Implementation Guide

### Step 1: Intent to Specification

**User Intent:**
```
"I need a policy renewal service that checks if a policy is expiring soon, 
calculates the new premium, and sends a renewal offer to the customer."
```

**Specification Translation:**

```yaml
# specs/policy-renewal-service.yaml
service:
  name: policy-renewal-service
  version: 1.0.0
  
  workflows:
    - name: PolicyRenewalCheckWorkflow
      schedule: "0 2 * * *"  # Daily at 2 AM
      steps:
        - id: find_expiring_policies
          activity: FindExpiringPoliciesActivity
          input:
            days_before_expiration: 30
            
        - id: calculate_renewal_premium
          activity: CalculateRenewalPremiumActivity
          parallel: true
          for_each: ${steps.find_expiring_policies.output.policies}
          
        - id: generate_renewal_offer
          activity: GenerateRenewalOfferActivity
          for_each: ${steps.calculate_renewal_premium.output}
          
        - id: send_renewal_notification
          activity: SendRenewalNotificationActivity
          for_each: ${steps.generate_renewal_offer.output}
          
  api:
    endpoints:
      - path: /renewals/policy/{id}
        method: POST
        handler: InitiateRenewalHandler
        input_schema: schemas/renewal-request.json
        output_schema: schemas/renewal-response.json
```

### Step 2: Specification Review

Before implementation, review spec:

```
Reviewer Checklist:
✓ Are all dependencies identified?
✓ Are error cases handled?
✓ Is the schedule correct (2 AM daily)?
✓ Are retry policies defined?
✓ Is compensation logic included?
✓ Are SLAs/timeouts specified?
✓ Is monitoring/logging addressed?

Approved: Generate implementation ✓
```

### Step 3: Generate Implementation

```go
// Generated from spec: policy-renewal-service.yaml
package workflows

import (
    "go.temporal.io/sdk/workflow"
    "time"
)

// PolicyRenewalCheckWorkflow - Daily workflow to check for expiring policies
// Generated from: specs/policy-renewal-service.yaml
// Version: 1.0.0
func PolicyRenewalCheckWorkflow(ctx workflow.Context) error {
    logger := workflow.GetLogger(ctx)
    logger.Info("Starting policy renewal check workflow")
    
    // Step 1: Find expiring policies (from spec)
    ao := workflow.ActivityOptions{
        StartToCloseTimeout: 10 * time.Minute,
        RetryPolicy: &temporal.RetryPolicy{
            MaximumAttempts: 3,
        },
    }
    ctx = workflow.WithActivityOptions(ctx, ao)
    
    var expiringPolicies []Policy
    err := workflow.ExecuteActivity(ctx, 
        FindExpiringPoliciesActivity, 
        FindExpiringPoliciesInput{
            DaysBeforeExpiration: 30, // from spec
        },
    ).Get(ctx, &expiringPolicies)
    
    if err != nil {
        return fmt.Errorf("failed to find expiring policies: %w", err)
    }
    
    // Step 2: Calculate renewal premiums in parallel (from spec)
    futures := make([]workflow.Future, len(expiringPolicies))
    for i, policy := range expiringPolicies {
        futures[i] = workflow.ExecuteActivity(ctx,
            CalculateRenewalPremiumActivity,
            CalculateRenewalPremiumInput{
                PolicyID: policy.ID,
                CurrentPremium: policy.PremiumAmount,
            },
        )
    }
    
    // ... rest of implementation following spec
    
    return nil
}

// Activity implementations generated from spec
func FindExpiringPoliciesActivity(ctx context.Context, input FindExpiringPoliciesInput) ([]Policy, error) {
    // Implementation generated from spec constraints
}
```

### Step 4: Validate Against Spec

```bash
# Validate implementation matches spec
$ spec-validator validate \
    --spec specs/policy-renewal-service.yaml \
    --implementation cmd/policy-renewal-service

✓ All workflow steps implemented
✓ All activities present
✓ Timeouts match spec
✓ Retry policies match spec
✓ Input/output schemas match
✓ Error handling present
```

## Workflow Patterns

### Pattern 1: API-First Development

```yaml
# 1. Write OpenAPI spec first
# specs/claims-api.yaml
openapi: 3.0.0
...

# 2. Generate server code from spec
$ openapi-generator generate \
    -i specs/claims-api.yaml \
    -g go-server \
    -o generated/claims-service
    
# 3. Implement business logic
# handlers/claim_handler.go (implements generated interfaces)

# 4. Validate implementation
$ openapi-generator validate -i specs/claims-api.yaml
```

### Pattern 2: Schema-Driven Database Development

```sql
-- 1. Write DDL spec
-- specs/claims-schema.sql

-- 2. Generate migrations
$ migrate create -ext sql -dir migrations \
    -seq initial_claims_schema
    
-- 3. Apply migrations
$ migrate -path migrations -database postgresql://... up

-- 4. Generate Go models from schema
$ sqlc generate

-- 5. Validate schema matches spec
$ pg_prove --ext .sql specs/claims-schema.sql
```

### Pattern 3: Contract-Driven Integration

```yaml
# 1. Define service contract
# specs/service-contracts/billing-service.yaml

# 2. Generate client SDK
$ contract-gen client \
    --spec specs/service-contracts/billing-service.yaml \
    --output clients/billing

# 3. Generate server stubs
$ contract-gen server \
    --spec specs/service-contracts/billing-service.yaml \
    --output services/billing

# 4. Run contract tests
$ contract-test run \
    --provider billing-service \
    --consumer policy-service \
    --spec specs/service-contracts/billing-service.yaml
```

## Integration with Insurance Skills

### With insurance-api-designer
```
Business requirements → Generate OpenAPI spec → Validate spec
│
└→ Spec becomes source of truth for implementation
```

### With insurance-code-generator
```
OpenAPI/Service spec → Generate boilerplate code → Add business logic
│
└→ Spec ensures consistent structure across services
```

### With insurance-database-analyst
```
Entity definitions → Generate DDL spec → Create migrations
│
└→ Spec drives database evolution
```

## Best Practices

### 1. Specification Completeness

**Incomplete spec:**
```yaml
# Bad: Too vague
service:
  name: policy-service
  endpoints:
    - create policy
    - get policy
```

**Complete spec:**
```yaml
# Good: Explicit and complete
service:
  name: policy-service
  version: 1.0.0
  
  api:
    type: rest
    base_path: /v1
    
  endpoints:
    - path: /policies
      method: POST
      operation_id: createPolicy
      request_schema: schemas/create-policy-request.json
      response_schema: schemas/policy.json
      success_code: 201
      error_codes: [400, 401, 500]
      timeout: 5s
      rate_limit: 100/min
```

### 2. Version Control Specifications

```bash
# Specs are code - version control them
git/
├── specs/
│   ├── v1/
│   │   ├── policy-api.yaml
│   │   └── policy-schema.sql
│   └── v2/
│       ├── policy-api.yaml  # Breaking changes
│       └── policy-schema.sql
├── migrations/
│   ├── v1_to_v2/
│   │   └── 001_add_multi_tenancy.sql
└── generated/  # Git-ignored, regenerated from specs
    └── code/
```

### 3. Specification Testing

```yaml
# specs/tests/policy-api-tests.yaml
specification_tests:
  - name: validate_openapi_spec
    spec: specs/policy-api.yaml
    validator: openapi-validator
    rules:
      - all_endpoints_have_examples
      - all_schemas_have_descriptions
      - all_errors_documented
      
  - name: validate_workflow_spec
    spec: specs/workflows/policy-issuance.yaml
    validator: temporal-spec-validator
    rules:
      - all_activities_have_timeouts
      - all_workflows_have_retry_policies
      - all_compensation_logic_defined
```

### 4. Specification Documentation

```yaml
# Embed documentation in specs
service:
  name: policy-service
  version: 2.0.0
  
  documentation:
    description: |
      # Policy Service
      
      Manages insurance policy lifecycle from creation to renewal.
      
      ## Key Features
      - Policy issuance with automated underwriting
      - Renewal processing with premium recalculation
      - Multi-tenant support with data isolation
      
      ## Dependencies
      - customer-service: Customer validation
      - billing-service: Premium calculation
      
      ## SLAs
      - Policy creation: < 5 seconds
      - Renewal processing: < 30 seconds
      
    architecture_decision_records:
      - file: docs/adr/001-temporal-for-workflows.md
      - file: docs/adr/002-postgresql-partitioning.md
```

## Example Prompts

### Prompt 1: API Specification Generation
```
Create an OpenAPI specification for our agent commission service:

Requirements:
- Agents can have multiple commission tiers
- Commissions calculated based on policy premiums
- Monthly commission statements
- Support for overrides and adjustments

Generate complete spec with:
- All CRUD endpoints
- Validation rules
- Error responses
- Request/response examples
```

### Prompt 2: Workflow Specification
```
Write a Temporal workflow specification for claim processing:

Steps:
1. Validate claim submission
2. Assign to adjuster
3. Request additional documents (if needed)
4. Approval workflow
5. Payment processing
6. Close claim

Include:
- Retry policies
- Timeouts
- Compensation logic
- Signal/query definitions
```

### Prompt 3: Integration Contract
```
Define a service contract between policy-service and billing-service:

Policy service needs:
- Calculate premium for coverage
- Generate invoice for policy
- Process payment
- Handle refunds

Create contract spec with:
- Request/response schemas
- Error handling
- Versioning strategy
- SLA requirements
```

## Benefits & Trade-offs

### Benefits

**Explicit Requirements:**
- Specs force clarity before implementation
- Ambiguity surfaced early
- Reviewable before code written

**Repeatability:**
- Same spec → same implementation
- No "vibe coding" variance
- Consistent across team

**Living Documentation:**
- Specs are always current
- Single source of truth
- Auto-generated docs

**Validation:**
- Implementation can be validated against spec
- Contract testing built-in
- Breaking changes detected

### Trade-offs

**Upfront Effort:**
- Writing specs takes time
- Learning spec formats
- Tooling setup required

**Rigidity:**
- Less flexible than free-form coding
- Changes require spec updates
- May slow experimentation

**Tool Dependency:**
- Requires spec validators
- Code generators needed
- Additional build complexity

## Summary

The specification-driven pattern is essential for:
- **Complex Systems:** Multi-service architectures with clear contracts
- **Team Coordination:** Specs as shared language
- **Quality Assurance:** Validation against specifications
- **Change Management:** Version-controlled contracts

**Key Success Factors:**
1. Complete, unambiguous specifications
2. Version control all specs
3. Automated validation
4. Keep specs updated with code
5. Use appropriate spec formats (OpenAPI, Avro, Protobuf)

**When to Use:**
- Building production systems
- Multi-team coordination
- Contract-first APIs
- Complex workflows requiring clarity

This pattern transforms insurance microservice development from "prompt and hope" to "specify and validate", ensuring implementations match requirements and services interoperate correctly.
