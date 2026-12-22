# Sub-Agent Spawning Pattern

## Overview
This skill implements parallel sub-agent spawning patterns for scaling complex tasks across multiple independent AI agents with isolated contexts. Use this to achieve 10x+ performance improvements on large-scale batch operations, code migrations, and multi-file processing workflows.

## When to Use This Skill

**Trigger Phrases:**
- "Process [N] files in parallel"
- "Generate code for multiple services simultaneously"
- "Analyze these documents using parallel agents"
- "Use sub-agent spawning pattern"
- "Map-reduce across [files/services/domains]"
- "Batch process with isolated contexts"

**Use Cases:**
1. **Large-Scale Code Generation:** Generate microservices for 15+ insurance domains in parallel
2. **Batch Migrations:** Migrate 200+ files to new framework patterns
3. **Requirements Analysis:** Process 65 SRS documents simultaneously
4. **Schema Generation:** Create database schemas for multiple domains in parallel
5. **Multi-File Operations:** Any task involving 50+ independent files/entities

**DO NOT Use For:**
- Tasks with complex inter-dependencies between files
- Single file or small batch operations (<10 files)
- Real-time collaborative editing
- Highly iterative refinement workflows
- Tasks requiring sequential context awareness

## Core Pattern

### Problem
Large multi-file tasks exhaust context windows and take too long to process sequentially. A single agent working through 200 files at 5 minutes each takes 16.7 hours.

### Solution
Spawn multiple specialized sub-agents, each with:
- **Fresh context window** - No context pollution from other tasks
- **Isolated file set** - Only sees files explicitly assigned to it
- **Dedicated toolset** - Specific tools needed for its subtask
- **Parallel execution** - Works independently of other agents

**Result:** 10x speedup through parallelization (1.7 hours vs 16.7 hours)

## Implementation Guide

### Step 1: Task Decomposition

Claude analyzes the overall task and creates a decomposition plan:

```
When user requests parallel processing:
1. Identify all items to process (files, domains, services, etc.)
2. Categorize items by type/domain if applicable
3. Determine optimal batch size (default: 9-10 items per agent)
4. Calculate number of sub-agents needed
5. Create isolated context for each batch
```

**Example:**
```
User: "Process all 65 insurance SRS files and generate requirements"

Claude's Internal Plan:
- Total items: 65 SRS files
- Optimal batch size: 10 files per agent
- Number of batches: 7 (6 batches of 10 + 1 batch of 5)
- Sub-agent type: requirements-analyzer
- Skills needed: insurance-analyst, insurance-database-analyst
```

### Step 2: Virtual Sub-Agent Spawning

Since Claude cannot directly spawn other Claude instances, it simulates sub-agents through context management:

**Approach A: Sequential Simulation with Fresh Context**
```
For each batch:
  1. Clear previous batch context mentally
  2. Load only files for current batch
  3. Apply sub-agent persona and constraints
  4. Process batch completely
  5. Output structured results
  6. Move to next batch with fresh context
```

**Approach B: Structured Prompting**
```
Claude creates detailed prompts for each sub-agent that could be:
- Executed in new Claude conversations
- Run via Claude API in parallel
- Processed by Claude Code with isolated contexts
```

### Step 3: Sub-Agent Configuration

For each sub-agent type, define:

**Requirements Analyzer Sub-Agent:**
```yaml
role: Extract business rules from single SRS document
context: Only the assigned SRS file(s)
tasks:
  - Parse document structure
  - Extract entities and relationships
  - Identify business rules and validations
  - Document workflow requirements
output: Structured JSON with requirements
skills: [insurance-analyst, insurance-database-analyst]
```

**Code Generator Sub-Agent:**
```yaml
role: Generate Go microservice for single domain
context: Requirements doc, API spec, schema for ONE domain
tasks:
  - Generate handlers, repositories, domain models
  - Create Temporal workflows
  - Generate DTOs and mappers
  - Add comprehensive tests
output: Complete service directory structure
skills: [insurance-framework-codegen, insurance-temporal]
```

**Schema Designer Sub-Agent:**
```yaml
role: Create PostgreSQL schema for single domain
context: Domain requirements and entity definitions
tasks:
  - Design normalized tables
  - Create indexes and constraints
  - Add partitioning strategy if needed
  - Generate migration scripts
output: DDL files and migration scripts
skills: [insurance-database-analyst]
```

### Step 4: Batch Processing Workflow

```mermaid
graph TD
    A[User Request] --> B[Analyze & Plan]
    B --> C[Decompose into Batches]
    C --> D{Batch 1}
    C --> E{Batch 2}
    C --> F{Batch N}
    
    D --> G[Process with Fresh Context]
    E --> H[Process with Fresh Context]
    F --> I[Process with Fresh Context]
    
    G --> J[Collect Results]
    H --> J
    I --> J
    
    J --> K[Aggregate & Deduplicate]
    K --> L[Validate Consistency]
    L --> M[Final Integration]
```

### Step 5: Result Aggregation

