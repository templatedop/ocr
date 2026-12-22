# Plan-Then-Execute Pattern

## Overview
This skill implements the plan-then-execute pattern where complex tasks are broken down into structured plans before execution begins. Creates explicit, reviewable plans that can be validated before committing resources, leading to 2-3x higher success rates on complex workflows.

## When to Use This Skill

**Trigger Phrases:**
- "Create a plan for [complex task]"
- "Plan before executing"
- "Break this down into steps first"
- "Let me review the plan before you start"
- "Use plan-then-execute pattern"
- "What's your strategy for [task]?"

**Use Cases:**
1. **Complex Microservice Development:** Plan architecture, dependencies, and implementation steps
2. **Multi-Service Migrations:** Create migration strategy before touching code
3. **Database Schema Changes:** Plan schema evolution, migrations, and rollbacks
4. **API Design:** Design complete API contracts before implementation
5. **System Integration:** Plan integration points and data flows
6. **Large Refactorings:** Map out changes across codebase before execution

**DO NOT Use For:**
- Simple, single-file changes
- Well-understood, repetitive tasks
- Rapid prototyping where iteration speed matters more than correctness
- Tasks where the plan is trivial (modern AI models can handle these one-shot)

## Core Pattern

### Problem
Direct execution without planning leads to:
- Missed dependencies and edge cases
- Incorrect architecture decisions
- Wasted effort on wrong approaches
- Higher failure rates on complex tasks
- Difficulty tracking progress

### Solution
**Two-Phase Workflow:**

**Phase 1: Planning**
- Analyze requirements thoroughly
- Identify dependencies and constraints
- Break down into concrete, sequenced steps
- Estimate complexity and risks
- Present plan for review/approval

**Phase 2: Execution**
- Follow the approved plan systematically
- Check off completed steps
- Flag deviations from plan
- Adjust plan if needed (with approval)
- Validate results against plan

**Result:** 2-3x higher success rates, better alignment, reduced rework

## Implementation Guide

### Step 1: Task Analysis

When the user requests a complex task, Claude immediately shifts to planning mode:

```
User: "Implement a policy renewal service that integrates with billing and notifications"

Claude's Planning Mode:
1. Understand scope and requirements
2. Identify all components and dependencies
3. Map out architecture decisions
4. Sequence implementation steps
5. Identify risks and unknowns
6. Present structured plan
```

### Step 2: Plan Generation

Claude creates a structured, reviewable plan:

**Plan Template:**
```markdown
# Implementation Plan: [Task Name]

## 1. Requirements Analysis
- Business requirements
- Technical constraints
- Integration points
- Success criteria

## 2. Architecture Decisions
- Service boundaries
- Data models
- API contracts
- Technology choices

## 3. Dependencies
- External services
- Database schemas
- Shared libraries
- Infrastructure

## 4. Implementation Sequence
### Phase 1: Foundation (2-4 hours)
- [ ] Step 1: Create domain models
- [ ] Step 2: Define repository interfaces
- [ ] Step 3: Setup database schema

### Phase 2: Core Logic (4-6 hours)
- [ ] Step 4: Implement business rules
- [ ] Step 5: Create Temporal workflows
- [ ] Step 6: Build service handlers

### Phase 3: Integration (3-4 hours)
- [ ] Step 7: Billing service integration
- [ ] Step 8: Notification system hookup
- [ ] Step 9: Event publishing

### Phase 4: Testing & Validation (2-3 hours)
- [ ] Step 10: Unit tests
- [ ] Step 11: Integration tests
- [ ] Step 12: End-to-end validation

## 5. Risks & Mitigation
- **Risk**: Billing API rate limits
  **Mitigation**: Implement retry with backoff
  
- **Risk**: Renewal timing edge cases
  **Mitigation**: Comprehensive date/time testing

## 6. Validation Criteria
- All tests pass
- API contracts validated
- Performance benchmarks met
- Code review approved

## 7. Estimated Timeline
Total: 11-17 hours
Critical path: Database → Core Logic → Integration
```

