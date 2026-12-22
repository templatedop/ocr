# Form 121 / UIN — Customer Portal Backend Implementation Plan

Target service: `customer-service` (this repo, gitlab `pli-customer-core`, gateway-exposed as `/becrmpliportal`).
Source doc: `understanding document V2 TDS.md` (Income Tax Act 2025 changes for PLI/RPLI), and `PLI_RPLI_TDS_Approach_Document.docx` (cross-system approach).

---

## 0-A. Amendment — reconciliation with the notified Form No. 121 (migration 037)

> **This section overrides §0 decision 5, §6.3 and §6.4 below, and the field
> list in §5, wherever they differ.** Everything else in this document stands.

Sections §0–§8 were written against the 15G/15H-era understanding. Reading them
against the gazetted **Form No. 121 (rule 211)** surfaced two structural
mismatches and a large field gap.

**1. Uniqueness is per declaration, not per customer/PAN per tax year.**
Part A fields 11, 11(a) and 11(b) — *"Details of Form No. 121 other than this
form filed during the tax year"* — exist precisely because a declarant may file
several declarations in one tax year, typically one per nature of income
(field 9) or one per deductor. The two partial unique indexes
(`uq_uin_registry_customer_taxyear`, `uq_uin_registry_pan_taxyear`) made the
second filing impossible and are dropped, replaced by
`uq_uin_registry_request` on `request_id`. The customer_id/PAN cross-check is
retained as an advisory `uin_registry.cid_mismatch_flag`; a PAN whose existing
UIN belongs to a *different* `customer_id` still blocks at initiation.

**Schema vs. policy — deliberate split.** Dropping the indexes does *not* mean
the API accepts multiple filings. DOP's rule is **one Form 121 per PAN per tax
year**, and it is enforced in the handler (`GetExistingByPANAndTaxYear` → 409),
not by a constraint. The schema models what the notified form permits; the
handler applies what this deductor accepts. Keeping them separate means the
policy can change without a migration, and the DB never has to be reshaped if
DOP later allows one declaration per nature of income.

Rejected, withdrawn, failed and expired declarations are excluded from that
check, so a declarant can always correct and refile.

This also settles Part A fields 11(a)/11(b): a non-zero prior count refers to
Form 121s filed with **other deductors** during the tax year — precisely what
Note 6 describes — not to earlier filings with DOP, of which there is at most
one.

**2. The UIN is allotted per quarter (Note 8).** The deductor must allot a UIN
to every Form 121 *received during a quarter* and report it in the TDS
statement for that same quarter. `quarter` is derived from
`declaration_received_date` (Part B field 18), never from `NOW()`.
**The sequence stays annual.** The notified 26-character UIN encodes only the
tax year, so resetting the sequence per quarter would compose Q1 #7 and Q2 #7
into the same string — a primary-key collision. `tds.sequenceresetsannually`
remains `true`; the quarter is a reporting attribute only. **The UIN format is
unchanged.**

**3. Full field capture.** Part A fields 1, 2, 4, 5, 5(a), 6, 7, 9, 11(a),
11(b), 12 and 14, plus Part B fields 1–7, 11 and 18 and both verification
blocks, are now persisted. Field 12 (`aggregate_declared_income`) and `quarter`
are `GENERATED` columns — never write them. Field 14 lives in
`customer_core.form_121_prior_itr` (≤ 2 rows). Part B 1–7 live in
`customer_core.form_121_deductor`, keyed on TAN.

**4. `assessed_to_tax` and `last_assessment_year` are deprecated.** They are
15G/15H fields with no Form 121 equivalent, superseded by Part A field 14.
Retained nullable for pre-037 rows; not populated on new declarations.

**5. Notes 9 and 11 are now enforced** at the approval gate
(`Form121Handler.checkAcceptance` → `domain.CheckForm121Acceptance`).

Both Notes are independent grounds for refusal and both are always evaluated;
a refusal from either always wins. Where a Note cannot be evaluated, the
function returns a sentinel that the handler logs and allows through, rather
than failing closed:

| Sentinel | Cause | Status |
|---|---|---|
| `domain.ErrNote9NotComputable` | Note 9 needs the tax on the declarant's estimated total income. This service has no tax engine. | **Open item** — DOP to supply the computation or the figure. |
| `domain.ErrNote11NotConfigured` | `tds.basicexemptionlimit` is unset or `0`. It is `0` in every config file today. | **Open item** — DOP/Finance to supply the ceiling per tax year. |

Until both are closed, neither Note actually refuses anything; the gate logs a
warning on every approval. Populating `tds.basicexemptionlimit` alone activates
Note 11.

---

## 0. Confirmed design basis

These points were confirmed after the Understanding Document was written and
**override it where they differ**. They are stated up front because two of them
reverse what that document says.

| # | Decision | Consequence |
|---|---|---|
| 1 | **The UIN is customer-specific.** Not per agent, not per policy. | One active UIN per customer per tax year. Policies reach it through `policy_customer_mapping`. |
| 2 | **This backend creates the UIN.** | Full generation logic lives here: sequence allocation, composition, validation, persistence. |
| 3 | **Nothing comes from McCamish.** No integration, no inbound feed, no data migration. | There is no McCamish client, no external call in the issuance path, and no legacy UIN load. The sequence starts from zero. |
| 4 | **The TAN is supplied by the frontend** on the Form 121 request. | The TAN is request data, not config. It must be validated server-side against an allowlist before it can enter a UIN — see §2 and §6.2. |
| 5 | **The PAN is also a uniqueness key, checked before issuance.** One PAN → one UIN per tax year, enforced alongside the customer_id rule in decision 1. | `uin_registry` gains a `pan_number` column and a second partial unique index. Issuance checks both customer_id and PAN before allocating — see §6.4. |

