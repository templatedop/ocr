---
name: insurance-code-generator
description: "Universal code generation for ALL insurance microservices (Claims, Policies, Agents, Accounting, Portals, Non-Financial Services, KYC, etc.) using Golang, Temporal, and PostgreSQL. Analyzes requirements, Swagger APIs, and database schemas to generate production-ready code with optimizations including pgx.Batch, Temporal workflows, and workflow state management."
version: 1.0.0
---

# Insurance Code Generator (Universal - All Modules)

Generates production-ready Golang code for **ANY insurance API endpoint** across **ALL business domains** by analyzing multiple sources and intelligently applying patterns from template.md.

## Supported Modules (ALL)

✅ **Claims** - Death, Maturity, Survival Benefit, Freelook
✅ **Policy Issuance** - New business, Endorsements, Renewals
✅ **Agent Management** - Commission, Hierarchy, Portal, Producer
✅ **Non-Financial Services** - Address change, Nomination, Name change
✅ **Accounting** - PLI/RPLI calculations, GL integration
✅ **Portals/Apps/Billing** - Customer portal, Mobile apps, Collections
✅ **BCP/KYC/IVRS** - KYC, Aadhaar, PAN, e-KYC
✅ **Any Other Module** - The patterns are universal

## When to Use

Use this skill for **ANY endpoint** in **ANY module** when you need to:
- Generate complete code from Swagger specification
- Implement Temporal workflows for long-running processes
- Apply database optimizations (pgx.Batch, workflow state)
- Ensure consistency across ALL microservices

**Trigger phrases** (examples from different modules):
- "Generate code for POST /claims/death/register" (Claims module)
- "Generate code for POST /policies/endorsement" (Policy module)
- "Generate code for POST /agents/commission/calculate" (Agent module)
- "Generate code for POST /services/address-change" (Non-Financial module)
- "Generate code for POST /accounting/pli-rpli/calculate" (Accounting module)

## Required Files

### 1. template.md (in project root)
Location: `/mnt/project/template.md`
Contains: All code patterns, database optimization, Temporal workflows, pgx.Batch patterns

### 2. Requirements File (user provides)
Example: `Phase3_Claims_Analysis.md`
Contains: Business rules (BR-*), Functional requirements (FR-*), Validation rules (VR-*), Workflows (WF-*)

### 3. Swagger/OpenAPI (user provides)  
Example: `claims_api_swagger_complete.yaml`
Contains: API endpoints, request/response schemas

### 4. Database DDL (user provides)
Example: `claims_database_schema.sql`
Contains: Table definitions, constraints, indexes

## Three-Phase Methodology

### Phase 1: Multi-Source Analysis

**CRITICAL**: Always analyze ALL sources before making decisions.

#### Step 1.1: Read Requirements
```
Extract from requirements file:
- Business Rules (BR-*) referenced in Swagger
- Functional Requirements (FR-*)
- Validation Rules (VR-*)
- Workflow Definitions (WF-*)
- SLA requirements
```

#### Step 1.2: Parse Swagger
```
Extract:
- HTTP method and path
- Request schema (fields, types, required)
- Response schema
- Related requirements (from **Related**: in description)
```

#### Step 1.3: Analyze DDL
```
Extract:
- Primary table and related tables
- Column names, types, constraints
- Indexes (especially partial indexes)
- Partitioning strategy
- Audit column patterns
```

### Phase 2: Pattern Decisions

**Reference template.md before making ANY decisions.**

#### Decision 1: Use Temporal Workflow?

Read: template.md Section 17

```
Evaluate:
├─ Process duration > 1 minute? → Use Temporal
├─ Multi-step with waits? → Use Temporal
├─ Human approvals needed? → Use Temporal
├─ Retry/compensation logic? → Use Temporal
└─ Simple CRUD (< 1 minute)? → Skip Temporal
```

#### Decision 2: Use Workflow State Optimization?

Read: template.md Section 18

```
IF using Temporal:
  IF multiple activities need same data:
    ✅ Use Workflow State
    - FetchInitialData (pgx.Batch)
    - Store in state
    - Activities use state (NO extra DB calls)
```