After all sub-agents complete, Claude:
1. **Deduplicates** common entities across batches
2. **Validates consistency** of naming, types, references
3. **Resolves conflicts** when definitions differ
4. **Integrates** results into unified output
5. **Generates** cross-cutting artifacts (docker-compose, API gateway config)

## Workflow Patterns

### Pattern 1: Insurance SRS Parallel Processing

**Scenario:** 65 insurance SRS files → Requirements extraction

```
Step 1: Planning Phase
- List all SRS files
- Group by domain (policy_, claim_, agent_, accounting_)
- Create 7 batches of ~10 files each

Step 2: Parallel Processing (Simulated)
For each batch:
  - Load ONLY batch files into context
  - Apply insurance-analyst skill
  - Extract: entities, workflows, business rules, validations
  - Output: JSON requirements document
  - Clear context for next batch

Step 3: Aggregation Phase
- Merge all requirements JSONs
- Deduplicate common entities (e.g., Customer, Policy)
- Create unified domain model
- Generate ERD and documentation

Step 4: Integration
- Map entities to microservice boundaries
- Create traceability matrix
- Generate consolidated requirements spec
```

### Pattern 2: Microservice Code Generation

**Scenario:** Generate 15 insurance microservices in parallel

```
Step 1: Requirements Consolidation
- Load all domain requirements
- Identify service boundaries
- List: Policy, Claims, Agent, Accounting, Customer, etc.

Step 2: Per-Service Generation (15 sub-agents)
For each domain:
  - Load: requirements, API spec, database schema
  - Generate: handlers, repos, domain, DTOs, workflows
  - Create: unit tests, integration tests
  - Output: complete service directory

Step 3: Cross-Service Integration
- Generate API gateway configuration
- Create docker-compose with all services
- Build Kubernetes manifests
- Generate CI/CD pipeline
- Create integration test suite
```

### Pattern 3: Database Schema Migration

**Scenario:** Add audit_log to 20 microservice databases

```
Step 1: Schema Analysis (20 sub-agents)
For each service:
  - Analyze current schema
  - Design audit_log table for domain
  - Ensure consistent structure
  - Generate migration script

Step 2: Consistency Validation
- Compare all audit_log designs
- Standardize common fields
- Resolve conflicts in approach

Step 3: Migration Generation
- Create master migration script
- Generate rollback scripts
- Order migrations by dependencies
- Create validation queries
```

## Integration with Your Skills

### With insurance-planner
```
insurance-planner → Creates analysis strategy for 65 SRS files
                 ↓
sub-agent-spawning → Executes strategy in parallel batches
                 ↓
insurance-analyst → Applied by each sub-agent
                 ↓
Aggregated results → Consolidated by main agent
```

### With insurance-code-generator
```
Requirements Phase → Extract all requirements in parallel
                  ↓
Service Generation → Spawn sub-agent per microservice
                  ↓
insurance-framework-codegen → Used by each sub-agent
                  ↓
Integration Phase → Combine all services into platform
```

### With insurance-temporal
```
Workflow Design → Plan all Temporal workflows
              ↓
Parallel Generation → Spawn sub-agent per workflow
              ↓
insurance-temporal → Generate workflow, activities, sagas
              ↓
Integration Tests → Combine into workflow DAG
```

## Best Practices

### 1. Batch Size Guidelines
```
Optimal batch size: 9-10 items per sub-agent
Maximum concurrent: 10 sub-agents (in API implementation)
Items per agent: < 15 files (avoid context overflow)

Calculation:
- Small tasks (1-2 min each): 15-20 items per batch
- Medium tasks (5-10 min each): 9-10 items per batch  
- Large tasks (20+ min each): 5-7 items per batch
```

### 2. Independence Verification
Before batching, ensure tasks are truly independent:
```
✅ Each SRS file can be analyzed independently
✅ Each microservice can be generated without others
✅ Each schema can be designed in isolation
❌ Service A requires types from Service B
❌ Schema depends on another schema's tables
❌ Files have complex cross-references
```

### 3. Context Management
```
Main Agent Context:
- Overall task plan
- Batch assignments
- Cross-cutting requirements
- Integration specifications

Sub-Agent Context:
- ONLY assigned files/items
- Specific task instructions
- Relevant templates/patterns
- Output format specification
```

### 4. Error Handling
```
If sub-agent fails on batch:
1. Analyze failure reason
2. Adjust batch if too large
3. Retry with refined instructions
4. If persistent failure, process sequentially
5. Continue with other batches
```

### 5. Quality Validation
```
After aggregation:
1. Check for completeness (all items processed)
2. Validate consistency across batches
3. Verify cross-references are valid
4. Run integration tests
5. Generate quality report
```

## Example Prompts

### Prompt 1: Parallel SRS Analysis
```
I have 65 insurance SRS files in /mnt/user-data/uploads.
Use sub-agent spawning pattern to process them in parallel:

1. Create 7 batches of ~10 files each
2. For each batch, extract:
   - Business entities and relationships
   - Workflow definitions  
   - Business rules and validations
   - Integration requirements
3. Aggregate all results
4. Generate unified requirements document and ERD

Use insurance-analyst skill for each sub-agent.
```