> The Understanding Document states *"UIN will be generated at Infosys McCamish
> system at the time of Form 121 submission."* Per decision 2 and 3 above, that
> is **no longer the design**. This service is the issuer and the system of
> record for UINs. Worth reconciling formally with DOP, since the BRD Q&A
> recorded the opposite — see Open Item 1 in §11.

The practical effect of decision 3 is that this build has **no external
blocking dependency**. The only outstanding input is DOP's TAN value (§11).

> **Scoping note.** Of the four requirements in the Understanding Document, only
> two touch this repo:
>
> | Req | Change | In this repo? |
> |---|---|---|
> | Req_001 | 194D → 393, Agent Commission | **No** — PMACS owns the Agent Payout Extract. Nothing here emits a TDS section code. |
> | Req_002 | 194DA → 393 + threshold `>= 1,00,000` → `> 1,00,000` | **No** — VPAS owns the Policy Payout Extract; TDS calculation lives in `bepliclaims` (`handler/claims_client.go` only calls `/claims/claims-processing/calculate-bonus`). |
> | Req_003 | Form 15G/15H → Form No. 121 | **Partially** — no `15G`/`15H` string exists anywhere in this repo today (verified by grep across `*.go` and `*.sql`). There is nothing to rename; the work is introducing Form 121 as a first-class artefact. |
> | Req_004 | UIN generation and linkage | **Yes** — the substantive build. |
>
> Req_001, Req_002 and the Req_003 rename need separate change requests against
> PMACS, VPAS and `bepliclaims`. They cannot be delivered from this repo.

---

## 1. Scope

- Customer initiates a Form 121 declaration in the portal for a tax year.
- Customer supplies declaration data (PAN, estimated income, declaration flags) and uploads the signed form.
- The request runs the standard NFS workflow (data entry → QC → approval), reusing the existing signal set.
- On approval, this service **generates** the 26-character UIN, stores it against the customer and PAN for that tax year, and returns it.
- A repeat submission by the same customer with the same PAN in the same tax year **reuses** the existing UIN. A submission where customer_id and PAN disagree with what's already on file is **rejected** — see §6.4/§6.5.
- Read APIs expose a customer's UIN, and the UIN applicable to a policy (resolved via the customer who holds it) for PSWD to place on sanctioned letters.

Out of scope for this pass:

- Sanctioned-letter templates (Maturity Settlement, Surrender Acceptance, etc.) — generated by PSWD. This service exposes the UIN by API; PSWD consumes it.
- Payout extract changes (PMACS/VPAS).
- The DDO-wise UIN report — format unconfirmed. §10 shows the read model supports it without schema change.

---

## 2. Config (`configs/config.*.yaml`)

One new block, following the existing `policymgmt` / `beimscollections` pattern (see `config.dev.yaml` ~lines 99–121):

```yaml
# TDS / Form 121 reference data. This service is the UIN system of record.
tds:
  # TANs this service will accept from the frontend. A TAN not on this list is
  # rejected at the handler — see the note below. DOP to supply the value(s).
  allowedtans:
    - "<DOP TAN — pending confirmation>"
  # Whether the UIN sequence restarts each tax year (see §6.3).
  sequenceresetsannually: true
```

> **The TAN arrives from the frontend, so it must be validated server-side.**
> The TAN becomes the last 10 characters of the UIN, and the UIN is the primary
> key of a statutory compliance record. A value that reaches the database
> straight from a client request is a value an attacker — or a misconfigured
> build of the frontend — controls. Accepting it unchecked would let arbitrary
> TANs be minted into UINs that are then reported to CPC-TDS, and because the
> UIN is a primary key the bad rows cannot simply be corrected in place.
>
> The design therefore accepts the TAN from the request as instructed, but
> validates it against `tds.allowedtans` before composing the UIN, rejecting
> anything not on the list with `400`. This costs one config entry and keeps the
> frontend contract exactly as specified.
>
> `allowedtans` is a list rather than a single value because it is not yet
> confirmed whether DOP uses one TAN nationally or one per DDO/circle. The
> Understanding Document says the TAN is *"unique and fixed for DOP for all the
> applicable policies and commission"*, which reads as a single national TAN —
> in which case the frontend is passing a constant and the list has one entry.
> If per-DDO TANs turn out to exist, add them to the list; no schema or code
> change is needed either way. See Open Item 2 in §11.

There is deliberately **no** external service block — nothing is called during
issuance.

---

## 3. Database — migration `035_form121_uin.sql`

Latest existing migration is `034_customer_document_photo_supersede.sql`, so this is `035`. Follow the two-section structure of `030_bank_detail_nfs.sql`: enum extensions **outside** a transaction, tables inside `BEGIN/COMMIT`, `SET search_path TO customer_core, public`.

> **Pre-build check — schema name is inconsistent in the existing migration set.**
> `018_create_nfs_schema.sql` creates the enums and `service_request` in schema
> **`nfs`** (`CREATE TYPE nfs.request_type_enum`, `CREATE TABLE nfs.service_request`),
> and `022` alters `nfs.request_type_enum`. But `030_bank_detail_nfs.sql` alters
> **`customer_core.request_type_enum`**, and all Go repo code reads and writes
> `customer_core.*`. No migration in the repo renames `nfs` → `customer_core`,
> so that rename happened outside the migration set.
>
> Confirm against the target database before writing 035:
> ```sql
> SELECT data_type, udt_schema, udt_name
> FROM information_schema.columns
> WHERE table_name = 'service_request'
>   AND column_name IN ('request_type','status');
> ```
> The DDL below assumes `customer_core`, matching 030 and the Go code.

### 3.1 Section 1 — enum extensions (run outside a transaction)

