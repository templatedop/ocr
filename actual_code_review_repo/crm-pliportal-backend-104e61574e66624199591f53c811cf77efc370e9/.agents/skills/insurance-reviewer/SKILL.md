---
name: insurance-reviewer
description: Expert reviewer skill that validates and enhances insurance requirements for completeness. Use when reviewing outputs from insurance-analyst and insurance-architect to identify missing business rules, edge cases, workflow details, state transitions, and detailed conditional logic. Ensures all SRS details are captured including revival rules, suspense accounting, approval workflows, rejection handling, and complex state machines. Coordinates between analysis and architecture to produce complete, production-ready requirements.
---

# Insurance Reviewer Skill

Expert review and enhancement of insurance requirements to ensure completeness and accuracy.

## Purpose

This skill bridges the gap between initial analysis (insurance-analyst) and architecture (insurance-architect) by:

1. **Identifying Missing Details**: Find business rules that were overlooked
2. **Validating Completeness**: Ensure all SRS sections are covered
3. **Extracting Edge Cases**: Capture conditional logic, exceptions, and special cases
4. **Workflow Validation**: Ensure complete workflow patterns (indexer→dataentry→QC→approver)
5. **State Machine Completeness**: Validate all state transitions and their conditions
6. **Cross-Reference Checking**: Ensure consistency across related requirements

## When to Use This Skill

Use insurance-reviewer when:

✅ Requirements feel incomplete or missing details  
✅ Complex workflows (like revival, claim processing) need validation  
✅ Edge cases and exceptions need to be captured  
✅ State transitions have conditional logic  
✅ Multiple approval stages exist  
✅ Suspense accounting or complex calculations involved  
✅ After insurance-analyst but before final architecture  
✅ When SRS has more details than captured requirements  

## Review Process

### Step 1: Gap Analysis

Compare existing requirements against SRS to find:

**Missing Business Rules**:
- Conditional validations (e.g., "cannot exceed maturity date")
- Time-bound rules (e.g., "within 60 days")
- Sequential dependencies (e.g., "first installment before subsequent")
- Rejection/rollback logic
- Suspense/temporary account handling

**Missing Workflow Details**:
- Complete approval chain patterns
- Rejection handling at each stage
- Resubmission requirements
- State change triggers
- Notification points

**Missing Edge Cases**:
- What happens on timeout?
- What if partial payment?
- What if rejection at stage 3?
- What if duplicate submission?
- What during grace period?

### Step 2: Detail Extraction

For each gap identified, extract from SRS:

```markdown
## Missing Detail: Revival Installment Time Constraint

### Found in SRS
- **Document**: policy_revival_SRS.docx
- **Section**: 4.2.3 - Revival Payment Timeline
- **Page**: 23

### Original SRS Text
> "The first revival installment must be paid within 60 days from the 
> revival request date. Failure to pay within this period will result 
> in the policy being considered lapsed again. Subsequent installments 
> are due on the 1st of every month."

### Extracted Business Rules

#### BR-REV-015: First Revival Installment Deadline
- **Category**: Time Constraint
- **Priority**: High
- **Logic**: 
  ```
  revival_first_installment_due_date = revival_request_date + 60 days
  
  IF payment_date > revival_first_installment_due_date THEN
    policy_status = 'LAPSED'
    revival_status = 'FAILED'
    reason = 'First installment not paid within 60 days'
  END
  ```
- **Impact**: Policy reverts to LAPSED status
- **Error Code**: ERR-REV-015

#### BR-REV-016: Subsequent Revival Installment Due Date
- **Category**: Time Constraint
- **Priority**: High
- **Logic**:
  ```
  subsequent_installment_due_date = 1st of every month
  grace_period = 0 days (strict deadline)
  
  IF payment_date > subsequent_installment_due_date THEN
    policy_status = 'LAPSED'
    amount_to_suspense = paid_premiums + paid_installments
    revival_status = 'FAILED_INSTALLMENT'
  END
  ```
- **Impact**: Amounts moved to suspense, policy lapsed
- **Error Code**: ERR-REV-016

### Impact on Existing Requirements

**Affects**:
- BR-REV-001: Policy Revival Process (add time constraints)
- WF-REV-001: Revival Workflow (add timeout handling)
- BR-ACC-010: Suspense Accounting (link to failed revival)

**New Requirements Needed**:
- BR-REV-015: First installment deadline
- BR-REV-016: Subsequent installment deadline
- BR-ACC-015: Suspense calculation on revival failure
- BR-REV-017: Second revival with suspense adjustment

**State Machine Update Required**:
```
ACTIVE --[revival_request]--> REVIVAL_PENDING
REVIVAL_PENDING --[first_payment within 60d]--> REVIVAL_INSTALLMENT
REVIVAL_PENDING --[timeout 60d]--> LAPSED
REVIVAL_INSTALLMENT --[monthly_payment on 1st]--> REVIVAL_INSTALLMENT
REVIVAL_INSTALLMENT --[missed payment]--> LAPSED + SUSPENSE
REVIVAL_INSTALLMENT --[all paid]--> ACTIVE
```
```

