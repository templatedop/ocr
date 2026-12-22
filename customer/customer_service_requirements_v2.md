# Customer Service — Business Requirements Document

**Project:** India Post PLI/RPLI Insurance Management System (IMS)
**Service:** customer-service
**Version:** 2.0
**Date:** February 2026
**Skills Used:** insurance-planner, insurance-analyst, insurance-architect, insurance-temporal

---

## 1. Executive Summary

**Purpose:** Customer Service is the core master data service that creates a unique customer identity (customer_id) and persists all customer metadata into the database. It is the single source of truth for "who is the customer" across the entire IMS platform.

**Nature:** Pure data intake service — receives structured data via Temporal workflows/activities, validates fields, inserts/updates/reads from PostgreSQL. Zero business orchestration. Zero public REST endpoints.

**Why It Exists:** Every other service in IMS (Policy, Claims, Accounting, Agent, Collections) needs to answer one question: "Does this customer exist, and what is their master data?" Customer Service answers that question. Without a customer_id, no policy can be issued, no claim can be processed, no premium can be collected.

**Key Example:** There is a business rule that a customer cannot exceed maximum aggregate sum assured across all policies. To enforce this, Customer Portfolio Service needs to know WHO the customer is (customer_id) and that the customer_id is immutable and reliable. Customer Service provides this foundation.

### 1.1 Scope

**IN SCOPE (this service):**

- Generate unique customer_id and customer_number
- Accept and persist customer identity fields
- Accept and persist customer profile data (address, contact, employment, bank account, payment instruments)
- Accept and persist customer roles (policyholder, nominee, life assured, etc.)
- Accept and persist additional info (marks of identification, female-specific fields, children policy fields)
- Field-level validation before insert (type, length, format, mandatory checks)
- Deduplication check (advisory, non-blocking)
- Read/search customer data
- Store KYC/AML/fraud status flags (flag values SET BY external services, not computed here)
- Store document references (masked Aadhaar, PAN, eIA ID — values VERIFIED BY external services, stored here)

**OUT OF SCOPE (separate microservices):**

| Concern                                                                                                                  | Owner                        | Why Separate                                                                                                   |
| ------------------------------------------------------------------------------------------------------------------------ | ---------------------------- | -------------------------------------------------------------------------------------------------------------- |
| Customer Onboarding workflows (channel routing, KYC orchestration, AML check sequencing, approval flow)                  | CO&M / Onboarding Service    | Orchestration logic that calls multiple services including this one. Different team, different change cadence. |
| Non-financial service requests (name change, address change, nominee update, contact update with maker-checker approval) | Customer Maintenance Service | Involves approval workflows, maker-checker, audit trails, reason capture. This is process, not data.           |
| KYC verification (Aadhaar auth, PAN verify, c-KYC lookup, e-KYC)                                                         | KYC Service                  | External API integration with UIDAI, NSDL, CKYC Registry. Customer Service only stores the resulting flag.     |
| AML/fraud screening                                                                                                      | AML Service                  | External blacklist checks against DoP AML repository, IRDAI. Customer Service only stores the resulting flag.  |
| Portfolio & eligibility (aggregate SA tracking, policy count, eligibility rules)                                         | Customer Portfolio Service   | Event-driven computed aggregates. Different write pattern, different scaling needs.                            |
| Notification (SMS, email, WhatsApp on customer events)                                                                   | Notification Service         | Cross-cutting concern. Customer Service provides contact data when asked.                                      |

### 1.2 Interaction Model — Temporal Workflow Architecture

```
┌─────────────────────────────────────────────────────────────────────────┐
│  CALLERS (any service that needs customer data)                          │
│                                                                         │
│  Onboarding WF   Policy WF   Claims WF   Maintenance WF  Portal BFF    │
└────────────────────────────┬────────────────────────────────────────────┘
                             │
                             │ Option A: client.ExecuteWorkflow()
                             │   → from any service with Temporal client
                             │
                             │ Option B: workflow.ExecuteChildWorkflow()
                             │   → from another Temporal workflow
                             │
                             │ Both target TaskQueue: "customer-tq"
                             ▼
┌─────────────────────────────────────────────────────────────────────────┐
│                    CUSTOMER SERVICE                                      │
│                                                                         │
│  ┌──────────────────────────────────────────────────────────────────┐   │
│  │  THIN SERVICE WORKFLOWS (execution containers)                   │   │
│  │                                                                  │   │
│  │  CustomerCreateWF ──→ [RunDeduplicationCheck] → [CreateCustomer] │   │
│  │  CustomerGetWF    ──→ [GetCustomerByID / GetCustomerByNumber]    │   │
│  │  CustomerSearchWF ──→ [SearchCustomers]                          │   │
│  │  CustomerUpdateIdentityWF ──→ [UpdateCustomerIdentity]           │   │
│  │  CustomerAddressWF ──→ [CreateAddress / UpdateAddress]           │   │
│  │  ...etc (17 workflows total)                                     │   │
│  └──────────────────────────────┬───────────────────────────────────┘   │
│                                 │                                       │
│                                 │ workflow.ExecuteActivity()             │
│                                 │ (local — same task queue)             │
│                                 ▼                                       │
│  ┌──────────────────────────────────────────────────────────────────┐   │
│  │  ACTIVITIES (34 total — actual DB operations)                    │   │
│  │                                                                  │   │
│  │  ┌─────────────┐  ┌──────────────┐  ┌───────────────┐          │   │
│  │  │  Activity Fn │→ │  Validation  │→ │  Repository   │          │   │
│  │  │              │  │  Layer       │  │  (pgx)        │          │   │
│  │  └─────────────┘  └──────────────┘  └───────┬───────┘          │   │
│  └─────────────────────────────────────────────┼────────────────────┘   │
│                                                │                        │
│                                       ┌────────▼────────┐              │
│                                       │  customer_db    │              │
│                                       │  (PostgreSQL)   │              │
│                                       └─────────────────┘              │
│                                                                         │
│  Task Queue:       customer-tq                                          │
│  Public API:       NONE (Temporal-only)                                 │
│  Workflows:        17 thin service workflows                            │
│  Activities:       34 data operations                                   │
│  Nature:           Pure data intake + read                              │
└─────────────────────────────────────────────────────────────────────────┘
```

**Key Principles:**

1. Workflows are thin execution containers — NOT business orchestration
2. Each workflow = one logical operation = one callable "API endpoint"
3. Workflow ID = idempotency key (e.g., `customer-create-{idempotency_key}`)
4. Activities do the real work: validate → DB insert/read → return
5. Callers invoke via `ExecuteWorkflow` or `ExecuteChildWorkflow`, NEVER direct activity calls

**Why workflows even for simple reads?**

- Consistent invocation pattern for all callers
- Workflow ID provides traceability in Temporal UI
- Future-proof: can add steps (caching, audit, metric emission) without changing callers
- Worker requires workflow registration to be a complete, runnable service

---

## 2. Functional Requirements

### FR-CUST-001: Generate Unique Customer ID

- **Priority:** High
- **Description:** Generate a globally unique customer_id (UUID v7) and a human-readable customer_number (sequence-based) when a new customer record is created. customer_number follows configurable series: PLI policies use series starting with "1", RPLI policies use series starting with "5".
- **Acceptance Criteria:**
  1. customer_id is UUID v7 (time-ordered for index performance)
  2. customer_number is unique, sequential, and formatted per product_type
  3. No two concurrent CreateCustomer calls produce the same customer_number
  4. Sequence generation is transactional (no gaps under normal operation)
- **Source:** FS_NB_002, FS_NB_021, FS_NB_063

### FR-CUST-002: Create Customer (Atomic Insert)

- **Priority:** High
- **Description:** Accept a complete customer data payload (identity + profile) and insert all records in a single database transaction. This is the primary write operation — one workflow call, which internally runs dedup check + atomic DB insert.
- **Acceptance Criteria:**
  1. Single workflow CustomerCreateWorkflow orchestrates: RunDeduplicationCheck activity → CreateCustomer activity
  2. CreateCustomer activity inserts: customer_master + customer_address + customer_contact + customer_employment (optional) + customer_bank_account + customer_additional_info (optional) in ONE DB transaction
  3. If any insert fails, entire transaction rolls back — no partial customer state
  4. Deduplication check runs BEFORE insert but is advisory (warnings returned, insert proceeds)
  5. Returns customer_id, customer_number, and dedup_warnings[]
  6. Idempotent via Workflow ID: `customer-create-{idempotency_key}`
- **Source:** FS_NB_001, FS_NB_003, FS_NB_004

### FR-CUST-003: Store Customer Identity Fields

- **Priority:** High
- **Description:** Persist the core identity fields that uniquely describe a person in the insurance context. These fields form the customer_master table.
- **Fields:**

| Field                    | Type         | Mandatory | Validation                                                   | Source    |
| ------------------------ | ------------ | --------- | ------------------------------------------------------------ | --------- |
| first_name               | VARCHAR(100) | Yes       | Min 1 char, alpha + spaces only                              | FS_NB_003 |
| middle_name              | VARCHAR(100) | No        | Alpha + spaces                                               | FS_NB_003 |
| last_name                | VARCHAR(100) | Yes       | Min 1 char, alpha + spaces only                              | FS_NB_003 |
| dob                      | DATE         | Yes       | Not future, not > 150 years ago                              | FS_NB_003 |
| gender                   | VARCHAR(10)  | Yes       | ENUM: MALE, FEMALE, OTHER                                    | FS_NB_003 |
| nationality              | VARCHAR(50)  | Yes       | Default: INDIAN                                              | FS_NB_003 |
| country_of_residence     | VARCHAR(50)  | Yes       | Default: INDIA                                               | FS_NB_003 |
| marital_status           | VARCHAR(20)  | No        | ENUM: SINGLE, MARRIED, WIDOWED, DIVORCED                     | Wireframe |
| salutation               | VARCHAR(10)  | No        | ENUM: MR, MRS, MS, DR, SHRI, SMT                             | Wireframe |
| father_name              | VARCHAR(200) | No        | Alpha + spaces                                               | Wireframe |
| husband_name             | VARCHAR(200) | No        | Conditional: if gender=FEMALE and marital_status=MARRIED     | Wireframe |
| product_type             | VARCHAR(10)  | Yes       | ENUM: PLI, RPLI (drives customer_number series)              | FS_NB_021 |
| status                   | VARCHAR(20)  | Yes       | Default: ACTIVE. ENUM: ACTIVE, INACTIVE, SUSPENDED, DECEASED | Internal  |
| is_insured_proposer_same | BOOLEAN      | Yes       | Default: true                                                | Wireframe |

- **Acceptance Criteria:**
  1. All mandatory fields validated before insert
  2. Field-level format validation applied (see BR-CUST-001)
  3. Status defaults to ACTIVE on creation
  4. product_type determines customer_number series
- **Source:** FS_NB_003, Wireframe fields

### FR-CUST-004: Store Document References

- **Priority:** High
- **Description:** Store identity document references on the customer_master record. These values are VERIFIED by external KYC/PAN services and STORED here. Customer Service does NOT verify them — it only persists the verified values.
- **Fields:**