```sql
ALTER TYPE customer_core.request_type_enum   ADD VALUE IF NOT EXISTS 'FORM_121_DECLARATION';
ALTER TYPE customer_core.document_type_enum  ADD VALUE IF NOT EXISTS 'FORM_121_DECLARATION';
ALTER TYPE customer_core.document_type_enum  ADD VALUE IF NOT EXISTS 'PAN_CARD';
```

The journey needs no new statuses — it uses the existing
`CREATED → DATA_ENTRY_IN_PROGRESS → PENDING_QC → PENDING_APPROVAL → COMPLETED`
path, exactly as `BANK_DETAIL_CHANGE` does.

### 3.2 Section 2 — tables

**`customer_core.uin_sequence`** — the allocator. This service owns UIN numbering, so this table is core, not incidental. Same shape as `ticket_sequence` (`repo/postgres/service_request.go:73`).

```sql
CREATE TABLE IF NOT EXISTS customer_core.uin_sequence (
    tax_year        VARCHAR(6) NOT NULL PRIMARY KEY,
    sequence_value  BIGINT     NOT NULL DEFAULT 0,
    updated_at      TIMESTAMP  NOT NULL DEFAULT NOW(),
    CONSTRAINT uin_sequence_max CHECK (sequence_value <= 999999999)
);
```

The `CHECK` matters: the sequence component is 9 digits, so the 1,000,000,000th
UIN in a tax year cannot be represented. Better to fail loudly at the database
than to silently truncate into a duplicate. See §6.3 on capacity.

**`customer_core.uin_registry`** — system of record for issued UINs. One active
row per customer per tax year, **and** one active row per PAN per tax year —
both keys are enforced (decision 5, §0). A customer_id and a PAN must always
point at the same UIN for a tax year; if they don't, that is a duplicate-CID
signal, not something the issuance path resolves silently — see §6.4.

```sql
CREATE TABLE IF NOT EXISTS customer_core.uin_registry (
    uin              VARCHAR(26) NOT NULL PRIMARY KEY,
    customer_id      BIGINT      NOT NULL,   -- matches nfs.customer_id domain (BIGINT)
    pan_number       VARCHAR(10) NOT NULL,   -- second uniqueness key, alongside customer_id
    tax_year         VARCHAR(6)  NOT NULL,   -- e.g. '202627'
    sequence_number  VARCHAR(10) NOT NULL,   -- 'D' + 9 digits
    tan              VARCHAR(10) NOT NULL,   -- TAN in force at issuance
    request_id       UUID,                   -- service_request.request_id is UUID
    issued_at        TIMESTAMP   NOT NULL DEFAULT NOW(),
    valid_from       DATE        NOT NULL,   -- 1 Apr of tax year
    valid_to         DATE        NOT NULL,   -- 31 Mar of following year
    is_active        BOOLEAN     NOT NULL DEFAULT TRUE,
    created_at       TIMESTAMP   NOT NULL DEFAULT NOW(),
    updated_at       TIMESTAMP   NOT NULL DEFAULT NOW(),
    created_by       VARCHAR(64) NOT NULL,
    updated_by       VARCHAR(64),
    version          INT         NOT NULL DEFAULT 1
);

-- Enforces "one UIN per customer per tax year" at the database level.
CREATE UNIQUE INDEX IF NOT EXISTS uq_uin_registry_customer_taxyear
    ON customer_core.uin_registry (customer_id, tax_year)
    WHERE is_active = TRUE;

-- Enforces "one UIN per PAN per tax year" at the database level.
CREATE UNIQUE INDEX IF NOT EXISTS uq_uin_registry_pan_taxyear
    ON customer_core.uin_registry (pan_number, tax_year)
    WHERE is_active = TRUE;

CREATE INDEX IF NOT EXISTS idx_uin_registry_customer
    ON customer_core.uin_registry (customer_id, is_active);
CREATE INDEX IF NOT EXISTS idx_uin_registry_pan
    ON customer_core.uin_registry (pan_number, is_active);
CREATE INDEX IF NOT EXISTS idx_uin_registry_taxyear
    ON customer_core.uin_registry (tax_year, is_active);
```

The two partial unique indexes make the financial-year reuse rule (§6.4) a
database guarantee rather than an application convention — two concurrent
submissions by one customer, or two submissions carrying the same PAN, cannot
each produce their own UIN. They're also what turns a duplicate-CID situation
into a hard `23505` instead of a silently-created second UIN — see §6.4.

**`customer_core.form_121_declaration`** — request detail table, mirroring `bank_detail_change_detail` (migration 030).

```sql
CREATE TABLE IF NOT EXISTS customer_core.form_121_declaration (
    declaration_id        UUID        NOT NULL PRIMARY KEY DEFAULT gen_random_uuid(),
    request_id            UUID        NOT NULL UNIQUE,
    customer_id           BIGINT      NOT NULL,
    tax_year              VARCHAR(6)  NOT NULL,
    pan_number            VARCHAR(10) NOT NULL,
    -- TAN captured (and allowlist-validated) at initiation. Persisted here
    -- because the UIN is not composed until approval, which may be days later
    -- and happens in a Temporal activity with no access to the original request.
    tan                   VARCHAR(10) NOT NULL,
    declarant_type        VARCHAR(20) NOT NULL
                          CHECK (declarant_type IN ('POLICY_HOLDER','AGENT')),
    -- Declaration content (Part A of the BRD). Rules unchanged from 15G/15H.
    estimated_total_income   NUMERIC(15,2),
    estimated_income_of_decl NUMERIC(15,2),
    assessed_to_tax          BOOLEAN NOT NULL DEFAULT FALSE,
    last_assessment_year     VARCHAR(9),
    declaration_accepted     BOOLEAN NOT NULL DEFAULT FALSE,
    -- Outcome (NULL until approval)
    uin                   VARCHAR(26) REFERENCES customer_core.uin_registry(uin),
    submitted_at          TIMESTAMP,
    created_at            TIMESTAMP   NOT NULL DEFAULT NOW(),
    updated_at            TIMESTAMP   NOT NULL DEFAULT NOW(),
    created_by            VARCHAR(64) NOT NULL,
    updated_by            VARCHAR(64),
    version               INT         NOT NULL DEFAULT 1,
    deleted_at            TIMESTAMP
);

CREATE INDEX IF NOT EXISTS idx_form121_customer_taxyear
    ON customer_core.form_121_declaration (customer_id, tax_year);
```