### Step 3: Workflow Pattern Analysis

**Common Approval Pattern**: Indexer → Data Entry → QC → Approver

Extract complete workflow with rejection handling:

```markdown
## Workflow Pattern: Service Request Approval Chain

### Pattern Structure
This is a common approval pattern used across:
- Policy Revival (policy_revival_SRS.docx, Section 5.1)
- Claim Processing (claim_processing_SRS.docx, Section 3.2)
- Policy Surrender (policy_surrender_SRS.docx, Section 4.3)
- Loan Processing (policy_loan_SRS.docx, Section 2.4)

### Workflow Stages

#### Stage 1: Indexer
- **Role**: Initial request creation and categorization
- **Responsibilities**:
  - Create service request
  - Attach required documents
  - Assign category and priority
  - Submit to Data Entry queue
- **Can Reject**: No (creator)
- **Can Reject To**: N/A

#### Stage 2: Data Entry
- **Role**: Data verification and entry
- **Responsibilities**:
  - Verify document completeness
  - Enter data into system
  - Validate against business rules
  - Forward to QC queue
- **Can Reject**: Yes
- **Rejection Flow**:
  - Reject to Indexer with reason
  - Indexer must create NEW service request
  - Old service request marked as 'REJECTED_BY_DATAENTRY'
- **Business Rules**:
  - BR-WF-010: Data entry validation rules
  - BR-WF-011: Document completeness check

#### Stage 3: QC (Quality Check)
- **Role**: Quality verification
- **Responsibilities**:
  - Verify data accuracy
  - Cross-check calculations
  - Validate against policy terms
  - Forward to Approver queue
- **Can Reject**: Yes
- **Rejection Targets**:
  - Can reject to Data Entry (minor issues)
  - Can reject to Indexer (major issues, needs resubmission)
- **Rejection Flow**:
  - If reject to Data Entry: Data Entry can fix and resubmit to QC
  - If reject to Indexer: NEW service request required
- **Business Rules**:
  - BR-WF-020: QC validation criteria
  - BR-WF-021: Calculation verification

#### Stage 4: Approver
- **Role**: Final approval authority
- **Responsibilities**:
  - Review complete request
  - Apply final business rules
  - Approve or reject
  - Execute approved action
- **Can Reject**: Yes
- **Rejection Flow**:
  - Reject to QC (for rework)
  - Reject to Indexer (fundamental issues, NEW request required)
- **Business Rules**:
  - BR-WF-030: Approval authority limits
  - BR-WF-031: Final validation rules

### Rejection Handling Rules

#### BR-WF-050: Service Request Rejection by Data Entry
```
IF data_entry_rejects THEN
  old_service_request.status = 'REJECTED_BY_DATAENTRY'
  old_service_request.closed_date = current_timestamp
  old_service_request.rejection_reason = rejection_reason
  
  -- Indexer must create NEW request
  notification.send(indexer, "Service Request Rejected", rejection_reason)
  
  -- Old request becomes reference
  new_request_should_reference = old_service_request.id
END
```

#### BR-WF-051: Service Request Rejection by QC
```
IF qc_rejects THEN
  IF rejection_severity == 'MINOR' THEN
    service_request.status = 'RETURNED_TO_DATAENTRY'
    service_request.current_stage = 'DATA_ENTRY'
    -- Same request, goes back to stage 2
  ELSE IF rejection_severity == 'MAJOR' THEN
    service_request.status = 'REJECTED_BY_QC'
    service_request.closed_date = current_timestamp
    -- NEW request required from Indexer
  END