| Field          | Type        | Mandatory   | Validation                                                                                                                                                                                     | Source                |
| -------------- | ----------- | ----------- | ---------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- | --------------------- |
| aadhaar_masked | VARCHAR(16) | No          | Pattern: XXXX-XXXX-1234 (last 4 digits only). NEVER store full Aadhaar.                                                                                                                        | FS_AD_003             |
| pan_number     | VARCHAR(10) | Conditional | Pattern: ABCDE1234F (5 alpha + 4 digit + 1 alpha). Mandatory if premium > ₹50,000 or aggregate SA > 20 Lakh — but THIS service doesn't enforce the conditional; caller sends it when required. | FS_PAN_001, FS_NB_003 |
| eia_id         | VARCHAR(20) | No          | e-Insurance Account ID per IRDAI                                                                                                                                                               | FS_NB_003             |
| ckyc_number    | VARCHAR(20) | No          | Central KYC Registry number                                                                                                                                                                    | c-KYC response        |
| gcif_id        | VARCHAR(30) | No          | Future: Global CIF across DoP Postal/Banking/Insurance                                                                                                                                         | FS_NB_022             |

- **Acceptance Criteria:**
  1. Aadhaar stored ONLY in masked format — full Aadhaar NEVER written to DB
  2. PAN stored encrypted at rest (AES-256)
  3. CustomerUpdateDocRefsWorkflow allows updating these fields independently
  4. Idempotent via Workflow ID
- **Source:** FS_AD_003, FS_PAN_001, FS_PAN_005, FS_NB_022

### FR-CUST-005: Store Status Flags

- **Priority:** High
- **Description:** Customer Service stores status flags that are SET BY external services (KYC Service, AML Service, Fraud Service). Customer Service provides CustomerUpdateFlagWorkflow that these external services call to persist their results.
- **Fields on customer_master:**

| Field      | Type        | Default     | Valid Values                                        | Set By        |
| ---------- | ----------- | ----------- | --------------------------------------------------- | ------------- |
| kyc_status | VARCHAR(20) | NOT_STARTED | NOT_STARTED, IN_PROGRESS, VERIFIED, FAILED, EXPIRED | KYC Service   |
| kyc_level  | VARCHAR(10) | NULL        | LOW, HIGH                                           | KYC Service   |
| aml_status | VARCHAR(20) | NOT_CHECKED | NOT_CHECKED, CLEAR, FLAGGED, BLOCKED                | AML Service   |
| fraud_flag | VARCHAR(20) | NONE        | NONE, SUSPICIOUS, CONFIRMED                         | Fraud Service |

- **Acceptance Criteria:**
  1. Flag updates are idempotent via Workflow ID: `customer-flag-{flag_type}-{customer_id}-{source_event_id}`
  2. Only valid state transitions allowed (e.g., cannot go from VERIFIED back to NOT_STARTED directly)
  3. Each flag update recorded with timestamp and source_event_id
  4. Customer Service does NOT compute these flags — it only stores them
- **Source:** FS_NB_019, FS_NB_016, FS_NB_033, FS_KYC_002

### FR-CUST-006: Store Communication Address

- **Priority:** High
- **Description:** Store customer's communication (correspondence) address. At creation time, address is inserted as part of the atomic CreateCustomer transaction. Future updates go through CustomerAddressWorkflow (called by Customer Maintenance Service workflows).
- **Fields:**

| Field        | Type         | Mandatory | Validation                               | Source    |
| ------------ | ------------ | --------- | ---------------------------------------- | --------- |
| address_type | VARCHAR(20)  | Yes       | ENUM: COMMUNICATION, PERMANENT, EMPLOYER | FS_NB_003 |
| line1        | VARCHAR(200) | Yes       | Min 3 chars                              | FS_NB_003 |
| line2        | VARCHAR(200) | No        | —                                        | FS_NB_003 |
| village      | VARCHAR(100) | No        | —                                        | FS_NB_003 |
| mandal       | VARCHAR(100) | No        | —                                        | FS_NB_003 |
| city         | VARCHAR(100) | Yes       | Min 2 chars                              | FS_NB_003 |
| district     | VARCHAR(100) | Yes       | Min 2 chars                              | FS_NB_003 |
| state        | VARCHAR(50)  | Yes       | Must be valid Indian state code          | FS_NB_006 |
| country      | VARCHAR(50)  | Yes       | Default: INDIA                           | FS_NB_003 |
| pincode      | VARCHAR(6)   | Yes       | 6 digits, first digit 1-9                | FS_NB_006 |

- **Acceptance Criteria:**
  1. Communication address mandatory at creation
  2. Permanent address optional — if "same as communication" flag is true, system copies communication address as permanent
  3. Employer address optional — stored only if employment details provided
  4. Pin code validated against state mapping (rule-driven via lookup table)
  5. Address versioning: updates create new version, old version marked inactive with effective_to timestamp
- **Source:** FS_NB_003, FS_NB_006

### FR-CUST-007: Store Contact Details

- **Priority:** High
- **Description:** Store customer contact methods (mobile, email, landline). Mobile is mandatory at creation.
- **Fields:**

| Field         | Type         | Mandatory | Validation                                                    | Source    |
| ------------- | ------------ | --------- | ------------------------------------------------------------- | --------- |
| contact_type  | VARCHAR(20)  | Yes       | ENUM: MOBILE, EMAIL, LANDLINE, OFFICIAL_PHONE, OFFICIAL_EMAIL | FS_NB_003 |
| contact_value | VARCHAR(200) | Yes       | Type-specific validation (see BR-CUST-002)                    | FS_NB_003 |
| is_primary    | BOOLEAN      | Yes       | Exactly one primary per type                                  | FS_NB_003 |
| is_verified   | BOOLEAN      | Yes       | Default: false                                                | Internal  |

- **Acceptance Criteria:**
  1. At least one MOBILE contact mandatory at creation
  2. Mobile: exactly 10 digits, numeric only
  3. Email: standard email format validation (RFC 5322 simplified)
  4. Landline: area/STD code + number
  5. Multiple contacts per type allowed (e.g., two mobiles), but exactly one must be primary
- **Source:** FS_NB_003, Wireframe

### FR-CUST-008: Store Employment Details

- **Priority:** Medium
- **Description:** Store customer employment information. Optional section — relevant for PLI policies (government employees) and salary-deduction billing methods.
- **Fields:**

| Field                | Type          | Mandatory                 | Validation                            | Source    |
| -------------------- | ------------- | ------------------------- | ------------------------------------- | --------- |
| occupation           | VARCHAR(100)  | Yes (if section provided) | —                                     | FS_NB_003 |
| pao_ddo_code         | VARCHAR(30)   | No                        | PAO/DDO code for government employees | FS_NB_064 |
| organization         | VARCHAR(200)  | No                        | —                                     | FS_NB_003 |
| designation          | VARCHAR(100)  | No                        | —                                     | FS_NB_003 |
| date_of_entry        | DATE          | No                        | Not future                            | FS_NB_003 |
| superior_designation | VARCHAR(100)  | No                        | Immediate superior's designation      | FS_NB_003 |
| monthly_income       | DECIMAL(12,2) | No                        | >= 0                                  | FS_NB_003 |
| qualification        | VARCHAR(100)  | No                        | —                                     | FS_NB_003 |

- **Acceptance Criteria:**
  1. Entire employment section is optional
  2. If section provided, occupation is mandatory within it
  3. Employer address stored as address_type=EMPLOYER in customer_address table
  4. PAO/DDO code relevant for salary-deduction policy billing
- **Source:** FS_NB_003, FS_NB_064

### FR-CUST-009: Store Bank Account Details

- **Priority:** High
- **Description:** Store customer bank account information for premium collection and claim/maturity payouts.
- **Fields:**

| Field          | Type         | Mandatory | Validation                                         | Source    |
| -------------- | ------------ | --------- | -------------------------------------------------- | --------- |
| account_number | VARCHAR(20)  | Yes       | Encrypted at rest (AES-256). Numeric, 9-18 digits. | FS_NB_012 |
| ifsc_code      | VARCHAR(11)  | Yes       | Pattern: 4 alpha + 0 + 6 alphanum                  | FS_NB_012 |
| bank_name      | VARCHAR(100) | Yes       | —                                                  | FS_NB_012 |
| branch_name    | VARCHAR(100) | No        | —                                                  | FS_NB_012 |
| account_type   | VARCHAR(20)  | Yes       | ENUM: SAVINGS, CURRENT, POSB, IPPB                 | FS_NB_012 |
| purpose        | VARCHAR(30)  | Yes       | ENUM: PAYOUT, PREMIUM_COLLECTION, BOTH             | FS_NB_012 |
| is_primary     | BOOLEAN      | Yes       | Exactly one primary per purpose                    | FS_NB_012 |
| is_active      | BOOLEAN      | Yes       | Default: true                                      | Internal  |

- **Acceptance Criteria:**
  1. At least one bank account mandatory at creation (for payout)
  2. Account number encrypted at rest — never returned in plain text in read operations (masked: last 4 digits visible)
  3. IFSC code format validated
  4. Multiple accounts allowed — one primary per purpose
- **Source:** FS_NB_012, FS_NB_013

### FR-CUST-010: Store Payment Instruments

- **Priority:** Medium
- **Description:** Store recurring payment mandates (ECS, NACH, Standing Instructions, UPI AutoPay) linked to bank accounts.
- **Fields:**

| Field             | Type          | Mandatory | Validation                                    | Source    |
| ----------------- | ------------- | --------- | --------------------------------------------- | --------- |
| instrument_type   | VARCHAR(20)   | Yes       | ENUM: ECS, NACH, SI, UPI_AUTOPAY              | FS_NB_013 |
| mandate_reference | VARCHAR(50)   | Yes       | Unique per instrument_type                    | FS_NB_013 |
| bank_account_id   | UUID          | Yes       | FK to customer_bank_account                   | FS_NB_013 |
| max_amount        | DECIMAL(12,2) | Yes       | > 0                                           | FS_NB_013 |
| frequency         | VARCHAR(20)   | Yes       | ENUM: MONTHLY, QUARTERLY, HALF_YEARLY, YEARLY | FS_NB_013 |
| start_date        | DATE          | Yes       | Not past                                      | FS_NB_013 |
| end_date          | DATE          | No        | Must be > start_date if provided              | FS_NB_013 |
| status            | VARCHAR(20)   | Yes       | ENUM: ACTIVE, SUSPENDED, CANCELLED, EXPIRED   | Internal  |

- **Acceptance Criteria:**
  1. Payment instrument optional at creation — can be added later
  2. Linked bank account must exist and be active
  3. Mandate reference unique within instrument type
- **Source:** FS_NB_013, FS_NB_025

### FR-CUST-011: Store Customer Roles

- **Priority:** High
- **Description:** A single person (customer_id) can play multiple roles across multiple policies. This workflow stores the role assignment. Role assignments are typically made by Policy Service during policy issuance.
- **Fields:**

| Field            | Type         | Mandatory | Validation                                                                                                           | Source    |
| ---------------- | ------------ | --------- | -------------------------------------------------------------------------------------------------------------------- | --------- |
| customer_id      | UUID         | Yes       | Must exist in customer_master                                                                                        | FS_NB_011 |
| role_type        | VARCHAR(30)  | Yes       | ENUM: POLICYHOLDER, LIFE_ASSURED, NOMINEE, ASSIGNEE, APPOINTEE, PREMIUM_PAYER, PROPOSER, TRUSTEE, KARTA, CO_PARCENER | FS_NB_011 |
| policy_id        | UUID         | Yes       | Reference to policy (not FK — different service DB)                                                                  | FS_NB_011 |
| effective_from   | DATE         | Yes       | —                                                                                                                    | FS_NB_011 |
| effective_to     | DATE         | No        | Set when role deactivated                                                                                            | FS_NB_011 |
| is_active        | BOOLEAN      | Yes       | Default: true                                                                                                        | Internal  |
| relationship     | VARCHAR(30)  | No        | ENUM: SELF, SPOUSE, PARENT, CHILD, SIBLING, OTHER                                                                    | FS_NB_049 |
| share_percentage | DECIMAL(5,2) | No        | 0-100, sum of all nominee shares for a policy = 100                                                                  | FS_NB_011 |