### Step 3: Plan Review & Approval

```
Claude: "Here's my implementation plan. Please review:
- Does this architecture make sense?
- Are there dependencies I'm missing?
- Should I adjust the sequencing?
- Any concerns about the approach?"

User options:
1. "Looks good, proceed" → Start execution
2. "Change X before starting" → Refine plan
3. "Let's discuss approach" → Collaborative refinement
```

### Step 4: Systematic Execution

Claude executes the approved plan methodically:

```
Claude: "Starting Phase 1: Foundation

✓ Step 1: Created domain models (policy.go, renewal.go)
✓ Step 2: Defined repository interfaces
→ Step 3: Creating database schema..."

[After each phase]
Claude: "Phase 1 complete. All steps validated.
Ready to proceed to Phase 2: Core Logic?
Or should we review what's been built so far?"
```

### Step 5: Plan Deviation Handling

```
When Claude encounters issues:

Claude: "Plan deviation detected at Step 7:
The billing API uses OAuth2, not API keys as assumed.

Updated plan:
- Add OAuth2 client library
- Implement token management
- Add refresh logic

This adds ~1 hour. Approve to continue?"
```

## Workflow Patterns

### Pattern 1: Insurance Microservice Development

**Scenario:** Build complete claims processing service

```markdown
# Plan: Claims Processing Service

## Phase 1: Domain Modeling (2 hours)
- [ ] Define Claim entity with all states
- [ ] Create ClaimItem for line items
- [ ] Design ClaimDocument for attachments
- [ ] Define ClaimHistory for audit trail
- [ ] Map claim state machine

## Phase 2: Database Design (2 hours)
- [ ] Create claims table with partitioning
- [ ] Add claim_items table with FK constraints
- [ ] Build claim_documents table with S3 refs
- [ ] Create claim_history audit table
- [ ] Add indexes for common queries
- [ ] Write migration scripts

## Phase 3: API Design (2 hours)
- [ ] Define OpenAPI/Swagger spec
- [ ] Create DTOs for all endpoints
- [ ] Design request/response structures
- [ ] Document validation rules
- [ ] Define error responses

## Phase 4: Temporal Workflows (4 hours)
- [ ] ClaimSubmissionWorkflow
  - Validation activity
  - Document upload activity
  - Notification activity
- [ ] ClaimApprovalWorkflow
  - Adjudication activity
  - Payment activity
  - Closure activity
- [ ] Retry policies and compensation
- [ ] Signals for state updates

## Phase 5: Service Implementation (6 hours)
- [ ] Handler layer with all endpoints
- [ ] Repository with pgx optimizations
- [ ] Business rule validation
- [ ] Document service integration
- [ ] Payment service integration
- [ ] Notification integration

## Phase 6: Testing (3 hours)
- [ ] Unit tests (80%+ coverage)
- [ ] Integration tests
- [ ] Workflow tests
- [ ] Load testing
- [ ] Security testing

Total: 19 hours
Critical Path: Domain → Database → Workflows → Implementation
```

**Execution Flow:**
```
1. User approves plan
2. Claude generates Phase 1 code
3. User reviews domain models
4. Claude proceeds to Phase 2 after approval
5. Each phase builds on previous
6. Continuous validation against plan
```

### Pattern 2: Database Migration Planning

**Scenario:** Add multi-tenancy to existing schema

