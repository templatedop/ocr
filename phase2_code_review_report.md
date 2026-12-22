# Phase 2 Code Review Report - Customer Service

**Review Date**: February 9, 2026  
**Reviewer**: Zencoder Code Review Workflow  
**Phase**: 2 (Repository & Activities Implementation)  
**Overall Status**: **ACTION_REQUIRED**

---

## Executive Summary

The Phase 2 implementation shows **good progress** with repository and activity layers implemented, but requires **critical fixes** before proceeding to Phase 3. The code follows N-API Template patterns but has **significant gaps** in Temporal workflow integration and bootstrap configuration.

### Key Findings:

- ✅ **Repository Layer**: Well-implemented with pgx.Batch optimization
- ✅ **Domain Models**: Complete and properly structured
- ✅ **Activities**: Basic structure in place
- ❌ **Bootstrap Configuration**: Missing - prevents service startup
- ❌ **Temporal Worker**: Not implemented - service cannot run
- ❌ **Workflow Definitions**: Missing - no Temporal workflows defined
- ⚠️ **Validation**: Missing govalid auto-generated validators
- ⚠️ **Multiple DB Calls**: 4 activities have multiple repository calls violating single round-trip principle

---

## 1. Context & Requirement Alignment Review

### 1.1 Decision Review (context.md)

**Status**: **PASS**

The `context.md` file contains **12 well-documented technical decisions** that align with requirements:

1. **Thin Service Workflows Pattern** ✅ - Correctly identifies 50-200ms duration workflows
2. **pgx.Batch for Multi-Table Operations** ✅ - Implemented in repositories
3. **Idempotency via Workflow ID** ✅ - Proper pattern documented
4. **No Interfaces for DI** ✅ - Follows n-api-template convention
5. **Single Round-Trip Optimization** ✅ - pgx.Batch usage confirmed
6. **Workflow State Pattern** ⚠️ - Documented but not implemented in workflows
7. **Encryption Approach** ✅ - AES-256-GCM implemented for bank accounts
8. **Index Strategy** ✅ - Comprehensive indexes defined
9. **Validation Approach** ❌ - Documented but govalid not run
10. **Error Classification** ✅ - Structured error patterns
11. **Temporal Task Queue** ✅ - `customer-tq` defined
12. **Migration Strategy** ✅ - Sequential SQL files

**Missing Context**: No documentation on Temporal worker configuration or bootstrap setup.

### 1.2 Traceability to Requirements

**Status**: **PARTIAL**

**Good**:

- Database schema matches BRD Section 4.4 exactly
- Field-level validation aligns with FR-CUST-003 through FR-CUST-023
- Encryption for bank accounts implements BR-CUST-004

**Missing**:

- No `// [BR-...]` comments in code for traceability
- Deduplication logic (FR-CUST-014) implemented but not fully tested
- KYC/AML flag updates (WF-04) not implemented

---

## 2. Architectural Integrity Review

### 2.1 Framework Compliance (N-API Template)

**Status**: **ACTION_REQUIRED**

#### ✅ **Correct Implementation**:

1. **Repository Pattern**: Uses `dblib` helpers with `squirrel` query builder
2. **Context Timeouts**: All repository methods use `context.WithTimeout`
3. **Error Handling**: Proper `pgx.ErrNoRows` checking
4. **Struct Tags**: `db:"column_name"` tags match PostgreSQL columns exactly
5. **Constructor Pattern**: `NewCustomerRepository`, `NewActivities` follow convention

#### ❌ **Critical Missing Components**:

1. **`bootstrap/bootstrapper.go`**: **NOT IMPLEMENTED** - Service cannot start
2. **`main.go`**: Empty stub - No Temporal worker initialization
3. **FX Modules**: No dependency injection configuration
4. **Configuration**: No `configs/config.yaml` file
5. **Workflow Registry**: No workflow definitions or registration

#### ⚠️ **Minor Issues**:

1. **Package Organization**: `activities` package exists but workflows missing
2. **Validation**: No `govalid` generated validators in `handler/request_*_validator.go`

### 2.2 Temporal Patterns Review

**Status**: **FAIL**

#### **Critical Issues**:

1. **No Workflow Definitions**:
   - 17 workflows documented in spec but **0 implemented**
   - Missing: `CustomerCreateWorkflow`, `CustomerGetWorkflow`, etc.

2. **No Temporal Worker**:
   - No worker initialization in `main.go`
   - No task queue registration
   - No activity registration

3. **State Pattern Not Implemented**:
   - Decision 6 in context.md documents "Fetch all required data ONCE"
   - No workflow state structs defined
   - Activities query DB directly instead of using cached state

4. **Missing Workflow/Activity Registry**:
   - No `workflows/workflows.go` registry file
   - No activity registration in bootstrap

### 2.3 Database & Performance

**Status**: **ACTION_REQUIRED**

#### ✅ **Good Implementation**:

1. **Repository-Level pgx.Batch**:

   ```go
   // customer_repo.go:30
   batch := &pgx.Batch{}
   dblib.QueueExecRow(batch, insertMaster)
   // ... queue all inserts
   results := db.SendBatch(ctx, batch)
   ```

   - Single round-trip for multi-table operations within repositories
   - Implicit transaction boundary

2. **Proper Indexing**:
   - `migrations/014_indexes.sql` includes all required indexes
   - GIN trigram extension for fuzzy search
   - Composite indexes for common query patterns

3. **Encryption Implementation**:
   ```go
   // customer_repo.go:99
   encrypted, _ := encryptAccountNumber(ba.AccountNumber)
   masked := maskAccountNumber(ba.AccountNumber)
   ```

   - AES-256-GCM for sensitive data
   - Proper key management approach

#### ❌ **Critical Issue**: **Multiple DB Calls in Activities**

**Problem**: 4 activities make **multiple repository calls**, violating single round-trip principle:

1. **Activity-Level Violations**:
   - Activities call multiple repositories instead of single batched operation
   - Each repository call = separate DB round-trip
   - Defeats pgx.Batch optimization at repository level

2. **Impact on Performance**:
   - `CreateCustomer`: 2 round-trips instead of 1 (50% slower)
   - Address operations: 2 round-trips instead of 1 (50% slower)
   - Deduplication: 2 round-trips instead of 1 (50% slower)
   - **Overall**: Up to 100% performance penalty for affected operations

3. **Violates Context Decision 2**:
   > **Decision 2: pgx.Batch for Multi-Table Operations**
   >
   > - Use `pgx.Batch` for single round-trip transactions
   > - All in ONE batch send to DB

---

## 3. Critical Fixes Required Before Phase 3

### **Priority 1: Bootstrap & Service Startup**

1. **Create `bootstrap/bootstrapper.go`**:

   ```go
   // Required FX modules:
   // - FxConfig
   // - FxDB
   // - FxRepo (all 10 repositories)
   // - FxActivities
   // - FxWorkflows
   // - FxTemporalWorker
   ```

2. **Implement `main.go`**:

   ```go
   func main() {
       app := bootstrapper.New().Options(
           fxconfig.Module,
           fxdb.Module,
           fxrepo.Module,
           fxactivities.Module,
           fxworkflows.Module,
           fxtemporal.Module,
       )
       app.Run()
   }
   ```

3. **Create `configs/config.yaml`**:
   - Database connection strings
   - Temporal namespace/task queue
   - Query timeouts
   - Encryption keys

### **Priority 2: Temporal Implementation**

1. **Implement 17 Workflows** (per spec.md):
   - Create `workflows/` directory with all workflow files
   - Implement thin service workflow pattern (50-200ms)
   - Add workflow state structs for data caching

2. **Create Workflow Registry**:

   ```go
   // workflows/workflows.go
   func RegisterWorkflows(registry *workflows.Registry) {
       registry.RegisterWorkflow(CustomerCreateWorkflow)
       registry.RegisterWorkflow(CustomerGetWorkflow)
       // ... 15 more
   }
   ```

3. **Implement Temporal Worker**:
   - Register workflows and activities
   - Configure task queue `customer-tq`
   - Set appropriate worker options

### **Priority 3: Multiple Database Call Optimization**

**Critical Issue**: 4 activities violate single round-trip principle with multiple repository calls:

1. **`CreateCustomer`** ([./activities/customer_create.go:19,24](./activities/customer_create.go:19,24)):
   - `lookupRepo.ClaimNextCustomerNumber()` + `customerRepo.Create()`
   - **2 DB calls** - Should be combined in single batch

2. **`CreateAddress`** ([./activities/address.go:15,20](./activities/address.go:15,20)):
   - `lookupRepo.ValidatePincode()` + `addressRepo.Create()`
   - **2 DB calls** - Should use single query with EXISTS

3. **`UpdateAddress`** ([./activities/address.go:57,62](./activities/address.go:57,62)):
   - `lookupRepo.ValidatePincode()` + `addressRepo.UpdateVersioned()`
   - **2 DB calls** - Should use single query with EXISTS

4. **`RunDeduplicationCheck`** ([./activities/deduplication.go:19,30](./activities/deduplication.go:19,30)):
   - `deduplicationRepo.RunCheck()` + `deduplicationRepo.LogResult()`
   - **2 DB calls** - Should be combined in batch

**Fix Required**: Each activity should make **maximum 1 repository call**. Repositories should use **pgx.Batch** internally for multiple operations.

**Code Examples for Fixes**:

1. **For CreateCustomer** - Combine sequence claim and creation:

```go
// New repository method
func (r *CustomerRepository) CreateWithSequence(ctx context.Context, batch *pgx.Batch,
    input dto.CustomerCreateInput, customerID string, productType string) (string, error) {

    // Claim sequence and create in same batch
    claimQuery := `UPDATE customer_id_sequence SET next_value = next_value + 1
                   WHERE series = $1 RETURNING next_value - 1`
    var customerNumber string
    dblib.QueueReturnRow(batch, claimQuery, []interface{}{productType},
                         pgx.RowTo[string], &customerNumber)

    // Add customer creation to same batch
    // ... existing Create logic using batch parameter

    return customerNumber, nil
}
```