- **Acceptance Criteria:**
  1. A customer can have multiple roles on the same policy (e.g., POLICYHOLDER + LIFE_ASSURED)
  2. A customer can have roles across multiple policies
  3. NOMINEE role includes relationship and share_percentage
  4. If nominee is minor (DOB-based, auto-calculated by caller), APPOINTEE role must also exist for that policy
  5. Joint Life (Yugal Suraksha) creates TWO separate customer records with different customer_ids, each with LIFE_ASSURED role on same policy_id
  6. Deactivation sets is_active=false and effective_to=current date
- **Source:** FS_NB_011, FS_NB_015, FS_NB_047, FS_NB_048, FS_NB_049

### FR-CUST-012: Store Additional Customer Info

- **Priority:** Medium
- **Description:** Store supplementary customer fields that are conditional based on gender, marital status, or policy type.
- **Fields:**

| Field                      | Type         | Mandatory | Validation                                    | Source    |
| -------------------------- | ------------ | --------- | --------------------------------------------- | --------- |
| marks_of_id_1              | VARCHAR(200) | No        | Free text                                     | Wireframe |
| marks_of_id_2              | VARCHAR(200) | No        | Free text                                     | Wireframe |
| num_children               | INTEGER      | No        | >= 0. Relevant for married female.            | Wireframe |
| date_last_delivery         | DATE         | No        | Not future. Relevant for married female.      | Wireframe |
| expected_month_of_delivery | VARCHAR(7)   | No        | Format: YYYY-MM. Relevant for married female. | Wireframe |
| mothers_name               | VARCHAR(200) | No        | For Children's Policy                         | Wireframe |
| parents_policy_number      | VARCHAR(20)  | No        | For Children's Policy — searchable reference  | Wireframe |
| age_proof_type             | VARCHAR(30)  | No        | ENUM: STANDARD, NON_STANDARD                  | FS_NB_003 |
| policy_taken_under         | VARCHAR(20)  | No        | ENUM: INDIVIDUAL, HUF, MWPA, OTHER            | Wireframe |

- **Acceptance Criteria:**
  1. All fields optional — caller sends what is applicable
  2. For HUF: separate fields for Karta details and co-parcener members (up to 7) stored as JSON array
  3. For MWPA: trustee details stored as JSON object
- **Source:** Wireframe, SRS Section 3.2

### FR-CUST-013: Store Customer Preferences

- **Priority:** Low
- **Description:** Store customer communication and notification preferences.
- **Fields:**

| Field            | Type         | Mandatory | Validation                                                                                                      | Source   |
| ---------------- | ------------ | --------- | --------------------------------------------------------------------------------------------------------------- | -------- |
| preference_key   | VARCHAR(50)  | Yes       | ENUM: COMM_LANGUAGE, COMM_CHANNEL, NOTIFICATION_SMS, NOTIFICATION_EMAIL, NOTIFICATION_WHATSAPP, E_BOND_DELIVERY | Internal |
| preference_value | VARCHAR(100) | Yes       | —                                                                                                               | Internal |

- **Acceptance Criteria:**
  1. Key-value store for preferences
  2. Defaults applied if not explicitly set
  3. Notification Service reads these via CustomerPreferenceWorkflow
- **Source:** FS_NB_040, FS_DL_003

### FR-CUST-014: Deduplication Check (Advisory)

- **Priority:** High
- **Description:** Before inserting a new customer, run a deduplication check against existing records. This check is ADVISORY — it returns potential matches but does NOT block customer creation. The decision to proceed or merge is made by the calling workflow.
- **Match Logic:**

| Match Field            | Method                             | Score Weight |
| ---------------------- | ---------------------------------- | ------------ |
| aadhaar_masked         | Exact match (last 4 digits)        | 40           |
| pan_number             | Exact match                        | 35           |
| first_name + last_name | Trigram similarity (pg_trgm) ≥ 0.6 | 15           |
| dob                    | Exact match                        | 10           |

- **Acceptance Criteria:**
  1. Returns: matches[] with {customer_id, score, matched_fields}, highest_score, recommendation
  2. Recommendation: EXACT (score ≥ 90), PROBABLE (score ≥ 60), POSSIBLE (score ≥ 30), NONE (score < 30)
  3. Check runs within 200ms for 10M customer records (GIN index on trigram, B-tree on aadhaar/pan)
  4. Errors in dedup check do NOT fail CustomerCreateWorkflow — they are swallowed and logged
  5. Dedup results stored in deduplication_result table for audit
  6. Match rules are configurable via deduplication_config table
- **Source:** FS_NB_004, FS_NB_061, FS_KYC_005, FS_PAN_003

### FR-CUST-015: Read Customer by ID

- **Priority:** High
- **Description:** Retrieve customer data by customer_id with selective section loading for performance.
- **Acceptance Criteria:**
  1. Default (no sections specified): returns identity + doc refs + flags ONLY (fast path, single table query)
  2. include_sections=["all"]: returns full customer data across all tables
  3. include_sections=["address","contact"]: returns identity + selected sections only
  4. Available sections: address, contact, employment, bank, payment_instrument, preferences, additional_info, roles
  5. Response time < 10ms for identity-only, < 50ms for full profile (with connection pooling)
- **Source:** Internal

### FR-CUST-016: Read Customer by Customer Number

- **Priority:** High
- **Description:** Same as FR-CUST-015 but lookup by human-readable customer_number instead of UUID.
- **Source:** Internal

### FR-CUST-017: Search Customers

- **Priority:** High
- **Description:** Search customers by various criteria with pagination. Supports full-text search and exact-field lookups.
- **Search Fields:**
  - query_text (full-text across name, mobile, email — uses GIN index)
  - name (trigram similarity search)
  - mobile (exact prefix match)
  - pan_number (exact match)
  - aadhaar_masked (exact match on last 4 digits)
  - email (exact or prefix match)
- **Acceptance Criteria:**
  1. Paginated results: page + page_size (max 100)
  2. Returns total_count for pagination UI
  3. Response time < 200ms for 10M records
  4. Results sorted by relevance score for text queries, by created_at desc for exact matches
- **Source:** Internal, FS_NB_004

### FR-CUST-018: Check Customer Exists

- **Priority:** Medium
- **Description:** Lightweight existence check — returns only customer_id and customer_number if found. Used by other services for quick validation without loading full profile.
- **Lookup By:** aadhaar_masked OR pan_number OR (name + dob)
- **Acceptance Criteria:**
  1. Returns: {found: bool, customer_id?, customer_number?}
  2. Response time < 5ms (indexed lookup)
- **Source:** Internal

### FR-CUST-019: Bulk Lookup Customers

- **Priority:** Medium
- **Description:** Look up multiple customers by customer_ids in a single workflow call. Used by batch processes and reporting.
- **Acceptance Criteria:**
  1. Max 100 customer_ids per call
  2. Returns identity + flags for each found customer
  3. Missing customer_ids silently omitted from results (no error)
  4. Uses pgx.Batch for efficient multi-row fetch
- **Source:** Internal, FS_NB_060

### FR-CUST-020: Update Customer Identity Fields

- **Priority:** High
- **Description:** Update specific fields on customer_master. Called by Customer Maintenance Service workflows after approval.
- **Acceptance Criteria:**
  1. Accepts map of field_name → new_value (partial update, not full replace)
  2. Optimistic locking via version field — caller must send current version
  3. Returns OPTIMISTIC_LOCK_CONFLICT if version mismatch (non-retryable)
  4. Records reason and approved_by for audit
  5. DOB is IMMUTABLE — UpdateCustomerIdentity rejects any attempt to change DOB
- **Source:** FS_CSC_004, GAP-009

### FR-CUST-021: Update Address (Versioned)

- **Priority:** High
- **Description:** Update a customer address. Creates a new version — old version set to is_active=false with effective_to=now(). Full address history preserved.
- **Acceptance Criteria:**
  1. Old address version deactivated (not deleted)
  2. New address version created with version incremented
  3. change_reason and approved_by recorded
  4. Pin code-state mapping revalidated on new address
- **Source:** FS_CSC_004, FS_NB_006

### FR-CUST-022: Update Contact / Bank Account / Employment / Payment Instrument

- **Priority:** High
- **Description:** Individual update workflows for each profile section. All follow same pattern: validate fields, update record, record reason/approved_by.
- **Workflows:**
  - CustomerContactWorkflow (action=UPDATE): update contact_value, re-validate format
  - CustomerBankAccountWorkflow (action=UPDATE): update fields, re-encrypt account_number if changed
  - CustomerEmploymentWorkflow (action=UPDATE): update fields, validate date_of_entry not future
  - CustomerPaymentInstrumentWorkflow (action=UPDATE): update status (ACTIVE→SUSPENDED→CANCELLED)
- **Source:** FS_CSC_004

### FR-CUST-023: Manage Customer Roles

- **Priority:** High
- **Description:** Add, read, and deactivate customer roles via CustomerRoleWorkflow.
- **Actions:**
  - action=ADD: insert new role assignment
  - action=GET: list roles by customer_id, optionally filtered by active_only and role_type
  - action=DEACTIVATE: set is_active=false, effective_to=now, record reason
- **Source:** FS_NB_011, FS_CSC_004

---

## 3. Business Rules

### BR-CUST-001: Field-Level Validation Rules

Every field accepted by Customer Service is validated before insert. This is structural validation only — NOT business-level decisions.

| Field            | Rule                                        | Error Code         |
| ---------------- | ------------------------------------------- | ------------------ |
| first_name       | 1-100 chars, alpha + spaces + dots          | INVALID_FIRST_NAME |
| last_name        | 1-100 chars, alpha + spaces + dots          | INVALID_LAST_NAME  |
| dob              | Valid date, not future, not > 150 years ago | INVALID_DOB        |
| gender           | Must be MALE, FEMALE, or OTHER              | INVALID_GENDER     |
| mobile           | Exactly 10 digits, starts with 6-9          | INVALID_MOBILE     |
| email            | RFC 5322 simplified pattern                 | INVALID_EMAIL      |
| pan_number       | Pattern: [A-Z]{5}[0-9]{4}[A-Z]{1}           | INVALID_PAN        |
| aadhaar_masked   | Pattern: XXXX-XXXX-[0-9]{4}                 | INVALID_AADHAAR    |
| pincode          | 6 digits, first digit 1-9                   | INVALID_PINCODE    |
| ifsc_code        | Pattern: [A-Z]{4}0[A-Z0-9]{6}               | INVALID_IFSC       |
| account_number   | 9-18 digits, numeric only                   | INVALID_ACCOUNT    |
| share_percentage | 0.00 - 100.00                               | INVALID_SHARE      |

### BR-CUST-002: Pincode-State Mapping Validation

- **Rule ID:** BR-CUST-002
- **Description:** Pin code must map to the correct state. A pincode_state_mapping lookup table drives this validation.
- **Logic:** `IF pincode_prefix NOT IN valid_prefixes_for(state) THEN reject`
- **Source:** FS_NB_006

### BR-CUST-003: Aadhaar Masking Enforcement

- **Rule ID:** BR-CUST-003
- **Description:** Full Aadhaar number (12 digits) MUST NEVER be stored in customer_db. Only masked format (XXXX-XXXX-last4) is accepted by the CreateCustomer activity. Any input containing a full 12-digit Aadhaar is rejected at the validation layer.
- **Source:** FS_AD_003

### BR-CUST-004: Bank Account Encryption

