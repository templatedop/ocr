# Portal Wrapper APIs (master data, bank master, taxation, PIS, SMS, e-mail)

Wrappers in `becrmpliportal` for the calls the PLI customer portal
(`plicustomerportal-frontend`) used to make **directly** to other services.
Frontend half: `plicustomerportal-frontend/docs/CRM_PORTAL_WRAPPER_APIS.md`.

| Wrapper (this service) | Upstream | Auth | Used by (frontend) |
|---|---|---|---|
| `GET /v1/offices/limited-details?pincode=&office-type=all&skip=0&limit=0` | `bemasterdata` `GET /v1/offices/limited-details` | Public, rate 20 | `getOfficesByPincode` (quote, purchase policy, indexing) |
| `GET /v1/offices/pincode-ho?pincode=` | `bemasterdata` `GET /v1/offices/pincode-ho` | Public, rate 20 | `getOfficeIdByPincode`, `resolveFullOfficeDetails`, NFS `getCpcOfficesByPincode` |
| `GET /v1/offices2/urban-rural?office-id=` | `bemasterdata` `GET /v1/offices2/urban-rural` | Public, rate 20 | `getOfficeUrbanRural` / `checkEligibility` |
| `GET /v1/cddo-bankmaster/:ifsc_code` | `bebankreconciliation` `GET /v1/cddo-bankmaster/{ifscCode}` | customer, rate 20 | `getBankByIfsc`, free-look and maturity IFSC lookups |
| `GET /v1/deductor/by-office?office_id=` | `betaxation` `GET /deductor/by-office` | customer | `getDeductorByOfficeId` (Form 121) |
| `GET /v1/advisor-emp-details/:employee_id` | `bepis` `GET /v1/advisor-emp-details/{id}` | customer | `validateEmployeeId` (billing change / pay recovery) |
| `POST /v1/sms-request` | `bemsggateway` `POST /v1/sms-request` | Public, rate 5 | `sendExistingCustomerSms` (guest-login pre-check) |
| `POST /v1/email-request` | `bemailgateway` `POST /v1/email-request` | Public, rate 10 | `sendPolicyIssuedEmail`, `sendPremiumReceiptEmail` |

The frontend wrote the IFSC call two ways (`{cleanIfsc}` and `{ifscCode}`).
They are the same endpoint, so there is one wrapper. It trims and upper-cases
the code itself.

## Decisions

- **Lookups mirror upstream paths and query names** (`office-type`,
  `office-id`, `office_id`). The frontend changed only the client and the `/v1`
  prefix. Its access policy already classified the office and IFSC paths as
  PUBLIC.
- **Lookups forward the caller's `Authorization` header** to the upstream.
  bebankreconciliation sits behind the IT 2.0 gateway and refuses anonymous
  calls. It answers HTTP 400 "You are not authorized to access this resource
  (Bad Request)", which the wrapper passes on as a 400. The portal used to call
  it directly with the customer's own token, so the wrapper forwards that same
  token instead of introducing a service identity. All portal callers of the
  IFSC lookup are logged in. To test from Postman, send
  `Authorization: Bearer <customer token>`. Calls with no token still go out
  anonymously, which bemasterdata accepts.
- **Lookups pass `data` through untouched** (`json.RawMessage`) inside this
  service's standard `{status_code, success, message, data}` envelope. The
  portal already parses those shapes, and re-modelling them would drop any
  field we didn't know about.
- **Public vs customer.** The office lookups run before any session (quote,
  guest purchase), so they are Public and rate limited, and expose reference
  data only. The IFSC, deductor and employee lookups are only used after login
  (bank details, e-NACH, claims, free-look, Form 121, billing change), so they
  keep the normal customer authentication. The IFSC route was first Public; it
  was made customer-only because bebankreconciliation needs the customer's
  token anyway.
- **Notifications are templated, not relayed.** `sms-request` and
  `email-request` must be Public: the pre-login guest check and the guest
  purchase / pay-premium funnels call them. Accepting free-form
  `message_text` / `subject` / recipient would make the DOP SMS sender ID
  (`DOPPLI`) and the mail gateway an open relay. So the caller names a
  template and gives its variables, and the text is rendered here
  (`handler/notification_templates.go`). The wording is a straight port of the
  portal's builders, so customers see no change.
  - `EXISTING_CUSTOMER_ID` (SMS): body `{mobile_number, template}` only. The
    customer and their name are re-read from `customer_contact` /
    `customer_master`, so the SMS can only carry the Customer ID registered on
    that same mobile. DLT template `constants.TemplateCustomerAlreadyExists`,
    sent with the existing `SMSClient` (`client.external.notification.sms`).
    The reply is the same 200 whether the mobile is unknown, the send
    succeeded, or the gateway failed (that failure is logged). Anything else
    would turn the route into a "is this number registered?" oracle.
  - `POLICY_ISSUED` / `PREMIUM_RECEIPT` (e-mail): variables are validated
    (single bare recipient address, policy / receipt number format, total > 0).
    Free-text receipt fields (collection type, refs) are restricted to a safe
    character set, otherwise "-". An invalid name becomes "Customer".
- **Mail uses its own client and config block** (`client/portal_mail_client.go`,
  `mailgateway.*`). The existing `MailClient` cannot attach files and uses the
  CRM application_id (35). The portal mails were registered as application 2 /
  facility CEPT, and those values are kept.
- **PDF attachment: base64 in JSON, at most 1 MiB decoded, must start with
  `%PDF-`.** The base64 body stays inside `server.bodylimit` (2 MiB). It is
  forwarded under the gateway's multipart field `files`.