```markdown
# Migration Plan: Add Multi-Tenancy

## 1. Impact Analysis
Tables affected: 27 tables
Indexes to rebuild: 15
Foreign keys to update: 42
Estimated downtime: 0 (online migration)

## 2. Migration Strategy
Approach: Dual-write pattern with feature flags
Timeline: 3 weeks (safe rollout)

### Week 1: Preparation
- [ ] Add tenant_id to all tables (nullable)
- [ ] Create tenant_mapping table
- [ ] Add tenant_id indexes (non-unique)
- [ ] Deploy dual-write code (flagged off)

### Week 2: Data Population
- [ ] Backfill tenant_id for existing data
- [ ] Validate data integrity
- [ ] Enable dual-write in staging
- [ ] Monitor for 48 hours

### Week 3: Cutover
- [ ] Enable dual-write in production
- [ ] Monitor for 72 hours
- [ ] Make tenant_id NOT NULL
- [ ] Add unique constraints
- [ ] Remove feature flag
- [ ] Drop old indexes

## 3. Rollback Plan
At each step, clear rollback procedures:
- Week 1: Drop columns (data loss acceptable)
- Week 2: Disable dual-write
- Week 3: Before NOT NULL: disable dual-write
- Week 3: After NOT NULL: complex rollback (avoid)

## 4. Validation
- [ ] All existing queries work
- [ ] No cross-tenant data leaks
- [ ] Performance benchmarks met
- [ ] Backup/restore tested
```

### Pattern 3: API Version Migration

**Scenario:** Migrate from API v1 to v2 across 12 microservices

```markdown
# Plan: API v1 → v2 Migration

## Phase 1: Design (1 week)
- [ ] Document v1 vs v2 differences
- [ ] Create migration guide
- [ ] Design backward compatibility layer
- [ ] Plan deprecation timeline

## Phase 2: Foundation (1 week)
- [ ] Create shared v2 types library
- [ ] Build v1→v2 adapter layer
- [ ] Setup feature flags
- [ ] Create monitoring dashboards

## Phase 3: Service Migration (6 weeks, 2 per week)
For each service:
- [ ] Week 1-2: Policy & Claims services
  - Implement v2 handlers alongside v1
  - Route based on Accept header
  - Deploy to staging
  - Gradual rollout in production
  
- [ ] Week 3-4: Agent & Customer services
  - Same pattern
  
- [ ] Week 5-6: Payment & Billing services
  - Same pattern

## Phase 4: Client Migration (4 weeks)
- [ ] Update internal clients
- [ ] Migrate external API consumers
- [ ] Monitor v1 usage drop
- [ ] Communicate deprecation

## Phase 5: Cleanup (2 weeks)
- [ ] Remove v1 endpoints
- [ ] Remove adapter code
- [ ] Update documentation
- [ ] Remove feature flags

Total: 14 weeks
Risk: Low (gradual rollout)
```

## Integration with Insurance Skills

### With insurance-analyst
```
Requirements gathering → Generate structured plan → Review with analyst skill
│
└→ Analyst validates business rules in plan before execution
```

### With insurance-architect
```
Complex system design → Create architecture plan → Validate with architect skill
│
└→ Architect reviews microservice boundaries, ensures patterns followed
```

### With insurance-code-generator
```
Service implementation plan → Break into phases → Generate code per phase
│
└→ Each phase uses code-generator with context from plan
```

### With insurance-temporal
```
Workflow design → Plan workflow orchestration → Implement activities
│
└→ Temporal patterns guide workflow decomposition in plan
```

## Best Practices

### 1. Plan Granularity

**Too Coarse:**
```
1. Design system
2. Implement it
3. Test it
```

**Too Fine:**
```
1. Open VS Code
2. Create file policy.go
3. Type "package domain"
4. Add import statements
...
```

**Just Right:**
```
1. Design domain models (entities, relationships, state machines)
2. Create database schema with migrations
3. Implement repository layer with pgx
4. Build service handlers
5. Add Temporal workflows
6. Write comprehensive tests
```

**Rule of Thumb:** Each step should be 15-60 minutes of work

### 2. Dependency Tracking