- **Rule ID:** BR-CUST-004
- **Description:** Bank account_number is encrypted at rest using AES-256. On read, only masked value returned (\*\*\*\*last4). Full decryption only for payout processing (via a separate decryption activity with audit trail).
- **Source:** FS_PAN_005 (encryption principle)

### BR-CUST-005: DOB Immutability

- **Rule ID:** BR-CUST-005
- **Description:** Date of birth (dob) cannot be changed via CustomerUpdateIdentityWorkflow. DOB is set at creation and is immutable. Any correction requires a formal process outside the normal maintenance flow (medical board, PLI Directorate approval).
- **Source:** GAP-009

### BR-CUST-006: Customer Number Sequence

- **Rule ID:** BR-CUST-006
- **Description:** Customer number generation follows configurable series:
  - PLI customers: series starting with "1" (e.g., 1-00000001)
  - RPLI customers: series starting with "5" (e.g., 5-00000001)
- **Implementation:** PostgreSQL SEQUENCE per series, claimed within the CreateCustomer transaction.
- **Source:** FS_NB_021, FS_NB_063

### BR-CUST-007: Deduplication is Advisory

- **Rule ID:** BR-CUST-007
- **Description:** Deduplication check MUST NOT block or slow customer creation. It runs as a best-effort pre-check. If the dedup activity times out or fails, CustomerCreateWorkflow still proceeds to the CreateCustomer activity. Warnings are returned to the caller for display/decision.
- **Source:** FS_NB_004

### BR-CUST-008: Version-Based Optimistic Locking

- **Rule ID:** BR-CUST-008
- **Description:** All update activities on customer_master require a version number. The update only succeeds if the version in the database matches the version sent by the caller. On mismatch, the activity returns OPTIMISTIC_LOCK_CONFLICT (non-retryable). Caller must re-fetch and retry.
- **Source:** Internal (data integrity)

### BR-CUST-009: Address Versioning

- **Rule ID:** BR-CUST-009
- **Description:** Address updates NEVER overwrite existing records. Each update creates a new version. Previous version is set to is_active=false with effective_to=NOW(). This preserves full address history for audit and regulatory compliance (10-year retention per FS_AT_009).
- **Source:** FS_AT_009, FS_CSC_004

### BR-CUST-010: Flag State Transitions

- **Rule ID:** BR-CUST-010
- **Description:** KYC, AML, and Fraud flags follow defined state transitions:

**KYC Status Transitions:**

```
NOT_STARTED → IN_PROGRESS → VERIFIED
NOT_STARTED → IN_PROGRESS → FAILED
VERIFIED → EXPIRED → IN_PROGRESS (re-verification)
```

**AML Status Transitions:**

```
NOT_CHECKED → CLEAR
NOT_CHECKED → FLAGGED → BLOCKED
FLAGGED → CLEAR (after review)
```

**Fraud Flag Transitions:**

```
NONE → SUSPICIOUS → CONFIRMED
SUSPICIOUS → NONE (after investigation)
```

Invalid transitions rejected with INVALID_STATE_TRANSITION error.

- **Source:** FS_NB_019, FS_NB_016

---

## 4. Data Requirements — Entity Summary

### 4.1 Entity Relationship Overview

```
customer_master (1)
  ├── customer_address (N)        — versioned, multiple types
  ├── customer_contact (N)        — multiple types, one primary each
  ├── customer_employment (0..1)  — current employment
  ├── customer_bank_account (N)   — multiple, one primary per purpose
  ├── customer_payment_instrument (N) — linked to bank_account
  ├── customer_additional_info (0..1) — conditional fields
  ├── customer_preference (N)     — key-value pairs
  └── customer_role (N)           — roles across policies

customer_id_sequence              — sequence generation config
deduplication_config              — configurable match rules
deduplication_result              — audit trail of dedup checks
pincode_state_mapping             — lookup table for BR-CUST-002
```

### 4.2 Database: customer_db (PostgreSQL)

| Table                       | Purpose                          | Estimated Rows (Year 5) |
| --------------------------- | -------------------------------- | ----------------------- |
| customer_master             | Core identity + doc refs + flags | 50M                     |
| customer_address            | Versioned addresses              | 120M (history)          |
| customer_contact            | Contact methods                  | 100M                    |
| customer_employment         | Employment details               | 30M                     |
| customer_bank_account       | Bank accounts (encrypted)        | 60M                     |
| customer_payment_instrument | Recurring mandates               | 40M                     |
| customer_additional_info    | Supplementary fields             | 20M                     |
| customer_preference         | Key-value preferences            | 100M                    |
| customer_role               | Role assignments per policy      | 150M                    |
| customer_id_sequence        | Sequence config                  | 2 (PLI, RPLI)           |
| deduplication_config        | Match rules                      | ~10                     |
| deduplication_result        | Dedup audit log                  | 50M                     |
| pincode_state_mapping       | Lookup                           | ~20,000                 |

### 4.3 Index Strategy

| Index                        | Table                 | Type                                       | Purpose                                              |
| ---------------------------- | --------------------- | ------------------------------------------ | ---------------------------------------------------- |
| idx_customer_number          | customer_master       | UNIQUE B-TREE                              | Lookup by human-readable number                      |
| idx_aadhaar_masked           | customer_master       | B-TREE                                     | Dedup + existence check                              |
| idx_pan_number               | customer_master       | B-TREE                                     | Dedup + existence check                              |
| idx_eia_id                   | customer_master       | B-TREE                                     | eIA lookup                                           |
| idx_gcif_id                  | customer_master       | B-TREE                                     | Future GCIF lookup                                   |
| idx_customer_search_gin      | customer_master       | GIN (pg_trgm)                              | Full-text + trigram on first_name, last_name, mobile |
| idx_address_customer_active  | customer_address      | B-TREE (customer_id, is_active)            | Active address lookup                                |
| idx_contact_customer_primary | customer_contact      | B-TREE (customer_id, is_primary)           | Primary contact lookup                               |
| idx_bank_customer_purpose    | customer_bank_account | B-TREE (customer_id, purpose)              | Bank by purpose                                      |
| idx_role_customer_policy     | customer_role         | B-TREE (customer_id, policy_id, role_type) | Role lookup                                          |
| idx_dedup_event_id           | deduplication_result  | UNIQUE B-TREE                              | Idempotency                                          |

---

## 5. Temporal Architecture — Workflows, Activities & Go Definitions

### 5.1 Design Pattern: Thin Service Workflows

Customer Service workflows are **execution containers**, not business orchestration. They exist because:

1. **Temporal requires a workflow to invoke activities** — activities cannot run standalone
2. **Workflow ID = natural idempotency key** — e.g., `customer-create-{idempotency_key}`
3. **Temporal UI visibility** — every operation visible, searchable, debuggable
4. **Future-proof** — can add steps (caching, metrics, audit emit) without changing callers
5. **Consistent invocation** — all callers use the same `ExecuteWorkflow` / `ExecuteChildWorkflow` pattern

**What thin means:**

- No signals, no timers, no child workflows, no long-running waits
- Each workflow runs for milliseconds (time of its activity calls)
- Deterministic: input → activity call(s) → output — nothing else
- No business logic in the workflow — all logic lives in activities

```
┌──────────────────────────────────────────────────┐
│  THIN SERVICE WORKFLOW (example: CustomerCreate)  │
│                                                  │
│  func CustomerCreateWorkflow(ctx, input):        │
│    1. dedupResult = ExecuteActivity(Dedup, ...)  │  ← advisory, errors swallowed
│    2. result = ExecuteActivity(Create, ...)       │  ← atomic DB insert
│    3. result.DedupWarnings = dedupResult.Warnings │
│    4. return result                              │
│                                                  │
│  Total duration: 50-200ms                        │
│  Steps: 2 activities                             │
│  Signals: 0   Timers: 0   Children: 0           │
└──────────────────────────────────────────────────┘
```

**How callers invoke (two patterns):**

```go
// Pattern 1: From a REST handler or non-Temporal code (ExecuteWorkflow)
we, err := temporalClient.ExecuteWorkflow(ctx, client.StartWorkflowOptions{
    ID:        fmt.Sprintf("customer-create-%s", input.IdempotencyKey),
    TaskQueue: "customer-tq",
}, "CustomerCreateWorkflow", input)
var result CustomerCreateOutput
err = we.Get(ctx, &result)

// Pattern 2: From another Temporal workflow (ExecuteChildWorkflow)
childCtx := workflow.WithChildOptions(ctx, workflow.ChildWorkflowOptions{
    WorkflowID: fmt.Sprintf("customer-create-%s", input.IdempotencyKey),
    TaskQueue:  "customer-tq",
})
var result CustomerCreateOutput
err := workflow.ExecuteChildWorkflow(childCtx, "CustomerCreateWorkflow", input).Get(ctx, &result)
```

### 5.2 Workflow Registry (17 Workflows)

All workflows run on task queue: **`customer-tq`**

#### 5.2.1 Write Workflows

| #     | Workflow Name                     | Workflow ID Pattern                                         | Activities Called                                                          | Duration |
| ----- | --------------------------------- | ----------------------------------------------------------- | -------------------------------------------------------------------------- | -------- |
| WF-01 | CustomerCreateWorkflow            | `customer-create-{idempotency_key}`                         | RunDeduplicationCheck → CreateCustomer                                     | ~100ms   |
| WF-02 | CustomerUpdateIdentityWorkflow    | `customer-update-identity-{customer_id}-{version}`          | UpdateCustomerIdentity                                                     | ~30ms    |
| WF-03 | CustomerUpdateDocRefsWorkflow     | `customer-update-docs-{customer_id}-{source_event_id}`      | UpdateDocumentRefs                                                         | ~20ms    |
| WF-04 | CustomerUpdateFlagWorkflow        | `customer-flag-{flag_type}-{customer_id}-{source_event_id}` | UpdateKYCStatus OR UpdateAMLStatus OR UpdateFraudFlag (based on flag_type) | ~20ms    |
| WF-05 | CustomerAddressWorkflow           | `customer-address-{action}-{customer_id}-{ts}`              | CreateAddress OR UpdateAddress (based on action)                           | ~30ms    |
| WF-06 | CustomerContactWorkflow           | `customer-contact-{action}-{customer_id}-{ts}`              | CreateContact OR UpdateContact                                             | ~20ms    |
| WF-07 | CustomerEmploymentWorkflow        | `customer-employment-{action}-{customer_id}-{ts}`           | CreateEmployment OR UpdateEmployment                                       | ~20ms    |
| WF-08 | CustomerBankAccountWorkflow       | `customer-bank-{action}-{customer_id}-{ts}`                 | CreateBankAccount OR UpdateBankAccount                                     | ~20ms    |
| WF-09 | CustomerPaymentInstrumentWorkflow | `customer-instrument-{action}-{customer_id}-{ts}`           | CreatePaymentInstrument OR UpdatePaymentInstrument                         | ~20ms    |
| WF-10 | CustomerPreferenceWorkflow        | `customer-pref-{customer_id}-{ts}`                          | UpdatePreferences                                                          | ~20ms    |
| WF-11 | CustomerAdditionalInfoWorkflow    | `customer-addinfo-{customer_id}-{ts}`                       | UpdateAdditionalInfo                                                       | ~20ms    |
| WF-12 | CustomerRoleWorkflow              | `customer-role-{action}-{customer_id}-{policy_id}`          | AddCustomerRole OR DeactivateCustomerRole (based on action)                | ~20ms    |

#### 5.2.2 Read Workflows