END
```

#### BR-WF-052: Service Request Rejection by Approver
```
IF approver_rejects THEN
  IF rejection_severity == 'REWORK' THEN
    service_request.status = 'RETURNED_TO_QC'
    service_request.current_stage = 'QC'
  ELSE IF rejection_severity == 'FUNDAMENTAL' THEN
    service_request.status = 'REJECTED_BY_APPROVER'
    service_request.closed_date = current_timestamp
    -- NEW request required from Indexer
  END
END
```

### State Machine for Service Request

```mermaid
stateDiagram-v2
    [*] --> INDEXED: Indexer creates
    INDEXED --> DATAENTRY: Submit
    DATAENTRY --> QC: Data Entry approves
    DATAENTRY --> REJECTED_DE: Data Entry rejects
    REJECTED_DE --> [*]: Create NEW request
    
    QC --> APPROVAL: QC approves
    QC --> DATAENTRY: QC rejects (minor)
    QC --> REJECTED_QC: QC rejects (major)
    REJECTED_QC --> [*]: Create NEW request
    
    APPROVAL --> APPROVED: Approver approves
    APPROVAL --> QC: Approver rejects (rework)
    APPROVAL --> REJECTED_APPR: Approver rejects (fundamental)
    REJECTED_APPR --> [*]: Create NEW request
    
    APPROVED --> [*]: Processed
```

### Audit Trail Requirements

Every rejection/approval must log:
```
audit_log {
  service_request_id: UUID
  timestamp: TIMESTAMP
  stage: ENUM['INDEXER','DATAENTRY','QC','APPROVAL']
  action: ENUM['APPROVE','REJECT','RETURN']
  performed_by: user_id
  reason: TEXT
  severity: ENUM['MINOR','MAJOR','FUNDAMENTAL'] (if rejection)
  next_stage: STAGE (if approved/returned)
  closure_flag: BOOLEAN (if rejected permanently)
}
```
```

### Step 4: Suspense Accounting Detail

```markdown
## Suspense Accounting for Failed Revival

### Found in SRS
- **Document**: policy_revival_SRS.docx
- **Section**: 6.3 - Suspense Account Handling
- **Page**: 35-37

### Business Context

When a revival attempt fails (due to missed installment payment), amounts already paid need to be handled:

#### BR-ACC-015: Suspense Account Creation on Revival Failure
```
-- When revival fails (missed installment payment)
IF revival_status == 'FAILED_INSTALLMENT' THEN
  suspense_amount = SUM(all_premiums_paid_during_revival) + 
                    SUM(all_installments_paid)
  
  CREATE suspense_account {
    policy_id: policy.id
    amount: suspense_amount
    reason: 'REVIVAL_FAILURE'
    created_date: current_timestamp
    status: 'ACTIVE'
  }
  
  policy.status = 'LAPSED'
  policy.suspense_balance = suspense_amount
END
```

#### BR-REV-020: Second Revival with Suspense Adjustment
```
-- When customer attempts revival again
IF policy.status == 'LAPSED' AND policy.suspense_balance > 0 THEN
  
  -- Calculate fresh revival amount
  base_revival_amount = calculate_revival_amount(policy)
  
  -- Adjust for suspense balance
  adjusted_revival_amount = base_revival_amount - policy.suspense_balance
  
  IF adjusted_revival_amount < 0 THEN
    adjusted_revival_amount = 0
    excess_amount = ABS(adjusted_revival_amount)
    -- Excess can be:
    -- Option 1: Refunded to customer
    -- Option 2: Applied to future premiums
    -- (Check SRS Section 6.3.5 for business decision)
  END
  
  -- Use suspense balance
  suspense_account.status = 'UTILIZED'
  suspense_account.utilized_amount = MIN(suspense_balance, base_revival_amount)
  suspense_account.utilized_date = current_timestamp
  
  revival_request.amount_due = adjusted_revival_amount
  revival_request.suspense_utilized = suspense_account.utilized_amount
END
```

#### BR-ACC-016: Suspense Account Expiry
```
-- Check SRS for expiry rules
IF suspense_account.created_date + suspense_validity_period < current_date THEN
  suspense_account.status = 'EXPIRED'
  suspense_account.expired_amount = suspense_account.amount
  
  -- Amount handling on expiry (check SRS Section 6.3.7)
  -- Option 1: Forfeit to company
  -- Option 2: Refund to customer
  -- Option 3: Transfer to unclaimed fund