#### Decision 3: Use pgx.Batch?

Read: template.md Section 16

```
Count queries:
├─ 1 query? → No batch needed
└─ 2+ queries? → Use pgx.Batch
   - QueueReturnRow (single row)
   - QueueReturn (multiple rows)
   - QueueExecRow (no return)
```

#### Decision 4: Squirrel vs Raw SQL?

Read: template.md Section 15

```
Per query:
├─ Simple SELECT/INSERT/UPDATE? → Squirrel
├─ INSERT...SELECT? → Raw SQL
├─ UPDATE...FROM? → Raw SQL
├─ WITH (CTE)? → Raw SQL
└─ Dynamic filters? → Squirrel
```

### Phase 3: Code Generation

**Follow template.md patterns exactly. Never invent patterns.**

#### Files Generated

**Always**:
1. `core/domain/{resource}.go` - Domain models
2. `handler/request.go` - Request DTOs
3. `handler/response/{resource}.go` - Response DTOs
4. `repo/postgres/{resource}_repository.go` - Repository

**If Temporal**:
5. `handler/{resource}_handler.go` - Starts workflow
6. `workflows/{resource}_workflow.go` - Workflow with state
7. `workflows/activities/{resource}_activities.go` - Activities
8. `bootstrap/bootstrapper.go` - Registration

**If No Temporal**:
5. `handler/{resource}_handler.go` - Direct repository call
6. `bootstrap/bootstrapper.go` - Registration

## Code Generation Patterns

### Pattern 1: Workflow State Struct

**Reference**: template.md Section 18

```go
type {Resource}WorkflowState struct {
    // Workflow metadata
    {Resource}ID     string
    WorkflowStage    string
    
    // Cached data (fetched once, reused)
    PolicyData       *domain.Policy
    CustomerData     *domain.Customer
    
    // Calculated data
    CalculationResult *domain.Calculation
}
```

### Pattern 2: Initial Fetch with pgx.Batch

**Reference**: template.md Section 16

```go
func (a *{Resource}Activities) FetchInitialDataActivity(
    ctx context.Context,
    input {Resource}Input,
) (*InitialDataResult, error) {
    batch := &pgx.Batch{}

    // Use Squirrel for simple queries
    query1 := dblib.Psql.Select("*").From("table1").Where(sq.Eq{"id": input.ID})
    var data1 domain.Entity1
    dblib.QueueReturnRow(batch, query1, pgx.RowToStructByNameLax[domain.Entity1], &data1)

    query2 := dblib.Psql.Select("*").From("table2").Where(sq.Eq{"fk": input.ID})
    var data2 []domain.Entity2
    dblib.QueueReturn(batch, query2, pgx.RowToStructByNameLax[domain.Entity2])

    // Execute all in one round trip
    err := a.db.SendBatch(ctx, batch).Close()
    if err != nil {
        return nil, err
    }

    return &InitialDataResult{
        Data1: &data1,
        Data2: data2,
    }, nil
}
```

### Pattern 3: Activities Use State (No DB)

**Reference**: template.md Section 18

```go
func (a *{Resource}Activities) Calculate{Something}Activity(
    ctx context.Context,
    data *domain.PolicyData, // From workflow state
) (*domain.Calculation, error) {
    // ✅ NO database call - pure calculation
    result := &domain.Calculation{
        Amount: data.Field1 + data.Field2,
    }
    return result, nil
}
```

### Pattern 4: Handler Starting Workflow

**Reference**: template.md Section 17

```go
func (h *{Resource}Handler) {Operation}(c echo.Context) error {
    var req request.{Request}
    if err := c.Bind(&req); err != nil {
        return c.JSON(http.StatusBadRequest, map[string]string{"error": err.Error()})
    }

    workflowInput := workflows.{Resource}WorkflowInput{
        Field1: req.Field1,
    }

    workflowRun, err := h.temporalClient.ExecuteWorkflow(
        c.Request().Context(),
        client.StartWorkflowOptions{
            ID:        "{resource}-" + req.ID,
            TaskQueue: "{resource}-queue",
        },
        workflows.{Resource}Workflow,
        workflowInput,
    )
    if err != nil {
        return c.JSON(http.StatusInternalServerError, map[string]string{"error": err.Error()})
    }

    return c.JSON(http.StatusAccepted, map[string]string{
        "workflow_id": workflowRun.GetID(),
    })
}
```