| #     | Workflow Name                 | Workflow ID Pattern                           | Activities Called                      | Duration |
| ----- | ----------------------------- | --------------------------------------------- | -------------------------------------- | -------- |
| WF-13 | CustomerGetWorkflow           | `customer-get-{lookup_type}-{id}-{ts}`        | GetCustomerByID OR GetCustomerByNumber | ~10-50ms |
| WF-14 | CustomerSearchWorkflow        | `customer-search-{hash(query)}-{ts}`          | SearchCustomers                        | ~200ms   |
| WF-15 | CustomerExistsCheckWorkflow   | `customer-exists-{lookup_field}-{value}-{ts}` | CheckCustomerExists                    | ~5ms     |
| WF-16 | CustomerBulkLookupWorkflow    | `customer-bulk-{hash(ids)}-{ts}`              | BulkLookupCustomers                    | ~50ms    |
| WF-17 | CustomerDeduplicationWorkflow | `customer-dedup-{hash(input)}-{ts}`           | RunDeduplicationCheck                  | ~200ms   |

**Total: 17 Workflows, 34 Activities**

### 5.3 Activity Registry (34 Activities)

All activities registered on task queue: **`customer-tq`**

| #   | Activity Name           | Type  | StartToClose Timeout | Retry Policy                                                                              |
| --- | ----------------------- | ----- | -------------------- | ----------------------------------------------------------------------------------------- |
| 1   | CreateCustomer          | Write | 10s                  | Max 3, initial 1s, backoff 2.0. Non-retryable: VALIDATION_ERROR                           |
| 2   | GetCustomerByID         | Read  | 5s                   | Max 3, initial 500ms, backoff 2.0                                                         |
| 3   | GetCustomerByNumber     | Read  | 5s                   | Max 3, initial 500ms, backoff 2.0                                                         |
| 4   | SearchCustomers         | Read  | 10s                  | Max 2, initial 1s, backoff 2.0                                                            |
| 5   | CheckCustomerExists     | Read  | 3s                   | Max 3, initial 500ms, backoff 2.0                                                         |
| 6   | BulkLookupCustomers     | Read  | 15s                  | Max 2, initial 2s, backoff 2.0                                                            |
| 7   | UpdateCustomerIdentity  | Write | 5s                   | Max 3, initial 1s, backoff 2.0. Non-retryable: OPTIMISTIC_LOCK_CONFLICT, VALIDATION_ERROR |
| 8   | UpdateDocumentRefs      | Write | 5s                   | Max 3, initial 1s, backoff 2.0. Non-retryable: VALIDATION_ERROR                           |
| 9   | UpdateKYCStatus         | Write | 5s                   | Max 5, initial 2s, backoff 2.0. Non-retryable: INVALID_STATE_TRANSITION                   |
| 10  | UpdateAMLStatus         | Write | 5s                   | Max 5, initial 2s, backoff 2.0. Non-retryable: INVALID_STATE_TRANSITION                   |
| 11  | UpdateFraudFlag         | Write | 5s                   | Max 5, initial 2s, backoff 2.0. Non-retryable: INVALID_STATE_TRANSITION                   |
| 12  | CreateAddress           | Write | 5s                   | Max 3, initial 1s, backoff 2.0                                                            |
| 13  | GetAddresses            | Read  | 5s                   | Max 3, initial 500ms, backoff 2.0                                                         |
| 14  | UpdateAddress           | Write | 5s                   | Max 3, initial 1s, backoff 2.0                                                            |
| 15  | CreateContact           | Write | 5s                   | Max 3, initial 1s, backoff 2.0                                                            |
| 16  | GetContacts             | Read  | 5s                   | Max 3, initial 500ms, backoff 2.0                                                         |
| 17  | UpdateContact           | Write | 5s                   | Max 3, initial 1s, backoff 2.0                                                            |
| 18  | CreateEmployment        | Write | 5s                   | Max 3, initial 1s, backoff 2.0                                                            |
| 19  | GetEmployment           | Read  | 5s                   | Max 3, initial 500ms, backoff 2.0                                                         |
| 20  | UpdateEmployment        | Write | 5s                   | Max 3, initial 1s, backoff 2.0                                                            |
| 21  | CreateBankAccount       | Write | 5s                   | Max 3, initial 1s, backoff 2.0                                                            |
| 22  | GetBankAccounts         | Read  | 5s                   | Max 3, initial 500ms, backoff 2.0                                                         |
| 23  | UpdateBankAccount       | Write | 5s                   | Max 3, initial 1s, backoff 2.0                                                            |
| 24  | CreatePaymentInstrument | Write | 5s                   | Max 3, initial 1s, backoff 2.0                                                            |
| 25  | GetPaymentInstruments   | Read  | 5s                   | Max 3, initial 500ms, backoff 2.0                                                         |
| 26  | UpdatePaymentInstrument | Write | 5s                   | Max 3, initial 1s, backoff 2.0                                                            |
| 27  | GetPreferences          | Read  | 5s                   | Max 3, initial 500ms, backoff 2.0                                                         |
| 28  | UpdatePreferences       | Write | 5s                   | Max 3, initial 1s, backoff 2.0                                                            |
| 29  | UpdateAdditionalInfo    | Write | 5s                   | Max 3, initial 1s, backoff 2.0                                                            |
| 30  | GetAdditionalInfo       | Read  | 5s                   | Max 3, initial 500ms, backoff 2.0                                                         |
| 31  | AddCustomerRole         | Write | 5s                   | Max 3, initial 1s, backoff 2.0                                                            |
| 32  | GetCustomerRoles        | Read  | 5s                   | Max 3, initial 500ms, backoff 2.0                                                         |
| 33  | DeactivateCustomerRole  | Write | 5s                   | Max 3, initial 1s, backoff 2.0                                                            |
| 34  | RunDeduplicationCheck   | Read  | 5s                   | Max 2, initial 1s, backoff 2.0. Errors swallowed by workflow.                             |

### 5.4 Go Struct Definitions — Key Input/Output Types

#### 5.4.1 CustomerCreateWorkflow I/O

```go
// ==========================================
// WF-01: CustomerCreateWorkflow
// ==========================================

// CustomerCreateInput is the workflow input — contains all data needed
// to create a customer in a single atomic operation.
type CustomerCreateInput struct {
    IdempotencyKey string              `json:"idempotency_key"` // Used in Workflow ID for dedup
    ProductType    string              `json:"product_type"`    // PLI or RPLI — drives customer_number series

    // Identity (customer_master)
    Identity       CustomerIdentityInput `json:"identity"`

    // Document references (optional at creation, can be updated later)
    Documents      *DocumentRefsInput    `json:"documents,omitempty"`

    // Address (at least COMMUNICATION required)
    Addresses      []AddressInput        `json:"addresses"`

    // Contact (at least one MOBILE required)
    Contacts       []ContactInput        `json:"contacts"`

    // Optional sections
    Employment     *EmploymentInput      `json:"employment,omitempty"`
    BankAccounts   []BankAccountInput    `json:"bank_accounts,omitempty"`
    AdditionalInfo *AdditionalInfoInput  `json:"additional_info,omitempty"`
    Preferences    []PreferenceInput     `json:"preferences,omitempty"`
}

type CustomerIdentityInput struct {
    FirstName          string  `json:"first_name"`
    MiddleName         string  `json:"middle_name,omitempty"`
    LastName           string  `json:"last_name"`
    DOB                string  `json:"date_of_birth"`                 // YYYY-MM-DD
    Gender             string  `json:"gender"`              // MALE, FEMALE, OTHER
    Nationality        string  `json:"nationality"`         // Default: INDIAN
    // CountryOfResidence string  `json:"country_of_residence"`// Default: INDIA
    MaritalStatus      string  `json:"marital_status,omitempty"`
    Salutation         string  `json:"salutation,omitempty"`
    FatherName         string  `json:"father_name,omitempty"`
    HusbandName        string  `json:"husband_name,omitempty"`
    InsuredProposerSame bool   `json:"is_insured_proposer_same"`
}

type DocumentRefsInput struct {
    AadhaarMasked string `json:"aadhaar_masked,omitempty"` // XXXX-XXXX-1234 only
    PANNumber     string `json:"pan_number,omitempty"`
    EIAID         string `json:"eia_id,omitempty"`
    CKYCNumber    string `json:"ckyc_number,omitempty"`
    GCIFId        string `json:"gcif_id,omitempty"`
}

type AddressInput struct {
    AddressType string `json:"address_type"` // COMMUNICATION, PERMANENT, EMPLOYER
    Line1       string `json:"line1"`
    Line2       string `json:"line2,omitempty"`
    Village     string `json:"village,omitempty"`
    Mandal      string `json:"mandal,omitempty"`
    City        string `json:"city"`
    District    string `json:"district"`
    State       string `json:"state"`
    Country     string `json:"country"`
    PinCode     string `json:"pincode"`
}

type ContactInput struct {
    ContactType  string `json:"contact_type"`   // MOBILE, EMAIL, LANDLINE, etc.
    ContactValue string `json:"contact_value"`
    IsPrimary    bool   `json:"is_primary"`
}

type EmploymentInput struct {
    Occupation           string  `json:"occupation"`
    PAODDOCode           string  `json:"pao_ddo_code,omitempty"`
    Organization         string  `json:"organization,omitempty"`
    Designation          string  `json:"designation,omitempty"`
    DateOfEntry          string  `json:"date_of_entry,omitempty"` // YYYY-MM-DD
    SuperiorDesignation  string  `json:"superior_designation,omitempty"`
    MonthlyIncome        float64 `json:"monthly_income,omitempty"`
    Qualification        string  `json:"qualification,omitempty"`
    EmployerAddress      *AddressInput `json:"employer_address,omitempty"`
}

type BankAccountInput struct {
    AccountNumber string `json:"account_number"` // Encrypted before DB insert
    IFSCCode      string `json:"ifsc_code"`
    BankName      string `json:"bank_name"`
    BranchName    string `json:"branch_name,omitempty"`
    AccountType   string `json:"account_type"`   // SAVINGS, CURRENT, POSB, IPPB
    Purpose       string `json:"purpose"`        // PAYOUT, PREMIUM_COLLECTION, BOTH
    IsPrimary     bool   `json:"is_primary"`
}

type AdditionalInfoInput struct {
    MarksOfId1              string `json:"marks_of_id_1,omitempty"`
    MarksOfId2              string `json:"marks_of_id_2,omitempty"`
    NumChildren             *int   `json:"num_children,omitempty"`
    DateLastDelivery        string `json:"date_last_delivery,omitempty"`
    ExpectedMonthOfDelivery string `json:"expected_month_of_delivery,omitempty"`
    MothersName             string `json:"mothers_name,omitempty"`
    ParentsPolicyNumber     string `json:"parents_policy_number,omitempty"`
    AgeProofType            string `json:"age_proof_type,omitempty"`
    PolicyTakenUnder        string `json:"policy_taken_under,omitempty"`
}

type PreferenceInput struct {
    Key   string `json:"key"`
    Value string `json:"value"`
}

// CustomerCreateOutput is the workflow output
type CustomerCreateOutput struct {
    CustomerID     string         `json:"customer_id"`
    CustomerNumber string         `json:"customer_number"`
    Status         string         `json:"status"`           // ACTIVE
    DedupWarnings  []DedupMatch   `json:"dedup_warnings"`   // Advisory dedup matches
    CreatedAt      string         `json:"created_at"`
}

type DedupMatch struct {
    ExistingCustomerID     string   `json:"existing_customer_id"`
    ExistingCustomerNumber string   `json:"existing_customer_number"`
    Score                  int      `json:"score"`           // 0-100
    MatchedFields          []string `json:"matched_fields"`  // e.g., ["aadhaar_masked", "dob"]
    Recommendation         string   `json:"recommendation"`  // EXACT, PROBABLE, POSSIBLE, NONE
}
```

