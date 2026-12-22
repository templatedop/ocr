# PMTGW Indent Creation — test payload matrix

```
POST https://test.cept.gov.in/besbi/v1/payments/indent/unified
Content-Type: application/json
X-API-Key: Yxh5640OPLaSjhurvkdyhG
```

Change `transaction_id` on every send — an indent is single-use and a reused id
will confuse the results. Ids below are pre-varied; add a suffix if you re-run.

| # | Varies | Tests | Expected |
|---|--------|-------|----------|
| T1 | — (doc §1 sample) | control | **201** (confirmed) |
| T2 | + top-level `pincode` | is `pincode` the 400? | ? |
| T3 | + `account_head: {}` | is empty object the 400? | ? |
| T4 | `app_params` raw numbers | do unquoted numbers bind? | ? |
| T5 | `app_params` numeric-only, quoted | "filter" fix | 201 |
| T6 | no `app_params` at all | "omit" fix (recommended) | 201 |
| T7 | `app_params` with text values | reproduces the 422 | **422** |
| T8 | full original payload | reproduces the 400 | **400** |
| T9 | populated `account_head` | does a real HOA split work? | 201 |
| T10 | production shape + fix applied | final validation | 201 |

---

## T1 — control (known good)

```json
{
  "application_id": 26,
  "transaction_id": "T1CTRL0001",
  "transaction_note": "Indent creation",
  "facility_id": "17102077",
  "user_id": "100000001",
  "app_params": { "beat_id": "5", "batch_id": "1234" },
  "product_id": "101",
  "amount": "5000",
  "gstbreakup": "NA",
  "authtype": "CUSTOM",
  "platform": "EXTERNAL",
  "network_address": "192.168.1.10",
  "gateway": "SBIEPAY",
  "payment_channel": "UPI",
  "payment_mode": "UPI"
}
```

## T2 — + top-level `pincode`

Our `dto.IndentCreateRequest` has a `pincode` field that is NOT in the §1
request table (the spec only has `pincode` inside `gateway_params`, SBIPOS-only).
If this returns 400, that field is the binding error.

```json
{
  "application_id": 26,
  "transaction_id": "T2PIN0001",
  "transaction_note": "Indent creation",
  "facility_id": "17102077",
  "user_id": "100000001",
  "app_params": { "beat_id": "5", "batch_id": "1234" },
  "product_id": "101",
  "amount": "5000",
  "gstbreakup": "NA",
  "authtype": "CUSTOM",
  "platform": "EXTERNAL",
  "network_address": "192.168.1.10",
  "gateway": "SBIEPAY",
  "payment_channel": "UPI",
  "payment_mode": "UPI",
  "pincode": "560001"
}
```

## T3 — + empty `account_head`

The frontend sends `"account_head": {}` on every call.

```json
{
  "application_id": 26,
  "transaction_id": "T3AH0001",
  "transaction_note": "Indent creation",
  "facility_id": "17102077",
  "user_id": "100000001",
  "app_params": { "beat_id": "5", "batch_id": "1234" },
  "product_id": "101",
  "account_head": {},
  "amount": "5000",
  "gstbreakup": "NA",
  "authtype": "CUSTOM",
  "platform": "EXTERNAL",
  "network_address": "192.168.1.10",
  "gateway": "SBIEPAY",
  "payment_channel": "UPI",
  "payment_mode": "UPI"
}
```

## T4 — `app_params` with RAW NUMBER values

What the frontend sends today (`office_id: Number(officeId)`). Distinguishes a
*binding* failure (type) from the *validation* failure T7 shows (content).

```json
{
  "application_id": 26,
  "transaction_id": "T4NUM0001",
  "transaction_note": "Indent creation",
  "facility_id": "17102077",
  "user_id": "100000001",
  "app_params": { "office_id": 17102077, "created_by": 100000001 },
  "product_id": "101",
  "amount": "5000",
  "gstbreakup": "NA",
  "authtype": "CUSTOM",
  "platform": "EXTERNAL",
  "network_address": "192.168.1.10",
  "gateway": "SBIEPAY",
  "payment_channel": "UPI",
  "payment_mode": "UPI"
}
```

## T5 — `app_params` numeric-only, quoted  (the "filter" fix)

```json
{
  "application_id": 26,
  "transaction_id": "T5FILT0001",
  "transaction_note": "Indent creation",
  "facility_id": "17102077",
  "user_id": "100000001",
  "app_params": { "office_id": "17102077", "created_by": "100000001" },
  "product_id": "101",
  "amount": "5000",
  "gstbreakup": "NA",
  "authtype": "CUSTOM",
  "platform": "EXTERNAL",
  "network_address": "192.168.1.10",
  "gateway": "SBIEPAY",
  "payment_channel": "UPI",
  "payment_mode": "UPI"
}
```

## T6 — no `app_params` at all  (the "omit" fix — recommended)