## Example: Death Claim Registration (Claims Module)

### Analysis
```
Endpoint: POST /claims/death/register
Requirements: FR-CLM-DC-001, BR-CLM-DC-001 to BR-CLM-DC-004
Workflow: WF-CLM-DC-001 (7 steps, 21-day investigation, approvals)

Decisions:
✅ Temporal: Yes (21+ days, approvals needed)
✅ Workflow State: Yes (policy data in 4+ activities)
✅ pgx.Batch: Yes (4 queries in FetchInitialData)
✅ Squirrel+Raw SQL: Mixed

Optimization:
Without: 8 DB calls
With: 2 DB calls (75% reduction)
```

### Generated Files
1. `core/domain/claim.go`
2. `handler/request.go` (append RegisterDeathClaimRequest)
3. `handler/response/claim.go`
4. `handler/claim_handler.go`
5. `workflows/death_claim_workflow.go` (with state)
6. `workflows/activities/claim_activities.go` (5 activities)
7. `repo/postgres/claim_repository.go` (with pgx.Batch)
8. `bootstrap/bootstrapper.go` (update)

---

## Example: Policy Endorsement (Policy Module)

### Analysis
```
Endpoint: POST /policies/endorsement
Requirements: FR-POL-END-001, BR-POL-END-002
Workflow: Simple workflow (no long waits)

Decisions:
❌ Temporal: No (< 1 minute, no approvals)
✅ pgx.Batch: Yes (policy + riders + loans)
❌ Workflow State: No (not long-running)
✅ Squirrel: Yes (simple queries)

Optimization:
Without: 3 separate DB calls
With: 1 pgx.Batch call (67% reduction)
```

### Generated Files
1. `core/domain/endorsement.go`
2. `handler/request.go` (append EndorsementRequest)
3. `handler/response/endorsement.go`
4. `handler/policy_handler.go` (direct repo call)
5. `repo/postgres/policy_repository.go` (with pgx.Batch)
6. `bootstrap/bootstrapper.go` (update)

---

## Example: Agent Commission Calculation (Agent Module)

### Analysis
```
Endpoint: POST /agents/commission/calculate
Requirements: FR-AGT-COM-001, BR-AGT-COM-003
Database: Complex calculation with hierarchy

Decisions:
❌ Temporal: No (fast calculation)
✅ pgx.Batch: Yes (agent + hierarchy + policies)
✅ Raw SQL: Yes (recursive CTE for hierarchy, complex formulas)

Optimization:
Complex CTE for commission calculation
Recursive query for agent hierarchy
```

### Generated Files
1. `core/domain/commission.go`
2. `handler/agent_handler.go`
3. `repo/postgres/agent_repository.go` (with CTE)
4. `bootstrap/bootstrapper.go` (update)

---

## Example: Address Change (Non-Financial Services Module)

### Analysis
```
Endpoint: POST /services/address-change
Requirements: FR-NFR-ADDR-001, BR-NFR-ADDR-002
Workflow: Approval workflow if permanent address

Decisions:
✅ Temporal: Yes (approval needed for permanent address)
✅ Workflow State: Yes (policy + customer data reused)
✅ pgx.Batch: Yes (fetch policy + customer + communications)

Optimization:
Conditional workflow (temporary vs permanent)
State optimization for data reuse
```

### Generated Files
1. `core/domain/address_change.go`
2. `workflows/address_change_workflow.go`
3. `workflows/activities/address_change_activities.go`
4. `repo/postgres/nfr_repository.go`
5. `bootstrap/bootstrapper.go` (update)

## Quality Checklist

Before delivering code:

**Pattern Compliance**:
- [ ] Follows template.md patterns exactly
- [ ] Uses dblib library (not raw pgx)
- [ ] Squirrel for simple, Raw SQL for complex
- [ ] pgx.Batch used correctly
- [ ] Workflow state when appropriate