## Validation (hand-written `govalid.Validator`, same shape as generated)

| Param | Rule |
|---|---|
| `pincode` | required, `^[1-9][0-9]{5}$` |
| `office-type` | optional, 1–10 letters, default `all` |
| `skip`, `limit` | optional unsigned ints, default `0` |
| `office-id`, `office_id` | required, > 0 |
| `ifsc_code` | trimmed + upper-cased, then `^[A-Z]{4}0[A-Z0-9]{6}$` |
| `employee_id` | `^[A-Za-z0-9]{1,20}$` |
| sms `mobile_number` | `^[6-9][0-9]{9}$`; `template` = `EXISTING_CUSTOMER_ID` |
| e-mail `to_mail` | one bare address, ≤ 254 chars, no display name or list |
| e-mail `template` | `POLICY_ISSUED` (needs `policy_number`; no attachment) or `PREMIUM_RECEIPT` (needs `receipt.policy_number`, `receipt.receipt_number`, `receipt.amounts.total > 0`) |

## Failure matrix

| Upstream outcome | Wrapper response |
|---|---|
| 2xx, `success: true` (or no `success` key) | 200, `data` = upstream `data` (or the whole body if it is not enveloped) |
| Timeout, DNS failure, connection refused or reset | **503** "… is unavailable — please retry". For e-mail the mail may still be in flight, and the portal does not re-send. |
| HTTP 404, or HTTP 200 with `success:false, status_code:404` | **404** with the upstream `message` |
| HTTP 400 / 422 (or that `status_code` in a `success:false` envelope) | same code, upstream `message` |
| 5xx, 401/403, non-JSON, `success:false` without a 4xx code, body > 2 MiB | **502** "… returned an unusable response" |
| E-mail attachment not a PDF / > 1 MiB / bad base64 | **422** (the portal then re-sends without the PDF) |
| SMS: unknown mobile, inactive customer, gateway failure | **200**, same body as a successful send (see Decisions) |

Only the upstream envelope's `message` (capped at 200 characters) is ever
returned. URLs, internal hosts and raw bodies go to the log line only.

## Configuration

Reused: `bemasterdata.*`, `taxation.*`, `client.external.notification.sms.*`.
New blocks, added to every config that has `bemasterdata`:

```yaml
bebankreconciliation:
  baseurl: "https://<env-host>/bebankreconciliation/v1"
  timeout: 20s
bepis:
  baseurl: "https://<env-host>/bepis/v1"
  timeout: 15s
mailgateway:
  baseurl: "https://<env-host>/bemailgateway/v1"
  applicationid: "2"
  facilityid: "CEPT"
  priority: "1"
  timeout: 15s
```

| Config | host |
|---|---|
| `config.dev.yaml` | `dev.cept.gov.in` |
| `config.yaml`, `config.test.yaml` | `test.cept.gov.in` |
| `config.ims-stg.yaml` | `sit.indiapost.gov.in` |
| `config.prod.yaml` | `app.indiapost.gov.in` |
| `config.training.yaml` | `training.cept.gov.in` |
| `config.sit.yaml` | not set. Like `bemasterdata`, the clients fall back to the dev URLs in code. |

## Files

| File | Change |
|---|---|
| `client/upstream_envelope.go` | shared GET/POST + lenient envelope decode + `UpstreamError` |
| `client/masterdata_client.go` | `MasterDataClient` (limited-details, pincode-ho, urban-rural) |
| `client/bankrecon_client.go` | `BankReconClient` (cddo-bankmaster) |
| `client/taxation_passthrough.go` | `TaxationClient.GetDeductorsByOfficeRaw` (whole list, untouched) |
| `client/bepis_client.go` | `BepisClient` (advisor-emp-details) |
| `client/portal_mail_client.go` | `PortalMailClient` (multipart e-mail with PDF parts) |
| `client/masterdata_bankrecon_client_test.go` | httptest coverage: query forwarding, pass-through, error classification, multipart |
| `handler/master_data_proxy.go` | lookup request DTOs + validators, `MasterDataProxyHandler`, `upstreamAppError` |
| `handler/notification_proxy.go` | SMS / e-mail request DTOs + validators, `NotificationProxyHandler` |
| `handler/notification_templates.go` | SMS and e-mail text (ported from the portal), Indian rupee / IST formatting |
| `handler/master_data_proxy_test.go`, `handler/notification_proxy_test.go` | validators, error mapping, templates, attachment checks |
| `handler/response/master_data_proxy.go`, `handler/response/notification_proxy.go` | response types |
| `core/port/dependencies.go` | + dependency metadata for every wrapper. `TaxationDeductorDetails` URL corrected to `/deductor/by-office?office_id=`. |
| `bootstrap/bootstrapper.go` | + client providers (FxTemporal) + both handlers (FxHandler) |
| `configs/*.yaml` | + `bebankreconciliation`, `bepis`, `mailgateway` blocks |
| `masterdata_wrapper_curls.sh` | sample calls |

## Open items

- Confirm the `bebankreconciliation`, `bepis` and `bemailgateway` hosts for
  ims-stg, prod and training. They were set to match each environment's
  `bemasterdata` host.
- Confirm application_id `2` / facility `CEPT` is registered with the mail
  gateway in every environment. The portal used it, but only via the dev
  default.
- The portal's existing-customer pre-check (its only SMS caller) is currently
  commented out in `api/auth/guest/send-otp/route.js`.