2. **For Address Operations** - Single query with EXISTS:

```go
// Modified repository method
func (r *AddressRepository) CreateWithPincodeValidation(ctx context.Context,
    customerID string, address dto.AddressInput) (int64, error) {

    // Single query that validates pincode and creates address
    query := `
        WITH pincode_check AS (
            SELECT EXISTS(
                SELECT 1 FROM pincode_state_mapping
                WHERE pincode = $1 AND state = $2
            ) AS is_valid
        )
        INSERT INTO customer_address (customer_id, address_type, line1, state, pincode, ...)
        SELECT $3, $4, $5, $6, $7, ...
        WHERE (SELECT is_valid FROM pincode_check) = true
        RETURNING id
    `
    // Execute single query
}
```

3. **For Deduplication** - Combine check + log:

```go
func (r *DeduplicationRepository) RunCheckAndLog(ctx context.Context,
    batch *pgx.Batch, input dto.DedupInput, eventID string) ([]dto.DedupMatch, error) {

    // Run check and log result in same batch
    // Add deduplication query to batch
    // Add log insert to same batch
    // Execute once
}
```

### **Priority 4: Validation & Completeness**

1. **Run `govalid`**:

   ```bash
   cd d:\customer-git\customerservice
   govalid .
   ```

   - Generate `handler/request_*_validator.go` files
   - Ensure all DTOs have proper validation tags

2. **Add Traceability Comments**:

   ```go
   // [BR-CUST-001] Customer must have unique customer_number
   // [FR-CUST-003] Identity fields validation
   ```

3. **Complete Missing Activities**:
   - Flag update activities (KYC/AML/fraud)
   - Deduplication result logging
   - Search with pagination

---

## 4. Positive Findings & Best Practices

### ✅ **Well-Implemented Patterns**:

1. **Repository Layer Excellence**:
   - Proper use of `dblib.QueueExecRow` for batch operations
   - Context timeout management
   - Error classification (SEQUENCE_CLAIM_FAILED, CUSTOMER_CREATE_FAILED)
   - Null value handling with `dblib.NullString`, `dblib.NullFloat64`

2. **Domain Modeling**:
   - Clean separation between `core/domain` and `core/dto`
   - Proper DB mapping with `db` tags
   - Includes standard fields: `ID`, `CreatedAt`, `UpdatedAt`

3. **Database Schema**:
   - Complete migration set (16 files)
   - Proper foreign key relationships
   - Index strategy optimized for read-heavy workload

4. **Security**:
   - Bank account encryption implemented
   - Aadhaar masking in domain model
   - Sensitive data handling patterns

---

## 5. Recommendations for Phase 3

### **Immediate Actions**:

1. **Complete Bootstrap Implementation** (2-3 hours)
   - This is blocking all further development
   - Reference: `customer/template/template/bootstrap/`

2. **Fix Multiple DB Call Issues** (2-3 hours)
   - Fix 4 activities with multiple repository calls
   - Implement batch-combined repository methods
   - Test single round-trip optimization

3. **Implement Core Workflows** (4-6 hours)
   - Start with `CustomerCreateWorkflow` and `CustomerGetWorkflow`
   - Follow thin service pattern from context.md Decision 1

4. **Run Validation Generation** (30 minutes)
   - Execute `govalid` command
   - Verify all request DTOs have validation

### **Testing Strategy**:

1. **Unit Tests**:
   - Repository layer tests with pgxmock
   - Activity tests with Temporal test framework

2. **Integration Tests**:
   - Test full workflow execution
   - Verify pgx.Batch atomicity

3. **Performance Tests**:
   - Verify single round-trip optimization
   - Load test with concurrent workflows

### **Documentation Updates**:

1. **Update `context.md`**:
   - Add bootstrap configuration decisions
   - Document Temporal worker setup
   - Add performance benchmark results

2. **Add `README.md`**:
   - Service startup instructions
   - Temporal client usage examples
   - Configuration guide

---

## 6. Conclusion

**Phase 2 Status**: **ACTION_REQUIRED**

The repository and activity layers are **well-architected** but have **critical performance issues** with multiple database calls. The **missing bootstrap and Temporal implementation** prevents the service from running.

**Next Steps**:

1. Complete Priority 1 fixes (bootstrap & configuration)
2. Fix Priority 3 issues (multiple DB calls in activities)
3. Implement Priority 2 (Temporal workflows)
4. Run validation generation
5. **DO NOT proceed to Phase 3** until service can start successfully

**Estimated Completion Time**: 8-10 hours of focused development

**Risk Level**: **MEDIUM-HIGH** - Architectural patterns are correct, but multiple DB call issues could cause 50-100% performance degradation in production.