END
```
```

## Review Checklist

Use this checklist when reviewing requirements:

### Business Rule Completeness

- [ ] All validation rules have error codes
- [ ] All calculations have formulas with examples
- [ ] All time constraints explicitly stated (days, hours)
- [ ] All monetary thresholds specified
- [ ] All percentage calculations include precision (2 decimals, etc.)
- [ ] All conditional logic has ELSE clauses
- [ ] All loops have termination conditions
- [ ] All date calculations specify business days vs calendar days

### Workflow Completeness

- [ ] All workflow stages identified
- [ ] All approval roles specified
- [ ] All rejection paths documented
- [ ] All timeout behaviors defined
- [ ] All notification points specified
- [ ] All state transitions have triggers
- [ ] All state transitions have conditions
- [ ] Rollback/compensation logic defined

### Edge Case Coverage

- [ ] Timeout handling at each stage
- [ ] Partial payment handling
- [ ] Duplicate request handling
- [ ] Concurrent modification handling
- [ ] Boundary value testing (min, max, exactly at limit)
- [ ] Null/empty value handling
- [ ] Data type overflow scenarios

### Integration Completeness

- [ ] All external service calls identified
- [ ] All retry policies specified
- [ ] All circuit breaker configs defined
- [ ] All fallback behaviors documented
- [ ] All compensation actions specified
- [ ] All transaction boundaries clear

### Accounting Completeness

- [ ] All money flow paths documented
- [ ] All suspense account scenarios covered
- [ ] All refund scenarios specified
- [ ] All reversal scenarios documented
- [ ] All reconciliation points identified

## Output Format

### Gap Analysis Report

```markdown
# Requirements Review - {ServiceName}

**Reviewed By**: insurance-reviewer skill  
**Review Date**: {date}  
**Documents Reviewed**: 
- {analyst_output}.md (from insurance-analyst)
- {architecture_output}.md (from insurance-architect)
- {srs_documents}

**Status**: {Complete | Gaps Found | Major Issues}

---

## Executive Summary

- Total Requirements Reviewed: {count}
- Gaps Identified: {count}
- Missing Business Rules: {count}
- Incomplete Workflows: {count}
- Missing Edge Cases: {count}
- Completeness Score: {percentage}%

---

## Critical Gaps

### Gap 1: {GapName}
**Severity**: {Critical | High | Medium | Low}  
**Category**: {Business Rule | Workflow | Edge Case | Integration}  
**Found in SRS**: {document}.docx, Section {section}, Page {page}

**What's Missing**:
{Clear description of what was not captured}

**Impact**:
{Impact of this gap on implementation}

**Recommendation**:
{Specific business rules or workflow steps to add}

**New Requirements Needed**:
- BR-{PREFIX}-{NNN}: {description}
- WF-{PREFIX}-{NNN}: {description}

---

### Gap 2: {GapName}
...

---

## Workflow Enhancements

### Enhancement 1: Complete Rejection Handling
**Current State**: Approval workflow documented but rejection not detailed  
**Missing**: Rejection flow from each stage, NEW request requirements  
**Source**: {srs}.docx, Section {section}

**Enhanced Workflow**:
{Complete workflow with all rejection paths}

---

## New Business Rules to Add

| Rule ID | Category | Description | Source | Priority |
|---------|----------|-------------|--------|----------|
| BR-{X}-{N} | {category} | {description} | {srs}, {sec} | High |
| BR-{X}-{N} | {category} | {description} | {srs}, {sec} | High |

---

## Edge Cases to Document

| Edge Case | Current Handling | Should Be | Source |
|-----------|-----------------|-----------|--------|
| {scenario} | {current/none} | {proper_handling} | {srs}, {sec} |

---

## Recommendations

### Immediate Actions (Critical)
1. Add missing business rules: BR-{X}-{N}, BR-{Y}-{M}
2. Complete workflow rejection paths
3. Document suspense accounting logic

### High Priority
1. Add edge case handling for timeouts
2. Specify all error codes
3. Document state machine completely

### Medium Priority
1. Add examples for complex calculations
2. Document integration retry policies
3. Add audit trail requirements

---

## Updated Requirements

### BR-{PREFIX}-015: {RuleName} (NEW)
{Complete business rule with all details}

### BR-{PREFIX}-016: {RuleName} (NEW)
{Complete business rule with all details}

### BR-{PREFIX}-001: {RuleName} (UPDATED)
**Changes**:
- Added: {what_was_added}
- Modified: {what_was_changed}
- Reason: {why_changed}

---

## Completeness Score by Category

| Category | Before Review | After Additions | Improvement |
|----------|--------------|----------------|-------------|
| Validation Rules | 85% | 98% | +13% |
| Workflow Rules | 60% | 95% | +35% |
| Edge Cases | 40% | 90% | +50% |
| Integration | 75% | 95% | +20% |
| **Overall** | **65%** | **94%** | **+29%** |
```