### Prompt 2: Multi-Service Code Generation
```
Generate complete Go microservices for these domains in parallel:
- Policy, Claims, Agent, Accounting, Customer, Product,
  Underwriting, Billing, Payment, Commission

For each domain:
1. Spawn code-generator sub-agent
2. Generate: handlers, repos, domain models, DTOs, workflows
3. Create comprehensive tests
4. Use insurance-framework-codegen pattern

After all services generated:
- Create API gateway config
- Generate docker-compose.yml
- Build Kubernetes manifests
```

### Prompt 3: Schema Migration
```
Add audit logging to all 18 microservice databases using sub-agents:

1. For each service database:
   - Analyze current schema
   - Design audit_log table
   - Generate migration script
   - Create rollback script

2. Ensure consistent audit_log structure:
   - Same column names and types
   - Standard indexing strategy
   - Consistent partitioning approach

3. Generate master migration orchestration script
```

## Performance Metrics

### Speedup Examples
```
Sequential vs Parallel Processing:

Task: Process 200 Go files
Sequential: 200 × 5 min = 16.7 hours
Parallel (10 agents): (200 ÷ 10) × 5 min = 1.7 hours
Speedup: 10x

Task: Generate 15 microservices
Sequential: 15 × 30 min = 7.5 hours  
Parallel (15 agents): 30 min = 0.5 hours
Speedup: 15x

Task: Analyze 65 SRS documents
Sequential: 65 × 10 min = 10.8 hours
Parallel (7 batches): 7 × 10 min = 1.2 hours
Speedup: 9x
```

### Cost Considerations
```
API Implementation:
- Parallel calls: 10x concurrent API requests
- Total tokens: Similar to sequential (distributed across agents)
- Time saved: Justifies higher concurrency cost

Recommendation: Use parallel processing for tasks taking >2 hours sequentially
```

## Temporal Workflow Implementation

For production implementation with actual parallel execution:

```go
// Workflow coordinates parallel sub-agents
func ParallelSubAgentWorkflow(ctx workflow.Context, tasks []SubAgentTask) error {
    // Configure parallel execution
    ao := workflow.ActivityOptions{
        StartToCloseTimeout: 30 * time.Minute,
        RetryPolicy: &temporal.RetryPolicy{
            MaximumAttempts: 3,
        },
    }
    ctx = workflow.WithActivityOptions(ctx, ao)
    
    // Spawn all sub-agents in parallel
    futures := make([]workflow.Future, len(tasks))
    for i, task := range tasks {
        futures[i] = workflow.ExecuteActivity(ctx, ExecuteSubAgent, task)
    }
    
    // Wait for all completions
    results := make([]SubAgentResult, len(tasks))
    for i, future := range futures {
        future.Get(ctx, &results[i])
    }
    
    // Aggregate results
    return AggregateResults(ctx, results)
}

// Activity calls Claude API for each sub-agent
func ExecuteSubAgent(ctx context.Context, task SubAgentTask) (SubAgentResult, error) {
    // Call Claude API with isolated context
    response := callClaudeAPI(task)
    return parseSubAgentResponse(response)
}
```

## Summary

The sub-agent spawning pattern is essential for:
- **Scaling:** Process 10x more items in same time
- **Quality:** Fresh context prevents pollution
- **Organization:** Clear separation of concerns
- **Production:** Real parallel execution via APIs/workflows

**Key Success Factors:**
1. Properly independent, decomposable tasks
2. Optimal batch sizing (9-10 items per agent)
3. Clear context boundaries and isolation
4. Robust aggregation and validation
5. Integration with existing skill pipeline

This pattern transforms insurance development from sequential (weeks) to massively parallel (hours), enabling rapid processing of large SRS document sets and multi-service code generation.

## Appendix: Sub-Agent Personas

### Requirements Analyzer
```
You are a specialized insurance business analyst.
You will receive 1-10 SRS documents.
Extract from ONLY these documents:
- Business entities and attributes
- Workflows and state machines
- Business rules and validations
- Integration points and dependencies

Output strict JSON format.
Do not reference documents outside your assigned set.
```

### Code Generator
```
You are a specialized Go microservice generator.
You will receive requirements for ONE insurance domain.
Generate complete production code:
- Handlers following n-api-template
- Repositories with pgx optimization
- Domain models and DTOs
- Temporal workflows and activities

Generate ONLY for assigned domain.
Do not create cross-service dependencies.
```

### Schema Designer
```
You are a PostgreSQL database architect.
You will receive entity definitions for ONE domain.
Design optimized schema:
- Normalized tables with proper types
- Indexes and constraints
- Partitioning strategy if needed
- Migration and rollback scripts

Design ONLY for assigned domain.
Flag cross-domain foreign keys for later resolution.
```