---

## 4. Domain — `core/domain/form_121.go`

New file, following the annotated style of `core/domain/bank_detail_change_detail.go`.

```go
package domain

// UINRegistry is an issued UIN. One active row per customer per tax year,
// and one active row per PAN per tax year — both keys hold simultaneously
// (decision 5, §0). This service is the system of record — UINs are
// generated here (§6).
type UINRegistry struct {
    UIN            string    `json:"uin"             db:"uin"`
    CustomerID     int64     `json:"customer_id"     db:"customer_id"`
    PANNumber      string    `json:"pan_number"      db:"pan_number"`
    TaxYear        string    `json:"tax_year"        db:"tax_year"`
    SequenceNumber string    `json:"sequence_number" db:"sequence_number"`
    TAN            string    `json:"tan"             db:"tan"`
    RequestID      *string   `json:"request_id,omitempty" db:"request_id"`
    IssuedAt       time.Time `json:"issued_at"       db:"issued_at"`
    ValidFrom      time.Time `json:"valid_from"      db:"valid_from"`
    ValidTo        time.Time `json:"valid_to"        db:"valid_to"`
    IsActive       bool      `json:"is_active"       db:"is_active"`
    // ... standard audit columns
}

// Form121Declaration is the per-request declaration detail.
type Form121Declaration struct {
    DeclarationID string  `json:"declaration_id" db:"declaration_id"`
    RequestID     string  `json:"request_id"     db:"request_id"`
    CustomerID    int64   `json:"customer_id"    db:"customer_id"`
    TaxYear       string  `json:"tax_year"       db:"tax_year"`
    PANNumber     string  `json:"pan_number"     db:"pan_number"`
    TAN           string  `json:"tan"            db:"tan"`
    DeclarantType string  `json:"declarant_type" db:"declarant_type"`
    UIN           *string `json:"uin,omitempty"  db:"uin"`
    // ... declaration fields
}
```

Tax-year helper in the same file, so repo and workflow can both use it without importing `handler`:

```go
// TaxYearFor returns the Indian tax year string for a date: FY 2026-27 → "202627".
// The financial year starts 1 April, so Jan–Mar belongs to the FY that began
// the previous April.
func TaxYearFor(t time.Time) string {
    y := t.Year()
    if int(t.Month()) < 4 {
        y--
    }
    return fmt.Sprintf("%d%02d", y, (y+1)%100)
}

// TaxYearBounds returns valid_from (1 Apr) and valid_to (31 Mar) for a tax year.
func TaxYearBounds(taxYear string) (time.Time, time.Time, error)
```

`TaxYearFor` deserves its own unit test (§9). The Jan–March boundary is the
classic bug in Indian FY code, and getting it wrong issues a UIN against the
wrong year — which then cannot be corrected by reissuing, because the unique
index will reuse the bad row.

---

## 5. Repository — `repo/postgres/form_121.go`

New `Form121Repository`, constructed as `NewForm121Repository(db *dblib.DB, cfg *config.Config)` to match every other repo in the package.

| Method | Purpose |
|---|---|
| `CreateForm121RequestWithDocs(ctx, sr, decl, docs) error` | Batched TX: `service_request` INSERT + `form_121_declaration` INSERT + document INSERTs + `audit_log` CREATED. Mirrors `BankDetailChangeRepository.CreateBankDetailRequestWithDocs()` (`repo/postgres/bank_detail.go:101`). Note there is no generic `CreateWithDetail` on `ServiceRequestRepository` — the existing methods are per-journey (`CreateWithAddressDetail`, `CreateWithNameDetail`). |
| `GetByRequestID(ctx, requestID) (*domain.Form121Declaration, error)` | Fetch declaration for a request. |
| `GetActiveUINByCustomer(ctx, customerID, taxYear) (*domain.UINRegistry, error)` | Reuse lookup by customer_id. Returns `nil, nil` when none exists. |
| `GetActiveUINByPAN(ctx, pan, taxYear) (*domain.UINRegistry, error)` | Reuse lookup by PAN. Returns `nil, nil` when none exists. Same shape as the customer lookup; the two are always called together in `IssueUIN` — see §6.4. |
| `NextSequence(ctx, tx, taxYear) (int64, error)` | Atomic allocation, `INSERT ... ON CONFLICT DO UPDATE ... RETURNING`, exactly as `GenerateTicketNumber` does. Must accept a caller-supplied `pgx.Tx` so it participates in the issuance transaction. |
| `IssueUIN(ctx, requestID) (*domain.UINRegistry, bool, error)` | The whole §6.4 transaction as one repo call. Takes only the request id — customer, PAN, tax year and TAN are read from the `form_121_declaration` row inside the transaction, so the activity cannot be invoked with parameters that disagree with the stored declaration. Returns the UIN and whether it was newly created. Returns `ErrDuplicateCID` (§6.4) if the customer-lookup and PAN-lookup disagree — this is not retried, it is surfaced. |
| `LinkUINToDeclaration(ctx, requestID, uin) error` | Sets `form_121_declaration.uin`, batched with the `audit_log` write. |
| `GetUINByPolicy(ctx, policyNumber, taxYear) (*domain.UINRegistry, error)` | Joins `policy_customer_mapping` → `uin_registry` on `customer_id`. |