## Example Usage

### Example 1: Review Revival Requirements

**Prompt**:
```
Use $insurance-reviewer to review the policy revival requirements 
created by insurance-analyst and insurance-architect.

Check against policy_revival_SRS.docx for:
1. Revival installment payment timelines
2. Suspense account handling
3. Second revival with suspense adjustment
4. Approval workflow rejection handling

Identify all missing business rules and workflow details.
```

**Output**: Complete gap analysis with specific missing rules for revival installments, suspense accounting, and rejection flows.

### Example 2: Review Claim Workflow

**Prompt**:
```
Use $insurance-reviewer to validate the claim processing workflow.

Original SRS: claim_processing_SRS.docx
Current requirements: claims_service_requirements.md

Focus on:
- Indexer → Data Entry → QC → Approver pattern
- Rejection handling at each stage
- Timeout behaviors
- Document requirements at each stage
```

**Output**: Enhanced workflow with complete rejection paths, NEW request requirements, and stage-specific business rules.

### Example 3: Identify Missing Edge Cases

**Prompt**:
```
Use $insurance-reviewer to find missing edge cases in 
billing_service_requirements.md

SRS: billing_SRS.docx

Look for:
- Partial payment scenarios
- Payment reversal handling
- Duplicate payment detection
- Grace period expiry edge cases
```

**Output**: List of edge cases with specific handling rules extracted from SRS.

## Integration with Other Skills

**Workflow**:
```
1. insurance-analyst → Extract initial requirements from SRS
2. insurance-reviewer → Identify gaps and missing details ⭐
3. insurance-analyst → Re-extract missed sections (guided by reviewer)
4. insurance-architect → Design with complete requirements
5. insurance-reviewer → Final validation ⭐
6. Continue to implementation skills
```

## Key Principles

1. **Be Thorough**: Check every section of SRS against requirements
2. **Think Edge Cases**: What could go wrong? What if timeout? What if reject?
3. **Validate Workflows**: Every approval path needs reject path too
4. **Check Numbers**: All calculations need formulas, all validations need thresholds
5. **Question Assumptions**: If SRS says "within 60 days", requirements must say same
6. **Link Everything**: Every requirement traces to SRS section/page
7. **No Handwaving**: "Handle revival" → needs complete step-by-step logic

## Common Gaps to Watch For

### ❌ Vague Requirements
**Before**: "Policy can be revived"  
**After**: "Policy in LAPSED status can be revived within 2 years if: (1) first installment paid within 60 days, (2) subsequent installments paid by 1st of month, (3) medical examination passed if >2 year lapse"

### ❌ Missing Rejection Logic
**Before**: "Data Entry approves request"  
**After**: "Data Entry can (1) Approve → send to QC, (2) Reject → close request, Indexer creates NEW request with reason from rejection"

### ❌ Incomplete Calculations
**Before**: "Calculate revival premium"  
**After**: "revival_amount = (arrears × interest_rate × days_lapsed / 365) + penalty_charges - suspense_balance; round to 2 decimals"

### ❌ Missing State Transitions
**Before**: "Policy becomes active after revival"  
**After**: Complete state machine with all transition conditions

### ❌ No Suspense Logic
**Before**: "Handle failed revival"  
**After**: Complete suspense account creation, utilization, expiry rules

## Success Criteria

A complete requirement must have:

✅ Clear business rule ID  
✅ SRS source reference (doc, section, page)  
✅ Conditional logic with all branches  
✅ Error codes for validation failures  
✅ Formulas for calculations with precision  
✅ State transitions with trigger conditions  
✅ Rejection/timeout/compensation handling  
✅ Integration points with retry/fallback  
✅ Audit trail requirements  
✅ Examples for complex scenarios  

---

**This skill ensures nothing falls through the cracks between analysis and implementation.**