```go
type PlanStep struct {
    ID           string
    Description  string
    Dependencies []string  // IDs of steps that must complete first
    EstimatedTime time.Duration
    Status       StepStatus
    Output       string    // What this step produces
}

// Example
steps := []PlanStep{
    {
        ID: "step-1",
        Description: "Create domain models",
        Dependencies: []string{},
        EstimatedTime: 1 * time.Hour,
        Output: "policy.go, claim.go with complete types",
    },
    {
        ID: "step-2",
        Description: "Design database schema",
        Dependencies: []string{"step-1"},  // Needs domain models first
        EstimatedTime: 2 * time.Hour,
        Output: "DDL scripts, migration files",
    },
}
```

### 3. Risk Identification

Include in every plan:

```markdown
## Risks & Unknowns

### High Risk
- **Integration with legacy billing system**
  - Concern: API is undocumented
  - Mitigation: Allocate 2 hours for API discovery
  - Contingency: Build adapter layer if needed

### Medium Risk
- **Temporal workflow orchestration complexity**
  - Concern: Haven't used signals before
  - Mitigation: Review Temporal docs first
  - Contingency: Use simpler polling approach

### Unknowns
- Performance of pgx batch inserts at scale
  - Action: Benchmark early in Phase 2
  - Decision point: If <1000 inserts/sec, redesign
```

### 4. Validation Checkpoints

```markdown
## Validation Gates

### After Phase 1 (Domain Models)
- [ ] All entities map to business requirements
- [ ] State machines validated with business analyst
- [ ] No circular dependencies
- **Gate:** Must pass before Phase 2

### After Phase 2 (Database)
- [ ] Migrations run successfully
- [ ] All constraints enforced
- [ ] Indexes improve query performance
- **Gate:** Must pass before Phase 3

### After Phase 4 (Workflows)
- [ ] All workflow tests pass
- [ ] Retry logic validated
- [ ] Compensation flows work
- **Gate:** Must pass before Phase 5
```

### 5. Plan Evolution

```markdown
## Plan Version History

### v1.0 (Initial)
- Original timeline: 20 hours
- Phases: 6

### v1.1 (After OAuth discovery)
- Added OAuth2 implementation: +2 hours
- Total timeline: 22 hours
- Reason: Billing API authentication change

### v1.2 (After performance testing)
- Redesigned batch processing: +3 hours
- Total timeline: 25 hours
- Reason: pgx batch performance below threshold
```

## Example Prompts

### Prompt 1: Complex Service Implementation
```
I need to build a comprehensive policy underwriting service.

Use plan-then-execute pattern:
1. Analyze requirements from underwriting_SRS.md
2. Create detailed implementation plan including:
   - Domain modeling
   - Database design
   - Temporal workflow orchestration
   - Integration with rating engine
   - Risk assessment logic
3. Show me the plan before starting
4. After I approve, execute phase by phase
```

### Prompt 2: Database Migration
```
We need to add document version control to our claims system.

Create a migration plan that includes:
1. Schema changes (claims_documents table)
2. Migration strategy (zero-downtime)
3. Rollback procedures
4. Data backfill approach
5. Testing strategy

Don't start until I review and approve the plan.
```

### Prompt 3: Multi-Service Refactoring
```
Refactor our payment processing across 5 microservices to use Temporal workflows.

Plan this carefully:
1. Identify all current payment flows
2. Design new Temporal workflow structure
3. Plan migration strategy (service by service)
4. Include testing and rollback plans
5. Estimate timeline

Show me the complete plan with phases, dependencies, and risks.
```

## Benefits & Trade-offs

### Benefits

**Higher Success Rate:**
- 2-3x improvement on complex tasks (from Anthropic data)
- Catches issues before implementation
- Better architecture decisions

**Stakeholder Alignment:**
- Clear review point before execution
- Opportunity to course-correct early
- Transparent progress tracking

**Better Time Estimates:**
- Realistic timelines from structured breakdown
- Identifies unknowns upfront
- Accounts for dependencies

**Reduced Rework:**
- Validates approach before coding
- Clear acceptance criteria
- Fewer surprises during execution