Putting the full issuance transaction behind a single `IssueUIN` repo method
(rather than orchestrating it from the activity) keeps the check-allocate-insert
sequence in one place with one transaction boundary, which is what makes the
concurrency guarantee in §6.4 hold.

`GetUINByPolicy` query:

```sql
SELECT u.*
FROM customer_core.uin_registry u
JOIN customer_core.policy_customer_mapping m ON m.customer_id = u.customer_id
WHERE m.policy_number = $1
  AND m.is_active = TRUE
  AND u.is_active  = TRUE
  AND u.tax_year   = $2
```

---

## 6. UIN generation

### 6.1 Composition

26 characters, three parts, per Notification No. 01/CPC (TDS)/2026:

| Part | Length | Rule | Example |
|---|---|---|---|
| Sequence number | 10 | `'D'` + 9 zero-padded digits | `D000000123` |
| Tax year | 6 | FY start year + 2-digit end year | `202627` |
| TAN of payer | 10 | Client-supplied, validated against `tds.allowedtans` (§6.2) | `ABCD12345E` |

→ `D000000123202627ABCD12345E`

```go
// activities/uin.go
var uinPattern = regexp.MustCompile(`^D\d{9}\d{6}[A-Z]{4}\d{5}[A-Z]$`)

func ComposeUIN(seq int64, taxYear, tan string) (string, error) {
    if seq < 1 || seq > 999999999 {
        return "", fmt.Errorf("uin sequence out of range: %d", seq)
    }
    uin := fmt.Sprintf("D%09d%s%s", seq, taxYear, strings.ToUpper(tan))
    if !uinPattern.MatchString(uin) {
        return "", fmt.Errorf("composed uin failed validation: %q", uin)
    }
    return uin, nil
}
```

Validate after composing, not just on input. The TAN arrives from the client and
the tax year from a helper; a malformed value in either silently produces a
structurally invalid UIN that then becomes a primary key. Validating the
composed result is the last line of defence.

### 6.2 TAN validation

Because the TAN is client-supplied (decision 4, §0), it passes two checks before
it can reach `ComposeUIN`:

```go
// activities/uin.go
var tanPattern = regexp.MustCompile(`^[A-Z]{4}\d{5}[A-Z]$`)

// ValidateTAN checks structural validity and membership of the configured
// allowlist. Both are required: the pattern alone would accept any well-formed
// TAN belonging to some other deductor entirely.
func ValidateTAN(tan string, allowed []string) (string, error) {
    t := strings.ToUpper(strings.TrimSpace(tan))
    if !tanPattern.MatchString(t) {
        return "", fmt.Errorf("tan is not a valid TAN format")
    }
    for _, a := range allowed {
        if t == strings.ToUpper(a) {
            return t, nil
        }
    }
    return "", fmt.Errorf("tan is not an accepted deductor TAN")
}
```

Both checks matter, and for different reasons. The pattern check rejects
malformed input. The allowlist check rejects *well-formed but wrong* input —
a valid-looking TAN belonging to a different deductor would pass the regex
happily and produce a structurally perfect UIN attributing the deduction to the
wrong entity. That is the failure mode worth guarding against, and only the
allowlist catches it.

Validation runs in the handler, so a bad TAN is a `400` before any request or
workflow is created — not a failure discovered at the approval stage after the
customer has already been through data entry and QC.

The validated TAN is persisted on the `uin_registry` row, so a later change to
`allowedtans` does not retroactively invalidate UINs already issued.

### 6.3 Sequence scope and capacity

`uin_sequence` is keyed by tax year, so numbering restarts each year
(`sequenceresetsannually: true`). This is a genuine ambiguity in the
notification, which does not state whether the sequence is annual or perpetual.

Annual reset is the safer default: it keeps the 9-digit component well clear of
its ceiling indefinitely, and the tax-year component already makes the full UIN
unique across years, so `D000000001202627…` and `D000000001202728…` cannot
collide. If DOP later confirms a perpetual sequence, switch the table to a single
row and set the config flag false — no change to `uin_registry`.

Capacity either way is 999,999,999 per tax year against a PLI/RPLI customer base
several orders of magnitude smaller, so the ceiling is not a practical concern.
The `CHECK` constraint exists to catch a runaway loop, not real volume.

### 6.4 Issuance and the financial-year reuse rule

The rule is: *one UIN per customer per PAN, valid for the entire financial year
for which Form 121 is submitted* (decision 5, §0). Customer_id and PAN are both
checked, and both must agree, before a UIN is reused or issued:

```
BEGIN
  byCustomer := SELECT * FROM uin_registry
                WHERE customer_id = $1 AND tax_year = $3 AND is_active
                FOR UPDATE
  byPAN       := SELECT * FROM uin_registry
                WHERE pan_number = $2 AND tax_year = $3 AND is_active
                FOR UPDATE

  CASE
    byCustomer == nil AND byPAN == nil:
        seq := NextSequence(tx, taxYear)              -- atomic, same TX
        uin := ComposeUIN(seq, taxYear, decl.TAN)      -- TAN read from form_121_declaration,
                                                        -- allowlist-validated at initiation (§6.2)
        INSERT INTO uin_registry (...)                 -- may raise 23505 on either unique index
        LinkUINToDeclaration(requestID, uin)
        COMMIT; RETURN (uin, created=true)

    byCustomer != nil AND byPAN != nil AND byCustomer.uin == byPAN.uin:
        -- normal reuse: same person resubmitting in the same tax year
        LinkUINToDeclaration(requestID, byCustomer.uin)
        COMMIT; RETURN (byCustomer.uin, created=false)

    ELSE:
        -- customer_id and PAN disagree about which UIN applies. Do NOT issue
        -- or reuse either row — this is a duplicate-CID signal, not a race.
        ROLLBACK; RETURN ErrDuplicateCID{CustomerID, PAN, byCustomer, byPAN}
  END
```