#### 5.4.2 CustomerGetWorkflow I/O

```go
// ==========================================
// WF-13: CustomerGetWorkflow
// ==========================================

type CustomerGetInput struct {
    LookupType     string   `json:"lookup_type"`      // BY_ID, BY_NUMBER
    CustomerID     string   `json:"customer_id,omitempty"`
    CustomerNumber string   `json:"customer_number,omitempty"`
    IncludeSections []string `json:"include_sections"` // [], ["all"], ["address","contact"]
}

type CustomerGetOutput struct {
    CustomerID          string               `json:"customer_id"`
    CustomerNumber      string               `json:"customer_number"`
    Identity            CustomerIdentityOut  `json:"identity"`
    Documents           DocumentRefsOut      `json:"documents"`
    Flags               CustomerFlagsOut     `json:"flags"`
    Version             int64                `json:"version"`

    // Optional sections — populated only if requested
    Addresses           []AddressOut         `json:"addresses,omitempty"`
    Contacts            []ContactOut         `json:"contacts,omitempty"`
    Employment          *EmploymentOut       `json:"employment,omitempty"`
    BankAccounts        []BankAccountOut     `json:"bank_accounts,omitempty"`
    PaymentInstruments  []PaymentInstrumentOut `json:"payment_instruments,omitempty"`
    AdditionalInfo      *AdditionalInfoOut   `json:"additional_info,omitempty"`
    Preferences         []PreferenceOut      `json:"preferences,omitempty"`
    Roles               []RoleOut            `json:"roles,omitempty"`
}

type CustomerIdentityOut struct {
    FirstName          string `json:"first_name"`
    MiddleName         string `json:"middle_name,omitempty"`
    LastName           string `json:"last_name"`
    DOB                string `json:"date_of_birth"`
    Gender             string `json:"gender"`
    Nationality        string `json:"nationality"`
    CountryOfResidence string `json:"country_of_residence"`
    MaritalStatus      string `json:"marital_status,omitempty"`
    Salutation         string `json:"salutation,omitempty"`
    FatherName         string `json:"father_name,omitempty"`
    HusbandName        string `json:"husband_name,omitempty"`
    ProductType        string `json:"product_type"`
    Status             string `json:"status"`
    InsuredProposerSame bool  `json:"is_insured_proposer_same"`
}

type DocumentRefsOut struct {
    AadhaarMasked string `json:"aadhaar_masked,omitempty"`
    PANNumber     string `json:"pan_number,omitempty"`  // Masked: ****1234F
    EIAID         string `json:"eia_id,omitempty"`
    CKYCNumber    string `json:"ckyc_number,omitempty"`
    GCIFId        string `json:"gcif_id,omitempty"`
}

type CustomerFlagsOut struct {
    KYCStatus  string `json:"kyc_status"`
    KYCLevel   string `json:"kyc_level,omitempty"`
    AMLStatus  string `json:"aml_status"`
    FraudFlag  string `json:"fraud_flag"`
}

type BankAccountOut struct {
    ID            string `json:"id"`
    AccountMasked string `json:"account_masked"` // ****1234 — NEVER full account
    IFSCCode      string `json:"ifsc_code"`
    BankName      string `json:"bank_name"`
    BranchName    string `json:"branch_name,omitempty"`
    AccountType   string `json:"account_type"`
    Purpose       string `json:"purpose"`
    IsPrimary     bool   `json:"is_primary"`
    IsActive      bool   `json:"is_active"`
}
```

#### 5.4.3 CustomerUpdateFlagWorkflow I/O

```go
// ==========================================
// WF-04: CustomerUpdateFlagWorkflow
// ==========================================

type CustomerUpdateFlagInput struct {
    CustomerID    string `json:"customer_id"`
    FlagType      string `json:"flag_type"`       // KYC, AML, FRAUD
    SourceEventID string `json:"source_event_id"` // Idempotency from caller

    // KYC-specific
    KYCStatus     string `json:"kyc_status,omitempty"`  // NOT_STARTED, IN_PROGRESS, VERIFIED, FAILED, EXPIRED
    KYCLevel      string `json:"kyc_level,omitempty"`   // LOW, HIGH

    // AML-specific
    AMLStatus     string `json:"aml_status,omitempty"`  // NOT_CHECKED, CLEAR, FLAGGED, BLOCKED

    // Fraud-specific
    FraudFlag     string `json:"fraud_flag,omitempty"`  // NONE, SUSPICIOUS, CONFIRMED
}

type CustomerUpdateFlagOutput struct {
    CustomerID    string `json:"customer_id"`
    FlagType      string `json:"flag_type"`
    PreviousValue string `json:"previous_value"`
    NewValue      string `json:"new_value"`
    UpdatedAt     string `json:"updated_at"`
}
```

#### 5.4.4 Action-Based Workflow Pattern (example: CustomerAddressWorkflow)

```go
// ==========================================
// WF-05: CustomerAddressWorkflow (action-based pattern)
// All entity-level workflows follow this pattern.
// ==========================================

type CustomerAddressInput struct {
    Action     string         `json:"action"`      // CREATE, UPDATE, GET
    CustomerID string         `json:"customer_id"`

    // For CREATE/UPDATE
    Address    *AddressInput  `json:"address,omitempty"`

    // For UPDATE
    AddressID  string         `json:"address_id,omitempty"`
    Reason     string         `json:"reason,omitempty"`
    ApprovedBy string         `json:"approved_by,omitempty"`

    // For GET
    ActiveOnly bool           `json:"active_only,omitempty"`
    AddrType   string         `json:"address_type,omitempty"` // filter
}

type CustomerAddressOutput struct {
    Action    string       `json:"action"`
    Address   *AddressOut  `json:"address,omitempty"`    // For CREATE/UPDATE
    Addresses []AddressOut `json:"addresses,omitempty"`  // For GET
}

type AddressOut struct {
    ID          string `json:"id"`
    AddressType string `json:"address_type"`
    Line1       string `json:"line1"`
    Line2       string `json:"line2,omitempty"`
    Village     string `json:"village,omitempty"`
    Mandal      string `json:"mandal,omitempty"`
    City        string `json:"city"`
    District    string `json:"district"`
    State       string `json:"state"`
    Country     string `json:"country"`
    PinCode     string `json:"pincode"`
    Version     int    `json:"version"`
    IsActive    bool   `json:"is_active"`
    EffectiveFrom string `json:"effective_from"`
    EffectiveTo   string `json:"effective_to,omitempty"`
}
```

#### 5.4.5 CustomerRoleWorkflow I/O

```go
// ==========================================
// WF-12: CustomerRoleWorkflow
// ==========================================

type CustomerRoleInput struct {
    Action     string `json:"action"` // ADD, GET, DEACTIVATE
    CustomerID string `json:"customer_id"`

    // For ADD
    RoleType        string  `json:"role_type,omitempty"`
    PolicyID        string  `json:"policy_id,omitempty"`
    EffectiveFrom   string  `json:"effective_from,omitempty"`
    Relationship    string  `json:"relationship,omitempty"`
    SharePercentage float64 `json:"share_percentage,omitempty"`

    // For GET
    ActiveOnly bool   `json:"active_only,omitempty"`
    FilterRole string `json:"filter_role,omitempty"`

    // For DEACTIVATE
    RoleID string `json:"role_id,omitempty"`
    Reason string `json:"reason,omitempty"`
}

type CustomerRoleOutput struct {
    Action string    `json:"action"`
    Role   *RoleOut  `json:"role,omitempty"`   // For ADD/DEACTIVATE
    Roles  []RoleOut `json:"roles,omitempty"`  // For GET
}

type RoleOut struct {
    ID              string  `json:"id"`
    CustomerID      string  `json:"customer_id"`
    RoleType        string  `json:"role_type"`
    PolicyID        string  `json:"policy_id"`
    EffectiveFrom   string  `json:"effective_from"`
    EffectiveTo     string  `json:"effective_to,omitempty"`
    IsActive        bool    `json:"is_active"`
    Relationship    string  `json:"relationship,omitempty"`
    SharePercentage float64 `json:"share_percentage,omitempty"`
}
```

### 5.5 Workflow Implementation Examples

#### 5.5.1 CustomerCreateWorkflow (multi-activity)

```go
package workflow

import (
    "time"
    "go.temporal.io/sdk/temporal"
    "go.temporal.io/sdk/workflow"
)

// CustomerCreateWorkflow orchestrates: dedup check → atomic create
func CustomerCreateWorkflow(ctx workflow.Context, input CustomerCreateInput) (*CustomerCreateOutput, error) {
    logger := workflow.GetLogger(ctx)
    logger.Info("CustomerCreateWorkflow started", "idempotency_key", input.IdempotencyKey)

    // Activity options for dedup (advisory — short timeout, errors swallowed)
    dedupCtx := workflow.WithActivityOptions(ctx, workflow.ActivityOptions{
        StartToCloseTimeout: 5 * time.Second,
        RetryPolicy: &temporal.RetryPolicy{
            InitialInterval:    time.Second,
            BackoffCoefficient: 2.0,
            MaximumAttempts:    2,
        },
    })

    // Step 1: Advisory dedup check (errors swallowed — BR-CUST-007)
    var dedupResult DedupOutput
    dedupErr := workflow.ExecuteActivity(dedupCtx, "RunDeduplicationCheck", DedupInput{
        FirstName:     input.Identity.FirstName,
        LastName:      input.Identity.LastName,
        DOB:           input.Identity.DOB,
        AadhaarMasked: safeAadhaar(input.Documents),
        PANNumber:     safePAN(input.Documents),
    }).Get(ctx, &dedupResult)
    if dedupErr != nil {
        logger.Warn("Dedup check failed — proceeding with create", "error", dedupErr)
        dedupResult = DedupOutput{} // empty — no warnings
    }

    // Activity options for create (strict — must succeed)
    createCtx := workflow.WithActivityOptions(ctx, workflow.ActivityOptions{
        StartToCloseTimeout: 10 * time.Second,
        RetryPolicy: &temporal.RetryPolicy{
            InitialInterval:    time.Second,
            BackoffCoefficient: 2.0,
            MaximumAttempts:    3,
            NonRetryableErrorTypes: []string{"VALIDATION_ERROR"},
        },
    })

    // Step 2: Atomic create
    var createResult CustomerCreateOutput
    err := workflow.ExecuteActivity(createCtx, "CreateCustomer", input).Get(ctx, &createResult)
    if err != nil {
        logger.Error("CreateCustomer failed", "error", err)
        return nil, err
    }

    // Attach dedup warnings to output
    createResult.DedupWarnings = dedupResult.Matches

    logger.Info("CustomerCreateWorkflow completed",
        "customer_id", createResult.CustomerID,
        "customer_number", createResult.CustomerNumber,
        "dedup_warnings", len(createResult.DedupWarnings))
    return &createResult, nil
}
```

#### 5.5.2 CustomerGetWorkflow (single-activity pass-through)

```go
// CustomerGetWorkflow is a thin pass-through for read operations
func CustomerGetWorkflow(ctx workflow.Context, input CustomerGetInput) (*CustomerGetOutput, error) {
    actCtx := workflow.WithActivityOptions(ctx, workflow.ActivityOptions{
        StartToCloseTimeout: 5 * time.Second,
        RetryPolicy: &temporal.RetryPolicy{
            InitialInterval:    500 * time.Millisecond,
            BackoffCoefficient: 2.0,
            MaximumAttempts:    3,
        },
    })

    var result CustomerGetOutput

    switch input.LookupType {
    case "BY_ID":
        err := workflow.ExecuteActivity(actCtx, "GetCustomerByID", input).Get(ctx, &result)
        return &result, err
    case "BY_NUMBER":
        err := workflow.ExecuteActivity(actCtx, "GetCustomerByNumber", input).Get(ctx, &result)
        return &result, err
    default:
        return nil, temporal.NewApplicationError("invalid lookup_type", "VALIDATION_ERROR", nil)
    }
}
```