`app_params` is Optional per the doc, PMTGW never echoes it back, and
AuthorizeCollectionActivity reads the full map from our own
`payment_transaction` row instead. Nothing downstream needs the bank to hold it.

```json
{
  "application_id": 26,
  "transaction_id": "T6OMIT0001",
  "transaction_note": "Indent creation",
  "facility_id": "17102077",
  "user_id": "100000001",
  "product_id": "101",
  "amount": "5000",
  "gstbreakup": "NA",
  "authtype": "CUSTOM",
  "platform": "EXTERNAL",
  "network_address": "192.168.1.10",
  "gateway": "SBIEPAY",
  "payment_channel": "UPI",
  "payment_mode": "UPI"
}
```

## T7 — `app_params` with text values  (reproduces the 422)

Expect: `invalid value 'PLI' for app param key 'policy_type': must be numeric`.

```json
{
  "application_id": 26,
  "transaction_id": "T7TEXT0001",
  "transaction_note": "Indent creation",
  "facility_id": "17102077",
  "user_id": "100000001",
  "app_params": {
    "proposal_number": "PROP123456",
    "office_id": "17102077",
    "created_by": "100000001",
    "product_category": "ENDOWMENT",
    "policy_type": "PLI"
  },
  "product_id": "101",
  "amount": "5000",
  "gstbreakup": "NA",
  "authtype": "CUSTOM",
  "platform": "EXTERNAL",
  "network_address": "192.168.1.10",
  "gateway": "SBIEPAY",
  "payment_channel": "UPI",
  "payment_mode": "UPI"
}
```

## T8 — full original payload  (reproduces the 400)

```json
{
  "application_id": 26,
  "transaction_id": "T8FULL0001",
  "transaction_note": "PLI First Premium - PROP123456",
  "facility_id": "17102077",
  "user_id": "100000001",
  "app_params": {
    "proposal_number": "PROP123456",
    "office_id": 17102077,
    "created_by": 100000001,
    "product_category": "ENDOWMENT",
    "policy_type": "PLI"
  },
  "product_id": "101",
  "account_head": {},
  "amount": "5000",
  "gstbreakup": "NA",
  "authtype": "CUSTOM",
  "platform": "EXTERNAL",
  "network_address": "192.168.1.10",
  "gateway": "SBIEPAY",
  "payment_channel": "UPI",
  "payment_mode": "UPI",
  "pincode": "560001"
}
```

## T9 — populated `account_head`

Keys are 10-char HOA codes; values must sum to `amount`. Use real PLI heads if
you have them — these are the doc's samples.

```json
{
  "application_id": 26,
  "transaction_id": "T9HOA0001",
  "transaction_note": "Indent creation",
  "facility_id": "17102077",
  "user_id": "100000001",
  "product_id": "101",
  "account_head": { "1234567890": "4000", "2345678901": "1000" },
  "amount": "5000",
  "gstbreakup": "NA",
  "authtype": "CUSTOM",
  "platform": "EXTERNAL",
  "network_address": "192.168.1.10",
  "gateway": "SBIEPAY",
  "payment_channel": "UPI",
  "payment_mode": "UPI"
}
```

## T10 — production shape, fix applied

Real first-premium values, no `pincode`, no `app_params`. This is what the
corrected code should put on the wire. If T2 comes back 201, `pincode` can stay.

```json
{
  "application_id": 26,
  "transaction_id": "PROP123456PROD0001",
  "transaction_note": "PLI First Premium - PROP123456",
  "facility_id": "17102077",
  "user_id": "100000001",
  "product_id": "101",
  "amount": "5000",
  "gstbreakup": "NA",
  "authtype": "CUSTOM",
  "platform": "EXTERNAL",
  "network_address": "192.168.1.10",
  "gateway": "SBIEPAY",
  "payment_channel": "UPI",
  "payment_mode": "UPI"
}
```

---

## Follow-on: status check

Use the `indent_id` any 201 above returned. Do not poll this.

```
POST https://test.cept.gov.in/besbi/v1/payments/check-transaction-status/unified
```

```json
{
  "transaction_id": "T1CTRL0001",
  "indent_id": "<indent_id from the 201 response>"
}
```

## Reading the results

- **T2 = 400** → top-level `pincode` is the binding error. Remove it from
  `dto.IndentCreateRequest`'s outbound payload and from `buildIndentPayload`.
- **T3 = 400** → empty `account_head: {}` must be omitted, not sent empty.
  (`omitempty` does not fire for a non-nil empty map — the frontend must leave
  the key out.)
- **T4 = 400** → raw numbers fail to bind; values must be quoted strings.
- **T4 = 201** → numbers bind fine, so the 400 in T8 came from T2 or T3.
- **T5/T6 = 201** → either fix works; prefer T6 (omit).
- **T9 = 400/422** → `account_head` needs real registered HOA codes for app 26;
  ask the PG team which heads are mapped.
