# Testing the Aadhaar Address Change API (local)

Two-step flow:

1. `POST /v1/nfs/address-change/initiate` (auth_method = `AADHAAR`) → creates the request, resolves the customer's UID from the UIDAI vault, and triggers an Aadhaar OTP. Returns a `request_id`.
2. `POST /v1/nfs/address-change/{request_id}/verify-otp` → signals the Temporal workflow with the OTP; on success the address is updated from the UIDAI KYC response and the request is `COMPLETED`.

---

## Prerequisites

- **On the CEPT network / VPN.** `config.yaml` points the DB at `172.28.13.162:5432`, MinIO at `devminio.cept.gov.in`, and the Aadhaar flow calls `dopauth.indiapost.gov.in`. All must be reachable.
- **Go 1.26** + access to the private module host:
  ```
  go env -w GOPRIVATE=gitlab.cept.gov.in
  ```
  (git must have credentials for `gitlab.cept.gov.in`.)
- **Temporal running locally** on `127.0.0.1:7233`, namespace `default`. Easiest:
  ```
  temporal server start-dev --ip 127.0.0.1 --port 7233 --namespace default
  ```
  (UI at http://localhost:8233 — useful for watching the workflow.)
- **Customer 134 must have a `reference_key`** in `customer_core.customer_identity` linked to a valid Aadhaar, and an Aadhaar-registered mobile that can receive the OTP. Without a `reference_key` (i.e. eKYC not completed), the flow fails with `eKYC not done: customer not allowed to process the modification request through Aadhaar` (non-retryable).

## Run the service

```
cd D:\Deployed\CRM-PLI\crm-pliportal-backend
go build -o customer-service.exe .   # the committed .exe is stale (May 26)
customer-service.exe
```
The one process serves HTTP on `:8080` **and** runs the Temporal worker (task queue `customer-tq`).

Health check:
```
curl http://localhost:8080/healthzz
```

---

## Step 1 — Initiate (sends the OTP)

The initiate DTO uses `form:` tags (it also supports file upload for the manual path), so send **form-encoded**, not JSON. The saved Postman example uses a JSON body with a UUID `customer_id` — that will fail: `customer_id` must be an integer and won't bind from JSON.

```bash
curl -i -X POST http://localhost:8080/v1/nfs/address-change/initiate \
  -H "Content-Type: application/x-www-form-urlencoded" \
  --data-urlencode "customer_id=134" \
  --data-urlencode "policy_number=PLI-2024-001234" \
  --data-urlencode "auth_method=AADHAAR" \
  --data-urlencode "address_update_for=INSURED" \
  --data-urlencode "address_type=COMMUNICATION" \
  --data-urlencode "new_address_line1=123 MG Road" \
  --data-urlencode "new_address_line2=Near Central Park" \
  --data-urlencode "new_city=Bengaluru" \
  --data-urlencode "new_district=Bengaluru Urban" \
  --data-urlencode "new_state=Karnataka" \
  --data-urlencode "new_pincode=560001" \
  --data-urlencode "channel=Portal"
```

Notes:
- `auth_method=AADHAAR` is only accepted from `channel=Portal` or `Mobile`.
- `address_update_for` must be `INSURED` (other roles return 422).
- Address source depends on `address_type`:
  - `COMMUNICATION` (and `OFFICIAL`) → the `new_*` values from this payload are used as-is; OTP only authenticates.
  - `PERMANENT` → the `new_*` values are required by validation but are **overwritten by the UIDAI address** after OTP verification.

Success response (`otp_sent: true`) — grab `request_id`:
```json
{
  "data": {
    "request_id": "1c0dee00-3f5b-4b3c-8e6b-fe96760584d9",
    "ticket_number": "NFS-ANC-20260617-000001",
    "status": "CREATED",
    "auth_method": "AADHAAR",
    "otp_sent": true
  }
}
```

## Step 2 — Verify OTP

This endpoint takes a **JSON** body. `otp_code` is the real 6-digit OTP delivered to customer 134's Aadhaar-registered mobile. `txn_id` is optional (resolved server-side).

```bash
curl -i -X POST http://localhost:8080/v1/nfs/address-change/1c0dee00-3f5b-4b3c-8e6b-fe96760584d9/verify-otp \
  -H "Content-Type: application/json" \
  -d '{"otp_code":"847291"}'
```

Response is immediate (`IN_PROGRESS`); the workflow then verifies the OTP, writes the UIDAI address, and moves the request to `COMPLETED`. Watch it finish in the Temporal UI (http://localhost:8233) or re-query the request status.

---

## Common failures

| Symptom | Cause |
|---|---|
| `customer_id must be ... / required` | Sent JSON to initiate. Use form-encoded. |
| `eKYC not done: customer not allowed to process the modification request through Aadhaar` | Customer has no identity row or no `reference_key` in `customer_identity` (eKYC not completed). Non-retryable. |
| `RequestAadhaarOTP: resolve uid` / `otp-gen` errors | UIDAI host `dopauth.indiapost.gov.in` unreachable — check VPN. |
| `Aadhaar auto-approval not available from <ch>` | `channel` not `Portal`/`Mobile`. |
| connection refused on signal / no workflow | Temporal not running on `127.0.0.1:7233`, or worker (the service) not started. |
| `pending request exists: <ticket>` | A prior request for 134 is still open (duplicate check). Complete/withdraw it first. |