#### 5.5.3 CustomerUpdateFlagWorkflow (dispatcher pattern)

```go
// CustomerUpdateFlagWorkflow dispatches to the correct flag activity based on flag_type
func CustomerUpdateFlagWorkflow(ctx workflow.Context, input CustomerUpdateFlagInput) (*CustomerUpdateFlagOutput, error) {
    actCtx := workflow.WithActivityOptions(ctx, workflow.ActivityOptions{
        StartToCloseTimeout: 5 * time.Second,
        RetryPolicy: &temporal.RetryPolicy{
            InitialInterval:    2 * time.Second,
            BackoffCoefficient: 2.0,
            MaximumAttempts:    5,
            NonRetryableErrorTypes: []string{"INVALID_STATE_TRANSITION"},
        },
    })

    var result CustomerUpdateFlagOutput

    switch input.FlagType {
    case "KYC":
        err := workflow.ExecuteActivity(actCtx, "UpdateKYCStatus", input).Get(ctx, &result)
        return &result, err
    case "AML":
        err := workflow.ExecuteActivity(actCtx, "UpdateAMLStatus", input).Get(ctx, &result)
        return &result, err
    case "FRAUD":
        err := workflow.ExecuteActivity(actCtx, "UpdateFraudFlag", input).Get(ctx, &result)
        return &result, err
    default:
        return nil, temporal.NewApplicationError("invalid flag_type", "VALIDATION_ERROR", nil)
    }
}
```

#### 5.5.4 CustomerAddressWorkflow (action-based pattern)

```go
// CustomerAddressWorkflow handles CREATE, UPDATE, GET for addresses
// All entity-level workflows follow this same action-based pattern
func CustomerAddressWorkflow(ctx workflow.Context, input CustomerAddressInput) (*CustomerAddressOutput, error) {
    writeCtx := workflow.WithActivityOptions(ctx, workflow.ActivityOptions{
        StartToCloseTimeout: 5 * time.Second,
        RetryPolicy: &temporal.RetryPolicy{
            InitialInterval:    time.Second,
            BackoffCoefficient: 2.0,
            MaximumAttempts:    3,
        },
    })

    readCtx := workflow.WithActivityOptions(ctx, workflow.ActivityOptions{
        StartToCloseTimeout: 5 * time.Second,
        RetryPolicy: &temporal.RetryPolicy{
            InitialInterval:    500 * time.Millisecond,
            BackoffCoefficient: 2.0,
            MaximumAttempts:    3,
        },
    })

    var output CustomerAddressOutput
    output.Action = input.Action

    switch input.Action {
    case "CREATE":
        var addr AddressOut
        err := workflow.ExecuteActivity(writeCtx, "CreateAddress", input).Get(ctx, &addr)
        output.Address = &addr
        return &output, err

    case "UPDATE":
        var addr AddressOut
        err := workflow.ExecuteActivity(writeCtx, "UpdateAddress", input).Get(ctx, &addr)
        output.Address = &addr
        return &output, err

    case "GET":
        var addrs []AddressOut
        err := workflow.ExecuteActivity(readCtx, "GetAddresses", input).Get(ctx, &addrs)
        output.Addresses = addrs
        return &output, err

    default:
        return nil, temporal.NewApplicationError("invalid action", "VALIDATION_ERROR", nil)
    }
}
```

### 5.6 Worker Configuration

```go
package main

import (
    "log"
    "go.temporal.io/sdk/client"
    "go.temporal.io/sdk/worker"
)

const TaskQueue = "customer-tq"

func main() {
    // Create Temporal client
    c, err := client.Dial(client.Options{
        HostPort:  "temporal:7233",
        Namespace: "insurance",
    })
    if err != nil {
        log.Fatalln("Unable to create Temporal client:", err)
    }
    defer c.Close()

    // Create worker
    w := worker.New(c, TaskQueue, worker.Options{
        MaxConcurrentActivityExecutionSize:     200, // High: read-heavy service
        MaxConcurrentWorkflowTaskExecutionSize: 100, // Thin workflows — low overhead per WF
        MaxConcurrentActivityTaskPollers:       10,
        MaxConcurrentWorkflowTaskPollers:       5,
    })

    // ==========================================
    // Register Workflows (17 total)
    // ==========================================

    // Write workflows
    w.RegisterWorkflow(CustomerCreateWorkflow)              // WF-01
    w.RegisterWorkflow(CustomerUpdateIdentityWorkflow)      // WF-02
    w.RegisterWorkflow(CustomerUpdateDocRefsWorkflow)       // WF-03
    w.RegisterWorkflow(CustomerUpdateFlagWorkflow)          // WF-04
    w.RegisterWorkflow(CustomerAddressWorkflow)             // WF-05
    w.RegisterWorkflow(CustomerContactWorkflow)             // WF-06
    w.RegisterWorkflow(CustomerEmploymentWorkflow)          // WF-07
    w.RegisterWorkflow(CustomerBankAccountWorkflow)         // WF-08
    w.RegisterWorkflow(CustomerPaymentInstrumentWorkflow)   // WF-09
    w.RegisterWorkflow(CustomerPreferenceWorkflow)          // WF-10
    w.RegisterWorkflow(CustomerAdditionalInfoWorkflow)      // WF-11
    w.RegisterWorkflow(CustomerRoleWorkflow)                // WF-12

    // Read workflows
    w.RegisterWorkflow(CustomerGetWorkflow)                 // WF-13
    w.RegisterWorkflow(CustomerSearchWorkflow)              // WF-14
    w.RegisterWorkflow(CustomerExistsCheckWorkflow)         // WF-15
    w.RegisterWorkflow(CustomerBulkLookupWorkflow)          // WF-16
    w.RegisterWorkflow(CustomerDeduplicationWorkflow)       // WF-17

    // ==========================================
    // Register Activities (34 total)
    // ==========================================

    // Activities are methods on a struct that holds DB pool
    customerActivities := &CustomerActivities{
        db: initDBPool(), // pgx pool
    }

    w.RegisterActivity(customerActivities.CreateCustomer)              // A-01
    w.RegisterActivity(customerActivities.GetCustomerByID)             // A-02
    w.RegisterActivity(customerActivities.GetCustomerByNumber)         // A-03
    w.RegisterActivity(customerActivities.SearchCustomers)             // A-04
    w.RegisterActivity(customerActivities.CheckCustomerExists)         // A-05
    w.RegisterActivity(customerActivities.BulkLookupCustomers)         // A-06
    w.RegisterActivity(customerActivities.UpdateCustomerIdentity)      // A-07
    w.RegisterActivity(customerActivities.UpdateDocumentRefs)          // A-08
    w.RegisterActivity(customerActivities.UpdateKYCStatus)             // A-09
    w.RegisterActivity(customerActivities.UpdateAMLStatus)             // A-10
    w.RegisterActivity(customerActivities.UpdateFraudFlag)             // A-11
    w.RegisterActivity(customerActivities.CreateAddress)               // A-12
    w.RegisterActivity(customerActivities.GetAddresses)                // A-13
    w.RegisterActivity(customerActivities.UpdateAddress)               // A-14
    w.RegisterActivity(customerActivities.CreateContact)               // A-15
    w.RegisterActivity(customerActivities.GetContacts)                 // A-16
    w.RegisterActivity(customerActivities.UpdateContact)               // A-17
    w.RegisterActivity(customerActivities.CreateEmployment)            // A-18
    w.RegisterActivity(customerActivities.GetEmployment)               // A-19
    w.RegisterActivity(customerActivities.UpdateEmployment)            // A-20
    w.RegisterActivity(customerActivities.CreateBankAccount)           // A-21
    w.RegisterActivity(customerActivities.GetBankAccounts)             // A-22
    w.RegisterActivity(customerActivities.UpdateBankAccount)           // A-23
    w.RegisterActivity(customerActivities.CreatePaymentInstrument)     // A-24
    w.RegisterActivity(customerActivities.GetPaymentInstruments)       // A-25
    w.RegisterActivity(customerActivities.UpdatePaymentInstrument)     // A-26
    w.RegisterActivity(customerActivities.GetPreferences)              // A-27
    w.RegisterActivity(customerActivities.UpdatePreferences)           // A-28
    w.RegisterActivity(customerActivities.UpdateAdditionalInfo)        // A-29
    w.RegisterActivity(customerActivities.GetAdditionalInfo)           // A-30
    w.RegisterActivity(customerActivities.AddCustomerRole)             // A-31
    w.RegisterActivity(customerActivities.GetCustomerRoles)            // A-32
    w.RegisterActivity(customerActivities.DeactivateCustomerRole)      // A-33
    w.RegisterActivity(customerActivities.RunDeduplicationCheck)       // A-34

    // Start worker
    log.Println("Starting customer-service worker on task queue:", TaskQueue)
    err = w.Run(worker.InterruptCh())
    if err != nil {
        log.Fatalln("Unable to start worker:", err)
    }
}
```

### 5.7 How Callers Invoke — Sequence Diagram

```
Onboarding Service (CO&M)                Customer Service Worker
═══════════════════════════               ═══════════════════════
        │                                          │
        │  ExecuteChildWorkflow(                    │
        │    WorkflowID: "customer-create-abc123",  │
        │    TaskQueue: "customer-tq",              │
        │    Workflow: "CustomerCreateWorkflow",     │
        │    Input: CustomerCreateInput{...}        │
        │  )                                       │
        │ ─────────────────────────────────────────►│
        │                                          │
        │                          ┌───────────────┤  CustomerCreateWorkflow starts
        │                          │               │
        │                          │  Step 1: ExecuteActivity("RunDeduplicationCheck")
        │                          │  ── advisory, errors swallowed ──
        │                          │  Result: DedupOutput{Matches: [...]}
        │                          │               │
        │                          │  Step 2: ExecuteActivity("CreateCustomer")
        │                          │  ── atomic DB insert ──
        │                          │  Result: CustomerCreateOutput{
        │                          │    CustomerID: "uuid-v7",
        │                          │    CustomerNumber: "1-00000042",
        │                          │  }
        │                          │               │
        │                          └───────────────┤  Workflow completes (~100ms)
        │                                          │
        │◄─────────────────────────────────────────│
        │  Result: CustomerCreateOutput{           │
        │    CustomerID: "uuid-v7",                │
        │    CustomerNumber: "1-00000042",          │
        │    DedupWarnings: [{score:85, ...}],     │
        │  }                                       │
        │                                          │
        │  (Onboarding WF continues with           │
        │   next step: KYC verification...)        │
        │                                          │
```

---

## 6. Non-Functional Requirements

### NFR-CUST-001: Performance

| Metric                               | Target                                   |
| ------------------------------------ | ---------------------------------------- |
| CustomerCreateWorkflow (with dedup)  | < 150ms p95 (includes workflow overhead) |
| CustomerGetWorkflow (identity only)  | < 15ms p95                               |
| CustomerGetWorkflow (full profile)   | < 60ms p95                               |
| CustomerSearchWorkflow (text search) | < 250ms p95                              |
| CustomerUpdateIdentityWorkflow       | < 40ms p95                               |
| CustomerUpdateFlagWorkflow           | < 30ms p95                               |
| CustomerDeduplicationWorkflow        | < 250ms p95                              |

### NFR-CUST-002: Concurrency