On `23505` from the INSERT branch (a concurrent submission won the race for the
*same* customer_id and PAN), re-read and reuse the winning row rather than
failing the request. That is the ordinary idempotent-retry path and is
unaffected by the change above — it only fires when both keys already point at
one row.

**The `ELSE` branch — duplicate CID, not a technical failure.** It fires in two
shapes: the PAN already has an active UIN under a *different* customer_id
(the common case — two customer profiles exist for the same person), or the
customer_id already has an active UIN under a *different* PAN (a data-entry
slip, or a genuine PAN correction that hasn't gone through profile update). In
either case the fix is not something this service can decide for itself — it
means there are two customer_id records that should be one, and this repo
already owns the resolution for that: the CID merge journey
(`/nfs/cid-merge/*`, `handler/customer_merge.go`). `IssueUIN` does not call it
automatically; it stops, and `ErrDuplicateCID` is surfaced up to the handler
(§8) as a `409` telling the customer/CSR to merge the duplicate customer_ids
before Form 121 can be completed, rather than silently picking one UIN or
minting a second. See §6.5.

This is the only place UINs are created. There is no other write path into
`uin_registry`.

### 6.5 Duplicate CID — surfacing the merge, with both customer_ids and any existing UIN named

The error message — both at the advisory check (§8, `InitiateForm121`) and
from `ErrDuplicateCID` inside the `IssueUIN` transaction (§6.4) — always names
**both** customer_ids involved and **any UIN already on file**, not a generic
"duplicate CID" notice. There are exactly two shapes, because the invariants
in §6.4 guarantee `byPAN` (when present) always belongs to a *different*
customer_id, and `byCustomer` (when present) is always under a *different*
PAN — if either matched, it wouldn't be a conflict:

- **PAN already claimed by another customer_id** (the common case — two
  customer_id records for one person):

  > `PAN ABCDE1234F is already linked to customer_id 789012 (existing UIN:
  > D000000123202627ABCD12345E) for tax year 202627, but this request was
  > submitted for customer_id 123456. These appear to be duplicate customer
  > records for the same person — merge customer_id 123456 and customer_id
  > 789012 via the CID merge journey (/nfs/cid-merge/*) before resubmitting
  > Form 121.`

- **This customer_id already has a UIN under a different PAN** (data-entry
  slip, or a genuine PAN correction that hasn't gone through profile update):

  > `customer_id 123456 already has an active UIN D000000045202627ABCD12345E
  > for tax year 202627, issued against a different PAN than the one
  > submitted now (FGHIJ6789K). Verify the PAN, or if customer_id 123456 has
  > a duplicate profile, merge the records via the CID merge journey
  > (/nfs/cid-merge/*) before resubmitting Form 121.`

**Where this surfaces.** `apierrors.AppError` in this codebase carries only
`Code` and `Message` (no structured extra fields — confirmed against every
existing usage in `handler/*.go`), so the detail above is the full `Message`
string, not a separate JSON field. Two paths reach it:

1. **`InitiateForm121` (§8)** runs the advisory, non-locking version of this
   check (`detectDuplicateCID` in `handler/form_121.go`) right after TAN/PAN
   validation and returns `409` with the message above *before* any
   `service_request` or workflow is created — the common case, since the
   conflict is usually already on file at initiation time.
2. **`IssueUIN` (§6.4)**, inside the locking transaction at approval time,
   catches the same conflict authoritatively (including the race where a
   second submission wins between initiation and approval). This comes back
   from the activity as a non-retryable Temporal error and the workflow's
   existing unhandled-error path marks the request `FAILED` with
   `ErrDuplicateCID.Error()` (same two message shapes) as the reason —
   visible via `GET /nfs/form-121/:request_id`, not as a synchronous response
   from `ApproveForm121` itself, because approval only signals the workflow;
   issuance runs asynchronously after that signal is sent.

The customer/CSR is directed to the existing merge flow, which already
supports PAN as a match key
(`GET /nfs/cid-merge/candidates?primary_customer_id=…&by=PAN`,
`handler/request.go`, `SearchMergeCandidatesRequest.By`) — this reuses dedup
infrastructure that predates this feature rather than inventing a parallel
one. Once the merge completes (`POST /nfs/cid-merge/:request_id/approve`),
the surviving customer_id has a single PAN, and resubmitting Form 121 hits the
normal `byCustomer == byPAN` reuse path in §6.4.

This service does not attempt to resolve the conflict itself — no auto-merge,
no "pick the older row" heuristic. Given the UIN is a statutory identifier
tied 1:1 to both a customer and a PAN, silently choosing one side of a data
conflict is worse than asking a human to fix the underlying duplicate.

---

## 7. Workflow and activities

### 7.1 `workflows/form_121_workflow.go`

`Form121DeclarationWorkflow(ctx, input Form121WorkflowInput) error`, modelled directly on `ManualBankDetailChangeWorkflow`:

1. `StoreWorkflowState` — persist `workflow_id` / `workflow_run_id` so handlers can signal.
2. Register `withdrawal_requested` signal channel (valid at any stage).
3. Data-entry stage — skipped for `ChannelCP` (documents captured at creation, `workflows/bank_detail_types.go:28`); otherwise `DATA_ENTRY_IN_PROGRESS` and await `data_entry_submitted`.
4. QC stage — `PENDING_QC`, await `qc_decision` (`FORWARD` | `SEND_BACK`); `SEND_BACK` returns to data entry.
5. Approval stage — `PENDING_APPROVAL`, await `approval_decision` (`APPROVE` | `REJECT`).
6. On `APPROVE` → `IssueUIN` activity → `COMPLETED`.
7. `markRequestFailed` in the deferred error handler, as every other workflow does.

No new signals, no new statuses — the constants in `workflows/address_change_workflow.go:441-457` cover this journey as-is.

Register in `bootstrap/bootstrapper.go` alongside the others:

```go
registry.RegisterWorkflow("Form121DeclarationWorkflow", workflows.Form121DeclarationWorkflow)
```

### 7.2 `activities/form_121_activities.go`

| Activity | Behaviour |
|---|---|
| `Form121UpdateStatus` | Status transition + `status_transition_history` + `audit_log`, using the shared `UpdateStatusInput` shape. |
| `IssueUIN` | Thin wrapper over `Form121Repository.IssueUIN`. **Idempotent by construction** — Temporal retries hit the reuse branch and return the same UIN rather than allocating a second one. This is why the reuse check lives inside the transaction rather than in the workflow. |
| `NotifyUINIssued` | SMS/email via `client/sms_client.go` / `client/email_client.go`. A *new* notification — the Understanding Document states no change to existing SMS/email content, so do not edit existing templates. Implemented in `activities/form_121_notify.go` + `form_121_notify_templates.go`; recipient rules, DLT text and the `tds.uinissuedsmstemplateid` gate are in `UIN_Generation.md` §4A. |

Register each with `w.RegisterActivity(acts.X)` in the bootstrapper's activity block (~line 219).

---

## 8. Handler — `handler/form_121.go`

New `Form121Handler` following `BankDetailHandler`: embed `*serverHandler.Base`, `SetPrefix("/v1").AddPrefix("")`, constructed via Uber FX and registered in `FxHandler` in `bootstrap/bootstrapper.go` with `fx.As(new(serverHandler.Handler))` and `fx.ResultTags(serverHandler.ServerControllersGroupTag)`.

```go
func (h *Form121Handler) Routes() []serverRoute.Route {
    return []serverRoute.Route{
        serverRoute.POST("/nfs/form-121/initiate",              h.InitiateForm121).Name("Initiate Form 121 Declaration"),
        serverRoute.POST("/nfs/form-121/:request_id/data-entry", h.SubmitForm121DataEntry).Name("Submit Form 121 Data Entry"),
        serverRoute.POST("/nfs/form-121/:request_id/qc",         h.QCForm121).Name("QC Form 121"),
        serverRoute.POST("/nfs/form-121/:request_id/approve",    h.ApproveForm121).Name("Approve Form 121"),
        serverRoute.GET ("/nfs/form-121/:request_id",            h.GetForm121).Name("Get Form 121 Declaration"),

        // UIN read model
        serverRoute.GET("/tds/uin/customer/:customer_id", h.GetCustomerUIN).Name("Get Customer UIN"),
        serverRoute.GET("/tds/uin/policy/:policy_number", h.GetPolicyUIN).Name("Get Policy UIN"),
    }
}
```

`GET /tds/uin/policy/:policy_number` is what PSWD calls when populating the UIN
placeholder on the six sanctioned letters. It resolves policy → customer → UIN,
which is the whole point of modelling the UIN customer-side.

Request DTOs in `handler/request.go` alongside the existing ones, with generated validators matching the `request_*_validator.go` convention:

```go
type InitiateForm121Request struct {
    CustomerID    int64  `json:"customer_id"    validate:"required"`
    TaxYear       string `json:"tax_year"       validate:"required,len=6"`
    PANNumber     string `json:"pan_number"     validate:"required,len=10"`
    DeclarantType string `json:"declarant_type" validate:"required,oneof=POLICY_HOLDER AGENT"`
    TAN           string `json:"tan"            validate:"required,len=10"`
    Channel       string `json:"channel"        validate:"required"`
    Declaration   bool   `json:"declaration"    validate:"required"`
}
```

`Declaration bool` with `validate:"required"` matches the existing convention in
`handler/request.go` (lines 152, 277), where the declaration checkbox must be
`true` to submit.

`TAN` carries the frontend-supplied value. The `len=10` struct tag is only a
shape check — `InitiateForm121` must additionally call `activities.ValidateTAN`
against `cfg.tds.allowedtans` (§6.2) and return `400` on failure, before any
service request or workflow is created. Do not rely on the struct tag alone: it
accepts any 10 characters, including a well-formed TAN belonging to another
deductor.

**Early duplicate-CID check at initiation.** The authoritative check is the
`FOR UPDATE` transaction in `IssueUIN` at approval time (§6.4) — that is what
actually prevents two UINs. But making the customer wait through data entry and
QC only to fail at approval is a poor experience for a conflict that is already
knowable at initiation. So `InitiateForm121` also calls
`Form121Repository.GetActiveUINByCustomer` and `GetActiveUINByPAN` (non-locking
reads) after the TAN check, and returns `409` with the message described in
§6.5 — naming both customer_ids and any UIN already on file — immediately if
they disagree, before any `service_request` row or workflow is created. This
is advisory, not a substitute for the §6.4 check — a second submission could
still race in between initiation and approval, which is exactly what the
transactional check at approval catches.

`ApproveForm121` itself does **not** return the duplicate-CID error
synchronously — approval only sends the `approval_decision` signal and returns
immediately (`resp.Form121ApproveResponse`, "UIN issuance in progress"); the
`IssueUIN` transaction runs asynchronously afterward, inside the workflow. If
it hits a conflict there, the workflow's existing unhandled-error path marks
the request `FAILED` with `ErrDuplicateCID.Error()` as the reason (see §6.5)
— callers must poll `GET /nfs/form-121/:request_id` to see it, the same way
they'd discover any other asynchronous workflow failure.

Responses in `handler/response/form_121.go`.

---

## 9. Testing

**Unit**

- `TaxYearFor` — 1 Apr 2026 → `202627`; 31 Mar 2027 → `202627`; 1 Jan 2027 → `202627`; 1 Apr 2027 → `202728`. The Jan–Mar cases are the ones that matter.
- `ComposeUIN` — correct 26-char output for a known sequence/year/TAN; rejects `seq = 0`, `seq > 999999999`, malformed TAN.
- `ValidateTAN` — accepts an allowlisted TAN; upcases lowercase input; rejects malformed input; **rejects a structurally valid TAN that is not on the allowlist**. That last case is the one that matters — it is the only test distinguishing the allowlist check from the regex.
- UIN pattern — rejects wrong length, missing `D` prefix, non-numeric sequence.

**Integration (real Postgres, as `main_tests/` does)**

- Concurrent `IssueUIN` for one customer/PAN/tax year → exactly one `uin_registry` row; both callers receive the same UIN; second call reports `created=false`.
- Retry of `IssueUIN` with the same request → same UIN, no new sequence consumed.
- Sequence isolation — issuance under `202627` and `202728` produce independent sequence values.
- **Same PAN, different customer_id** (duplicate CID) → `IssueUIN` returns `ErrDuplicateCID`; no row inserted; no sequence consumed; existing rows for either customer_id untouched.
- **Same customer_id, different PAN** → same `ErrDuplicateCID` outcome, other direction.
- `InitiateForm121` returns `409 DUPLICATE_CID_FOR_PAN` immediately when the advisory check (§8) finds a pre-existing mismatch, without creating a `service_request` row.
- `GetUINByPolicy` returns the UIN for every active policy of a customer holding one, and `nil` for a policy whose customer has not submitted Form 121.
- Full workflow: initiate → data entry → QC forward → approve → UIN present on the declaration, request `COMPLETED`.
- QC `SEND_BACK` → back to `DATA_ENTRY_IN_PROGRESS`, no UIN issued.
- Withdrawal at each stage → no UIN issued, no sequence consumed.
- Duplicate-CID case followed by a CID merge (`/nfs/cid-merge/*`) on the two customer_ids, then a resubmission → resolves to the normal reuse path, one UIN.

The "no UIN issued" negative cases matter as much as the positive ones — a UIN
issued against a rejected or withdrawn declaration, or against one side of an
unresolved duplicate CID, is a compliance problem, not just a bug.

---

## 10. Extension points left open

- **DDO-wise UIN report** (DOP has asked for one, format unconfirmed). `uin_registry` carries `issued_at`, `tax_year`, `request_id`, `created_by` and, since 056, `ddo_office_id` (indexed). That column is the DDO's own office from the betaxation deductor record, so the report groups on it directly. `service_request.office_id` was rejected as the DDO dimension because it is the servicing office, not the DDO's. See `UIN_Generation.md` §4B. UINs issued before 056 have `NULL` and need a backfill if the report must cover them.
- **Duplicate agent IDs for one individual** (Open Item 4 in the Understanding Document). Because the UIN is keyed on `customer_id` and not on an agent ID, this resolves itself — multiple agent profiles belonging to one customer share that customer's UIN automatically. A further argument for the customer-specific model.
- **Duplicate customer_id for one individual** (two CIDs, same PAN) is the mirror case, and does *not* resolve itself — §6.4/§6.5 deliberately refuse to pick a side. This is handled by routing through the existing CID merge journey rather than adding new merge logic to this feature.
- **UIN in payout extracts** (pending DOP/CEPT confirmation). Consumers read `GET /tds/uin/policy/:policy_number`; nothing here changes if the answer is yes.

---

## 11. Open items

| # | Item | Blocks | Owner |
|---|---|---|---|
| 1 | Formal sign-off that **this service**, not McCamish, issues UINs — the BRD Q&A records the opposite | Nothing technically; needs to be reconciled on paper before go-live | DOP + Infosys |
| 2 | DOP's TAN value(s), and whether there is one national TAN or one per DDO/circle | Populating `tds.allowedtans`; without it every submission is rejected by §6.2 validation | DOP |
| 3 | Tax-year format confirmation (`202627` assumed) | `TaxYearFor`, `uin_registry.tax_year` | DOP |
| 4 | Sequence annual-reset vs perpetual (§6.3) | `uin_sequence` shape; annual assumed | DOP |
| 5 | Whether the portal is a valid Form 121 submission channel, or whether submission is counter-only | The self-service journey in §7/§8 | DOP |
| 6 | Whether an agent submitting Form 121 exists as a customer record in this service | The `declarant_type = 'AGENT'` path | DOP |
| 7 | Exact CSR/customer-facing copy and workflow for the `409 DUPLICATE_CID_FOR_PAN` case (§6.5) — is the merge self-service, or does it require a CSR to run `/nfs/cid-merge/*`? | UX of the failure path in §8; not the technical mechanism, which is fixed | Business/DOP |

Only item 2 blocks a production go-live. Items 1, 5 and 6 are worth settling
early — item 5 in particular could invalidate the journey rather than just a
detail within it. Item 7 doesn't block build — the underlying CID merge
machinery already exists — but affects how the error is presented.

Item 2 is also worth confirming with the frontend team: if there is a single
national TAN, the frontend is passing a constant on every request, and it is
worth asking whether it should be sent at all rather than held server-side.
The design below works either way.

---

## 12. Suggested sequencing

1. Migration 035 + domain + repo + `TaxYearFor` / `ComposeUIN`, with unit tests.
2. `IssueUIN` transaction with the concurrency and retry integration tests. A placeholder TAN is fine here — the tests care about the transaction, not the value.
3. Workflow + activities + handler endpoints; full journey testable end-to-end.
4. Read endpoints handed to PSWD for the sanctioned letters.
5. Populate `tds.allowedtans` with the real value(s) once DOP confirms; re-verify a freshly issued UIN end-to-end.
6. UIN report once DOP confirms the format.

With no McCamish dependency, steps 1–4 are unblocked today and nothing in the
critical path waits on an external system.
