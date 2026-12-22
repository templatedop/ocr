# Customer registration - Keycloak refusal shown to the customer

Living document for how a refusal from IDAM role management (and, through it,
Keycloak) at `POST /v1/customer/verify-otp` is captured and returned to the
customer portal. Frontend half: `plicustomerportal-frontend/docs/CUSTOMER_REGISTRATION.md`.

## Problem (2026-09-24)

`VerifyCustomerOTP` creates the Keycloak account by calling role management's
`CreatePLICustomerUser`. When that call was refused - the case seen is an
e-mail already registered to another user - the handler logged the reason and
answered the portal with a generic

    502 "could not create your portal login. Please try again in a few minutes"

so the customer was told to retry something that can never succeed, and the
actual reason (Keycloak's message) never left the server log.

## Sequence

0. **Pre-flight (2026-12-04):** Before calling role management, `VerifyCustomerOTP`
   calls `CustomerRepository.IsEmailRegisteredByAnotherCustomer`. This queries
   `customer_core.customer_contact` for any row where `contact_type = 'EMAIL'`,
   `LOWER(contact_value) = LOWER(<email>)`, `is_customer_registered = true`,
   `isactive = true`, and `customer_id <> <registering customer>`. If found, the
   handler returns **409** immediately with a customer-readable message:
   > *"This e-mail is already linked to another portal account. Please contact
   > your post office to update your registered e-mail address."*
   The OTP is left active. If the DB query fails it is logged as an error and
   execution continues — role management will catch a real duplicate regardless.
1. `RoleMgmtClient.CreatePLICustomerUser` posts to role management.
2. A refusal - HTTP non-2xx, **or** `success: false` inside a 200 - is returned
   as a typed `*RoleMgmtError{ StatusCode, Message, Body }`. `Message` is
   resolved by `CreatePLICustomerUserResponse.ResponseMessage`, in order:
   1. envelope `message` (unless it is just "Bad Request"),
   2. `error` - a string, or an object read through the keys
      `errorMessage` (Keycloak's own key, e.g. "User exists with same email"),
      `message`, `error_description`, `error`, `detail`,
   3. `data` - string or object, same keys,
   4. the raw body.
   Transport faults (network, unreadable body) are still plain errors.
3. `VerifyCustomerOTP` does `errors.As(err, &rmErr)` and answers
   `AppError{ Code, Message: rmErr.Message }` where `Code` is
   **409** when role management said 409 or the message matches
   `(?i)already|exist|duplicate|conflict`, else **422**. Anything that is not a
   `RoleMgmtError` keeps the 502 above.
4. The portal receives `{ status_code: 409, success: false, error: { code: 409,
   message: "<role management / Keycloak reason>" } }` and shows
   `error.message` on the OTP form.

The OTP is still left active on a refusal (unchanged), so a customer who fixes
the underlying problem does not need a new OTP.

## Contract change

`CreatePLICustomerUserResponse.Data` is now `json.RawMessage` (was `string`)
and an `Error json.RawMessage` field was added, because a refusal has been seen
carrying an object where success carries a string; a typed string made the
whole reply unparseable ("invalid response from role management service").
`DataText()` gives the old string view.

## Decisions

| Decision | Reason | Rejected alternative |
|---|---|---|
| Pass role management's message through verbatim | It is the only source of the real reason, and the wording ("User exists with same email") is customer-readable | A CRM-side canned message per detected case - would need every Keycloak wording enumerated up front |
| 409 for duplicates, 422 otherwise, 502 only for transport | The portal (and any caller) can tell "will not succeed on retry" from "try again later" | Keep 502 for everything - is what sent customers retrying |
| Detect duplicates by status **or** wording | Role management has been seen wrapping Keycloak's 409 in a 200 envelope | Status only |
| Check `customer_contact` before calling role management | Returns a clear CRM-owned message; avoids leaking Keycloak internals; `is_customer_registered = true` ensures only completed registrations block a new one | Rely on role management 409 alone — message is Keycloak-internal and was surfaced verbatim |

## Open item

The exact role-management body for the duplicate-e-mail case could not be
captured from the development VM (the host is not reachable from it). The
resolver above accepts every shape seen so far; when the real body is in hand,
add it here and, if it uses a key not in `errorMessageKeys`, add the key.

## File table

| File | Role |
|---|---|
| `client/rolemgmt_client.go` | `RoleMgmtError`, `ResponseMessage`, raw `Data`/`Error`, refusal detection |
| `handler/customer.go` | `roleMgmtRefusalCode`, `errors.As` branch in `VerifyCustomerOTP`; pre-flight `IsEmailRegisteredByAnotherCustomer` call |
| `repo/postgres/customer_repo.go` | `IsEmailRegisteredByAnotherCustomer` — queries `customer_contact` for a registered row with the same email on a different `customer_id` |