| Config                                 | Value | Rationale                                   |
| -------------------------------------- | ----- | ------------------------------------------- |
| MaxConcurrentActivityExecutionSize     | 200   | High — read-heavy service                   |
| MaxConcurrentWorkflowTaskExecutionSize | 100   | Thin workflows — low CPU/memory per WF task |
| MaxConcurrentActivityTaskPollers       | 10    | Sufficient for 200 concurrent activities    |
| MaxConcurrentWorkflowTaskPollers       | 5     | Thin workflows resolve in ms                |
| WorkerActivitiesPerSecond              | 1000  | Rate limit to protect DB                    |
| PostgreSQL connection pool size        | 50    | Shared across all concurrent activities     |

### NFR-CUST-003: Security

- Bank account numbers encrypted at rest (AES-256)
- PAN numbers encrypted at rest
- Full Aadhaar NEVER stored (validation rejects 12-digit input)
- All read activities return masked bank accounts (\*\*\*\*last4)
- No public REST endpoints — access only via Temporal task queue
- Worker-to-Temporal mTLS in production

### NFR-CUST-004: Data Retention

- Customer master data: retained indefinitely while customer is active
- Address history: retained 10 years minimum (FS_AT_009)
- Deduplication results: retained 10 years
- Soft-delete only — no physical deletes

### NFR-CUST-005: Idempotency

| Operation                     | Idempotency Mechanism                                                               |
| ----------------------------- | ----------------------------------------------------------------------------------- |
| CustomerCreateWorkflow        | Workflow ID: `customer-create-{idempotency_key}` — Temporal rejects duplicate start |
| CustomerUpdateFlagWorkflow    | Workflow ID: `customer-flag-{type}-{cust_id}-{source_event_id}`                     |
| CustomerUpdateDocRefsWorkflow | Workflow ID: `customer-docs-{cust_id}-{source_event_id}`                            |
| All update workflows          | Optimistic locking via version field at activity level                              |
| Read workflows                | Naturally idempotent (no side effects)                                              |

---

## 7. Assumptions and Constraints

### Assumptions

| #   | Assumption                                                                                                                                                                                                                    |
| --- | ----------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| A1  | Customer Service is the ONLY writer to customer_db. No other service has direct DB access.                                                                                                                                    |
| A2  | All callers interact via Temporal workflows on customer-tq using `ExecuteWorkflow` or `ExecuteChildWorkflow`. No direct activity execution from outside the service.                                                          |
| A3  | Customer Service owns thin service workflows (execution containers) but does NOT own business orchestration workflows. All business logic (onboarding sequencing, approval routing, maker-checker) lives in calling services. |
| A4  | KYC verification, AML screening, and fraud detection are performed by dedicated external services. Customer Service only stores their verdict flags via CustomerUpdateFlagWorkflow.                                           |
| A5  | Deduplication logic (match rules, thresholds) is configurable via database tables — no code changes needed for rule adjustments.                                                                                              |
| A6  | DOB is immutable after creation. Only correctable through a formal process outside the normal maintenance flow (medical board, PLI Directorate approval).                                                                     |
| A7  | Customer Maintenance Service (name change, address change with approval workflows) is a separate microservice that calls Customer Service workflows for the actual data mutation.                                             |
| A8  | Customer Onboarding orchestration (channel routing, KYC sequencing, AML check, approval flow) is a separate microservice that calls CustomerCreateWorkflow to create the customer record.                                     |

### Constraints

| #   | Constraint                                                                                                         |
| --- | ------------------------------------------------------------------------------------------------------------------ |
| C1  | Full Aadhaar storage prohibited by regulation (Aadhaar Act 2016, Section 29)                                       |
| C2  | Audit logs retained minimum 10 years (FS_AT_009)                                                                   |
| C3  | Sensitive data (PAN, bank account) encrypted at rest per RBI/IRDAI guidelines                                      |
| C4  | Customer number sequences must be gap-free under normal operation (regulatory requirement for number traceability) |

---

## 8. Open Issues / Gaps Requiring Clarification

| #       | Issue                                                                                                                 | Impact                                                                                                                                       | Resolution Needed From |
| ------- | --------------------------------------------------------------------------------------------------------------------- | -------------------------------------------------------------------------------------------------------------------------------------------- | ---------------------- |
| GAP-001 | Maximum SA limits per product not explicitly stated in SRS — references "POLI Rules 2011"                             | Impacts Portfolio Service, not this service. But customer_master may need a max_sa_limit field if it's per-customer rather than per-product. | PLI Directorate        |
| GAP-002 | PLI eligibility (government employees only?) vs RPLI (rural public) — not clearly defined as customer-level attribute | May need customer_type or employment_type field to drive eligibility in Portfolio Service                                                    | PLI Directorate        |
| GAP-003 | HUF co-parcener members (up to 7) — are they full customer records or just metadata?                                  | Impacts whether CustomerRoleWorkflow creates 7 separate customer_ids or stores them as JSON array in additional_info                         | Architecture Team      |
| GAP-004 | GCIF integration timeline unknown. "Once the service is available." No API spec.                                      | gcif_id field is nullable placeholder. No integration work now.                                                                              | DoP IT                 |
| GAP-005 | Bulk upload template for corporate employee policies — file format, mandatory columns, duplicate handling             | Affects CustomerBulkLookupWorkflow and potential BulkCreateCustomers workflow (not yet defined)                                              | DoP                    |

---

## 9. Traceability Matrix

| Requirement | SRS Source IDs                      | Business Rules           | Workflow       | Activities                                                                  |
| ----------- | ----------------------------------- | ------------------------ | -------------- | --------------------------------------------------------------------------- |
| FR-CUST-001 | FS_NB_002, FS_NB_021, FS_NB_063     | BR-CUST-006              | WF-01          | CreateCustomer                                                              |
| FR-CUST-002 | FS_NB_001, FS_NB_003, FS_NB_004     | BR-CUST-007              | WF-01          | RunDeduplicationCheck → CreateCustomer                                      |
| FR-CUST-003 | FS_NB_003, Wireframe                | BR-CUST-001              | WF-01, WF-13   | CreateCustomer, GetCustomerByID                                             |
| FR-CUST-004 | FS_AD_003, FS_PAN_001, FS_NB_022    | BR-CUST-003, BR-CUST-004 | WF-03          | UpdateDocumentRefs                                                          |
| FR-CUST-005 | FS_NB_019, FS_NB_016, FS_NB_033     | BR-CUST-010              | WF-04          | UpdateKYCStatus / UpdateAMLStatus / UpdateFraudFlag                         |
| FR-CUST-006 | FS_NB_003, FS_NB_006                | BR-CUST-002, BR-CUST-009 | WF-05          | CreateAddress, GetAddresses, UpdateAddress                                  |
| FR-CUST-007 | FS_NB_003                           | BR-CUST-001              | WF-06          | CreateContact, GetContacts, UpdateContact                                   |
| FR-CUST-008 | FS_NB_003, FS_NB_064                | BR-CUST-001              | WF-07          | CreateEmployment, GetEmployment, UpdateEmployment                           |
| FR-CUST-009 | FS_NB_012, FS_NB_013                | BR-CUST-004              | WF-08          | CreateBankAccount, GetBankAccounts, UpdateBankAccount                       |
| FR-CUST-010 | FS_NB_013, FS_NB_025                | BR-CUST-001              | WF-09          | CreatePaymentInstrument, GetPaymentInstruments, UpdatePaymentInstrument     |
| FR-CUST-011 | FS_NB_011, FS_NB_015, FS_NB_047-049 | —                        | WF-12          | AddCustomerRole, GetCustomerRoles, DeactivateCustomerRole                   |
| FR-CUST-012 | Wireframe                           | —                        | WF-11          | UpdateAdditionalInfo, GetAdditionalInfo                                     |
| FR-CUST-013 | FS_NB_040, FS_DL_003                | —                        | WF-10          | GetPreferences, UpdatePreferences                                           |
| FR-CUST-014 | FS_NB_004, FS_NB_061, FS_PAN_003    | BR-CUST-007              | WF-17          | RunDeduplicationCheck                                                       |
| FR-CUST-015 | Internal                            | —                        | WF-13          | GetCustomerByID                                                             |
| FR-CUST-016 | Internal                            | —                        | WF-13          | GetCustomerByNumber                                                         |
| FR-CUST-017 | Internal                            | —                        | WF-14          | SearchCustomers                                                             |
| FR-CUST-018 | Internal                            | —                        | WF-15          | CheckCustomerExists                                                         |
| FR-CUST-019 | Internal                            | —                        | WF-16          | BulkLookupCustomers                                                         |
| FR-CUST-020 | FS_CSC_004, GAP-009                 | BR-CUST-005, BR-CUST-008 | WF-02          | UpdateCustomerIdentity                                                      |
| FR-CUST-021 | FS_CSC_004, FS_NB_006               | BR-CUST-002, BR-CUST-009 | WF-05          | UpdateAddress                                                               |
| FR-CUST-022 | FS_CSC_004                          | BR-CUST-001              | WF-06/07/08/09 | UpdateContact, UpdateBankAccount, UpdateEmployment, UpdatePaymentInstrument |
| FR-CUST-023 | FS_NB_011, FS_CSC_004               | —                        | WF-12          | AddCustomerRole, GetCustomerRoles, DeactivateCustomerRole                   |

---

## 10. Service Boundary Summary

```
                    ┌──────────────────────────────────┐
                    │       CUSTOMER SERVICE             │
                    │       (this document)              │
                    │                                    │
                    │  DOES:                             │
                    │  ✓ Generate customer_id            │
                    │  ✓ Validate field formats          │
                    │  ✓ Insert data into DB             │
                    │  ✓ Read data from DB               │
                    │  ✓ Dedup check (advisory)          │
                    │  ✓ Store flags set by others       │
                    │  ✓ Version addresses on update     │
                    │  ✓ Encrypt sensitive fields        │
                    │  ✓ Own thin service workflows      │
                    │    (execution containers, not      │
                    │     business orchestration)        │
                    │                                    │
                    │  DOES NOT:                         │
                    │  ✗ Own business orchestration WFs  │
                    │  ✗ Call external APIs (UIDAI etc)  │
                    │  ✗ Make business decisions          │
                    │  ✗ Enforce eligibility rules        │
                    │  ✗ Run approval workflows           │
                    │  ✗ Orchestrate onboarding           │
                    │  ✗ Expose REST/gRPC endpoints       │
                    │  ✗ Send notifications               │
                    │  ✗ Compute KYC/AML status           │
                    │  ✗ Use signals/timers/child WFs     │
                    └──────────────────────────────────┘

  ┌──────────────┐  ┌──────────────────┐  ┌───────────────┐
  │ Customer     │  │ Customer         │  │ Customer      │
  │ Onboarding   │  │ Maintenance      │  │ Portfolio     │
  │ Service      │  │ Service          │  │ Service       │
  │              │  │                  │  │               │
  │ Orchestrates │  │ Name change WF   │  │ Aggregate SA  │
  │ new customer │  │ Address chg WF   │  │ Eligibility   │
  │ creation     │  │ Nominee upd WF   │  │ Event-driven  │
  │ across KYC,  │  │ Maker-checker    │  │ Reconciliation│
  │ AML, policy  │  │ approval         │  │               │
  │              │  │                  │  │               │
  │ CALLS ──────►│  │ CALLS ──────────►│  │ CALLS ───────►│
  │ CustomerCreate│ │ CustomerAddress  │  │ CustomerGet   │
  │ Workflow      │ │ Workflow etc     │  │ Workflow      │
  └──────────────┘  └──────────────────┘  └───────────────┘
```