**Completeness**:
- [ ] All Swagger fields mapped
- [ ] All business rules implemented
- [ ] Validation rules included
- [ ] Audit columns populated

**Database**:
- [ ] Column names match DDL
- [ ] Data types correct
- [ ] Constraints respected
- [ ] Indexes utilized

**Temporal** (if applicable):
- [ ] Workflow state struct defined
- [ ] Initial fetch uses pgx.Batch
- [ ] Subsequent activities use state
- [ ] Signal/Query handlers included
- [ ] Retry policies configured

## Usage

### Example 1: Simple CRUD (Policy Module)
```
User: "Generate code for GET /policies/{id}"

Decision: No Temporal (simple retrieval)
Generated: Handler → Repository (direct)
Module: Policy Issuance
```

### Example 2: Complex Workflow (Claims Module)
```
User: "Generate code for POST /claims/death/register"

Decisions:
✅ Temporal (long-running)
✅ Workflow state (data reuse)
✅ pgx.Batch (4 queries)

Generated: 8 files with optimizations
Module: Claims Processing
```

### Example 3: Batch Processing (Accounting Module)
```
User: "Generate code for POST /accounting/gl-integration/batch"

Decisions:
✅ Temporal (batch processing with retries)
✅ Raw SQL (complex INSERT...SELECT for GL entries)
✅ pgx.Batch (bulk inserts)

Generated: Workflow + Activities for batch processing
Module: Accounting
```

### Example 4: Portal API (Portal/Billing Module)
```
User: "Generate code for POST /portal/customer/profile-update"

Decisions:
❌ No Temporal (quick update)
✅ pgx.Batch (update customer + preferences + history)
✅ Squirrel (simple queries)

Generated: Handler + Repository with batch updates
Module: Customer Portal
```

### Example 5: KYC Verification (BCP/KYC Module)
```
User: "Generate code for POST /kyc/aadhaar/verify"

Decisions:
✅ Temporal (external API call with retries)
❌ No Workflow State (single external call)
✅ Activity for Aadhaar API integration

Generated: Workflow + Activity for external verification
Module: KYC/BCP
```

### Example 6: Agent Onboarding (Agent Module)
```
User: "Generate code for POST /agents/onboard"

Decisions:
✅ Temporal (multi-step approval process)
✅ Workflow State (agent data in multiple validations)
✅ pgx.Batch (create agent + hierarchy + permissions)

Generated: Complete workflow with state optimization
Module: Agent Management
```

## Error Handling

**template.md not found**:
```
Solution: Verify template.md is in /mnt/project/ directory
```

**Missing business rules**:
```
Solution: Generate with available info, add TODO comments
```

**Swagger schema incomplete**:
```
Solution: Generate with available fields, warn user
```

## Decision Reference

### Temporal Workflow
| Indicator | Threshold | Use Temporal |
|-----------|-----------|--------------|
| Duration | > 1 minute | ✅ |
| Approvals | Any | ✅ |
| Waits | Any | ✅ |
| SLA | > 1 day | ✅ |

### Workflow State
| Indicator | Threshold | Use State |
|-----------|-----------|-----------|
| Data reuse | 2+ activities | ✅ |
| DB reduction | 30%+ | ✅ |

### pgx.Batch
| Indicator | Threshold | Use Batch |
|-----------|-----------|-----------|
| Queries | 2+ | ✅ |
| Transaction | Multiple ops | ✅ |

### SQL Type
| Query | Tool |
|-------|------|
| Simple SELECT/INSERT | Squirrel |
| INSERT...SELECT | Raw SQL |
| UPDATE...FROM | Raw SQL |
| WITH (CTE) | Raw SQL |

## Version

**Skill**: 1.0.0  
**Template.md**: Requires v1.0+ (Sections 15-18)  
**Tech**: Go 1.25, Temporal 1.25, PostgreSQL 16  
**Framework**: n-api-template

## Changelog

### v1.0.0 (2026-01-20)
- Multi-source analysis
- Pattern decision engine
- Code generation
- template.md integration
- Platform-agnostic

---

**Note**: Always read template.md sections before generating code. Never invent patterns not in template.md.
