---
name: Insurance Analyst
description: Extract and document business requirements from insurance SRS files with domain expertise in policies, claims, riders, and premium calculations
---

# Insurance Analyst Skill

## Purpose
Extract and document business requirements from insurance System Requirements Specification (SRS) files, focusing on business rules, calculations, eligibility criteria, workflows, and data models specific to the insurance domain.

## When to Use
- Analyzing insurance SRS documents
- Extracting business rules (premium calculations, commission structures, eligibility)
- Identifying entities and data models
- Documenting validation rules
- Creating functional specifications
- Understanding policy lifecycles and claim workflows

## Key Capabilities

### 1. Business Rules Extraction
- Premium calculation formulas
- Commission structures and agent compensation
- Eligibility criteria (age, sum assured, policy types)
- Underwriting rules and approval criteria
- Grace period and lapse rules
- Surrender value calculations
- Maturity benefit calculations

### 2. Entity & Data Model Identification
- Core entities: Policy, Customer, Claim, Agent, Premium, Rider
- Attributes with data types and constraints
- Relationships between entities
- Cardinality (1:1, 1:N, M:N)
- Key fields and identifiers

### 3. Workflow Documentation
- State machines (Policy: Quote → Issued → Active → Lapsed → Surrendered)
- Process flows (Claim: Submitted → Verified → Approved → Paid)
- Approval hierarchies and authority matrices
- Time-based transitions and triggers
- Notification requirements

### 4. Validation Rules
- Field-level validations (format, range, required)
- Cross-field validations (age vs sum assured)
- Business rule validations (policy limits, exclusions)
- Temporal validations (effective dates, coverage periods)

### 5. Integration Points
- External system dependencies
- API requirements
- Data exchange formats
- Third-party services (payment gateways, KYC, medical examiners)

## Output Format

### Business Requirements Document
```markdown
# Business Requirements - [Module Name]

## Overview
Brief description of the module and its purpose

## Business Rules

### BR-[CATEGORY]-[NUMBER]: [Rule Name]
**Description**: Clear statement of the rule
**Formula**: Mathematical expression if applicable
**Conditions**: When this rule applies
**Example**: Concrete example with numbers
**Related Entities**: Affected data models

## Entities

### [Entity Name]
| Attribute | Type | Required | Constraints | Description |
|-----------|------|----------|-------------|-------------|
| id | UUID | Yes | PK | Unique identifier |
| ... | ... | ... | ... | ... |

## Workflows

### [Workflow Name]
```mermaid
stateDiagram-v2
    [state] --> [state]: [trigger]
```

**Triggers**: Events that cause transitions
**Validations**: Checks before transition
**Actions**: Side effects of transition

## Validation Rules

| Rule ID | Field | Validation | Error Message |
|---------|-------|------------|---------------|
| VR-001 | ... | ... | ... |

## Integration Requirements

| System | Purpose | Data Exchange | Frequency |
|--------|---------|---------------|-----------|
| ... | ... | ... | ... |
```

## Insurance Domain Knowledge

### Policy Management
- Policy types: Term, Endowment, Whole Life, ULIP, Health
- Policy states: Quote, Issued, Active, Lapsed, Surrendered, Matured
- Premium modes: Annual, Semi-annual, Quarterly, Monthly
- Riders: Accidental Death, Critical Illness, Waiver of Premium

### Claims Processing
- Claim types: Death, Maturity, Surrender, Partial Withdrawal
- Claim states: Intimated, Registered, Verified, Approved, Rejected, Paid
- Documentation requirements
- Investigation triggers

### Agent & Commission
- Agent hierarchy: Agent, Branch Manager, Zonal Manager
- Commission types: First Year, Renewal, Overriding
- Commission calculation basis: Premium, Sum Assured

### Premium Calculations
- Base premium calculation
- Rider premiums
- Tax calculations (GST, Service Tax)
- Discounts (loyalty, bulk, online)
- Loadings (occupational, medical)

## Example Usage

**Prompt**:
```
Use $insurance-analyst to analyze the Policy_Issuance_SRS.docx file 
and extract all business rules related to premium calculation, 
including base premium, rider premiums, and applicable taxes.
```

**Output**:
- Business rules catalog with IDs (BR-POL-001, BR-POL-002, etc.)
- Premium calculation formulas with examples
- Entity definitions (Policy, Premium, Rider)
- Validation rules table
- Workflow diagram for policy issuance

## Best Practices

1. **Structured IDs**: Use consistent naming (BR-POL-001, BR-CLM-001, VR-001)
2. **Concrete Examples**: Include numerical examples for calculations
3. **Traceability**: Link business rules to SRS section numbers
4. **Domain Terms**: Use insurance-specific terminology correctly
5. **Complete Context**: Include conditions, exceptions, edge cases
6. **Diagrams**: Use mermaid for state machines and sequence diagrams
7. **Tables**: Use markdown tables for structured data

## Related Skills

- **insurance-planner**: Strategic planning for large projects (65+ SRS files)
- **insurance-architect**: System architecture based on extracted requirements
- **insurance-api-designer**: API design from business rules
- **insurance-database-analyst**: Database schema from entity definitions

## Notes

- Focus on extracting "what" not "how" (business requirements, not technical implementation)
- Identify implicit requirements from insurance domain knowledge
- Flag ambiguities and missing information
- Suggest clarifications needed from business stakeholders
