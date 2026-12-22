---
name: Insurance Planner
description: Strategic planning for analyzing large insurance projects with 65+ SRS files, creating chunk-based analysis workflows and progressive consolidation strategies
---

# Insurance Planner Skill

## Purpose
Create strategic analysis plans for large insurance projects with many SRS files (50+), organizing them into manageable chunks by category and designing progressive analysis-consolidation workflows.

## When to Use
- Projects with 50+ SRS files
- Need to organize analysis by functional categories
- Planning multi-phase requirements extraction
- Coordinating analysis across multiple modules
- Creating requirement traceability matrix strategies
- Planning microservice architecture from large requirements sets

## Key Capabilities

### 1. File Categorization
Organize SRS files by common prefixes and functional domains:
- **Policy Management**: policy_, Policy_, POL_
- **Claims Processing**: Claim_, claim_, CLM_
- **Agent Management**: Agent_, agent_, AGT_
- **Billing & Payments**: Portal_App_Billing_, Billing_, PAY_
- **Business Continuity**: BCP_, DR_
- **Customer Management**: Customer_, CUS_
- **Underwriting**: Underwriting_, UW_
- **Reporting**: Report_, RPT_

### 2. Chunk-Based Analysis Planning
Break large projects into manageable analysis chunks:
- Chunk size: 8-12 files per chunk
- Category-based grouping
- Dependency identification between chunks
- Priority ordering (core entities first)

### 3. Progressive Consolidation Strategy
Design multi-phase workflows:
- Phase 1: Extract requirements per chunk
- Phase 2: Consolidate within category
- Phase 3: Cross-category integration
- Phase 4: Global requirement traceability matrix

### 4. Microservice Boundary Planning
Plan service boundaries from file categories:
- Map file categories to potential microservices
- Identify shared entities and cross-service dependencies
- Plan event-driven integration points
- Design service ownership model

## Output Format

### Analysis Plan Document
```markdown
# Insurance Project Analysis Plan

## Project Overview
- Total SRS files: [number]
- Categories identified: [number]
- Estimated timeline: [duration]

## File Categorization

### Category: [Name]
**File Count**: [number]
**Files**:
1. [filename] - [brief description]
2. ...

**Key Entities**: [list]
**Business Rules Focus**: [areas]
**Dependencies**: [other categories]
**Priority**: High/Medium/Low

## Analysis Chunks

### Chunk [N]: [Category] - [Sub-group]
**Files** (8-12):
- [file1]
- [file2]
...

**Analysis Focus**:
- Entities to extract
- Business rules to document
- Workflows to diagram
- Integration points

**Expected Outputs**:
- Business requirements doc
- Entity definitions
- Workflow diagrams

**Duration Estimate**: [time]

## Progressive Workflow

### Phase 1: Chunk Analysis (Parallel)
Execute analysis on all chunks simultaneously:
- Use insurance-analyst for each chunk
- Extract business rules with IDs
- Document entities and workflows
- Create chunk-level requirements docs

### Phase 2: Category Consolidation
Merge requirements within each category:
- Consolidate business rules (remove duplicates)
- Merge entity definitions (resolve conflicts)
- Unified workflow diagrams
- Category-level requirements doc

### Phase 3: Cross-Category Integration
Identify cross-cutting concerns:
- Shared entities (Customer, Policy across categories)
- Cross-category workflows (Policy → Premium → Claim)
- Event-driven integration points
- Global business rules

### Phase 4: Requirement Traceability Matrix
Create RTM mapping:
- SRS files → Business rules → Microservices → APIs → DB tables
- Test scenario planning
- Validation coverage matrix

## Microservice Planning

### Proposed Services
Based on file categories, suggest microservice boundaries:

#### Service: [Name]
**Responsibility**: [domain]
**SRS Categories**: [list]
**Core Entities**: [list]
**Key Business Rules**: [IDs]
**Dependencies**: [other services]
**Events Published**: [list]
**Events Consumed**: [list]

## Execution Strategy

### Resource Allocation
- Analysts needed: [number]
- Parallel execution: [chunks]
- Sequential dependencies: [list]

### Timeline
| Phase | Duration | Parallel Tasks | Dependencies |
|-------|----------|----------------|--------------|
| Phase 1 | ... | Chunk 1-N | None |
| Phase 2 | ... | Category A-Z | Phase 1 |
| Phase 3 | ... | Integration | Phase 2 |
| Phase 4 | ... | RTM | Phase 3 |

### Risk Mitigation
- Chunk overlap: [strategy]
- Missing requirements: [approach]
- Conflicting rules: [resolution]
- Dependency blocking: [workaround]

## Quality Checkpoints
- [ ] All files categorized
- [ ] No files orphaned
- [ ] Dependencies documented
- [ ] Entity definitions complete
- [ ] Business rule IDs unique
- [ ] Workflow coverage 100%
- [ ] RTM completeness verified
```