### Trade-offs

**Upfront Time Investment:**
- Planning phase adds 10-20% to timeline
- May feel slower initially
- Requires discipline to not jump to code

**When NOT to Use:**
- Simple, repetitive tasks (overhead not worth it)
- With newer, more capable models (Sonnet 4.5 can handle more one-shot)
- Rapid prototyping (iteration speed matters more)
- Well-understood patterns (don't plan what you've done 100 times)

## Model Evolution Consideration

**Important:** The boundary of when to use planning mode changes with each model:

> "With older models (Opus 4.1), even medium tasks needed planning. With newer models (Sonnet 4.5), simpler tasks become one-shot and planning is reserved for genuinely complex workflows." 
> — Boris Cherny (Anthropic)

**Current Guidelines (as of Sonnet 4.5):**
- **One-shot:** Single file changes, CRUD endpoints, simple refactorings
- **Plan mode:** Multi-service changes, architecture decisions, complex workflows

## Temporal Workflow Implementation

For production systems, the plan-execute pattern maps naturally to Temporal:

```go
// Workflow representing the plan
func ExecutePlannedTaskWorkflow(ctx workflow.Context, plan TaskPlan) error {
    logger := workflow.GetLogger(ctx)
    
    // Phase 1: Validate plan
    if err := workflow.ExecuteActivity(ctx, ValidatePlan, plan).Get(ctx, nil); err != nil {
        return fmt.Errorf("plan validation failed: %w", err)
    }
    
    // Execute phases sequentially
    for _, phase := range plan.Phases {
        logger.Info("Starting phase", "phase", phase.Name)
        
        // Check if we should proceed
        var shouldContinue bool
        err := workflow.ExecuteActivity(ctx, CheckGate, phase.ValidationGate).Get(ctx, &shouldContinue)
        if err != nil || !shouldContinue {
            return fmt.Errorf("validation gate failed for phase %s", phase.Name)
        }
        
        // Execute steps in phase (can be parallel if no dependencies)
        for _, step := range phase.Steps {
            var result StepResult
            err := workflow.ExecuteActivity(ctx, ExecuteStep, step).Get(ctx, &result)
            if err != nil {
                // Handle step failure - might need to rollback
                return handleStepFailure(ctx, plan, phase, step, err)
            }
            
            // Validate step output
            if !result.MeetsAcceptanceCriteria {
                return fmt.Errorf("step %s failed validation", step.ID)
            }
        }
        
        logger.Info("Phase complete", "phase", phase.Name)
    }
    
    return nil
}

// Activities
func ValidatePlan(ctx context.Context, plan TaskPlan) error {
    // Validate dependencies, estimates, resources
    return nil
}

func ExecuteStep(ctx context.Context, step PlanStep) (StepResult, error) {
    // Actually do the work (generate code, run migrations, etc.)
    // This might call Claude API for code generation
    return StepResult{}, nil
}

func CheckGate(ctx context.Context, gate ValidationGate) (bool, error) {
    // Run validation checks
    // Might involve running tests, checking metrics, etc.
    return true, nil
}
```

## Summary

The plan-then-execute pattern is essential for:
- **Complex Tasks:** Multi-service implementations, architecture changes
- **High Stakes:** Production migrations, critical integrations
- **Team Alignment:** Ensuring everyone agrees on approach
- **Risk Reduction:** Catching issues before costly implementation

**Key Success Factors:**
1. Right level of granularity (15-60 min per step)
2. Clear dependencies and sequencing
3. Explicit validation gates
4. Risk identification and mitigation
5. Stakeholder review before execution

**When to Use:**
- Modern AI can handle more one-shot than before
- Reserve planning for genuinely complex workflows
- Use insurance-planner skill to determine if plan-then-execute is needed

This pattern transforms complex insurance microservice development from "hope and iterate" to "design and execute", reducing failure rates and ensuring architectural decisions are validated before implementation.