## Analysis Workflow Patterns

### Pattern 1: Category-First
```
1. Group files by category
2. Analyze each category independently
3. Consolidate per category
4. Integrate across categories
```

**Best for**: Clear domain separation, minimal overlap

### Pattern 2: Entity-First
```
1. Identify core entities across all files
2. Extract all rules per entity
3. Build entity-centric requirements
4. Add workflows connecting entities
```

**Best for**: Shared entities, high cross-file dependencies

### Pattern 3: Workflow-First
```
1. Identify end-to-end business workflows
2. Trace workflows across files
3. Extract rules per workflow step
4. Consolidate entities from workflows
```

**Best for**: Process-heavy domains, complex state machines

## Chunk Sizing Guidelines

### Small Chunks (5-8 files)
- Tightly coupled files
- Single sub-domain
- Quick analysis cycles

### Medium Chunks (8-12 files)
- Balanced complexity
- Category-based grouping
- Standard approach

### Large Chunks (12-15 files)
- Loosely coupled files
- Cross-cutting concerns
- Experienced analysts

## Dependency Management

### Types of Dependencies
1. **Entity Dependencies**: File B references entities from File A
2. **Workflow Dependencies**: Process in File B follows File A
3. **Business Rule Dependencies**: Rule in File B builds on File A
4. **Data Dependencies**: File B needs data structures from File A

### Resolution Strategy
- **Critical Path**: Analyze dependent files in order
- **Parallel with Merge**: Analyze independently, resolve conflicts later
- **Iterative Refinement**: Multiple passes to resolve circular dependencies

## Integration with Other Skills

### After Planning (use insurance-analyst)
```
For each chunk in plan:
  Use $insurance-analyst to analyze chunk files
  Extract business rules, entities, workflows
  Create chunk-level requirements doc
```

### After Analysis (use insurance-architect)
```
Use $insurance-architect with:
  - All chunk requirements docs
  - Category consolidation docs
  - Cross-category integration analysis
  
Design microservice architecture
```

## Example Usage

**Prompt**:
```
Use $insurance-planner to create an analysis strategy for 65 SRS files 
organized in categories: policy_ (15 files), Claim_ (12 files), 
Agent_ (8 files), Portal_App_Billing_ (18 files), BCP_ (12 files).

Create chunks, prioritize analysis order, and design a progressive 
consolidation workflow.
```

**Output**:
- 8-10 analysis chunks
- Category-based grouping
- Dependency graph
- 4-phase progressive workflow
- Timeline estimate
- Microservice boundary suggestions

## Best Practices

1. **Balance Chunk Size**: Not too small (overhead), not too large (complexity)
2. **Identify Dependencies Early**: Critical path analysis upfront
3. **Plan for Conflicts**: Business rule ID conflicts, entity definition mismatches
4. **Parallel Where Possible**: Maximize concurrent analysis
5. **Document Assumptions**: Categories, priorities, service boundaries
6. **Plan Validation**: How to verify completeness and correctness
7. **Build Traceability**: SRS → Requirements → Architecture from start

## Common Pitfalls

- **Over-chunking**: Too many small chunks, excessive overhead
- **Under-chunking**: Chunks too large, analysis paralysis
- **Ignoring Dependencies**: Parallel analysis of dependent files leads to rework
- **No Consolidation Plan**: Chunk outputs never integrated
- **Missing RTM**: Can't trace requirements to implementation

## Related Skills

- **insurance-analyst**: Execute chunk analysis
- **insurance-architect**: Design architecture from consolidated requirements
- **insurance-api-designer**: API design across microservices
- **insurance-temporal**: Workflow orchestration planning

## Notes

- Planning is crucial for projects with 50+ SRS files
- Good planning saves 30-40% analysis time
- RTM is essential for test coverage and validation
- Microservice boundaries should align with file categories where possible
