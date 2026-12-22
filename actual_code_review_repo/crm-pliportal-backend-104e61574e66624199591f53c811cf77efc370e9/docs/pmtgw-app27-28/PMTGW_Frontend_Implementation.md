# PMTGW Frontend Implementation — two new portals, application_id 27 + 28

Target: two Next.js portals on the same stack as `plicustomerportal-frontend`
— app router, Controller/Model/View convention, `@it-2.0-common/apt-ui-toolkit`,
server actions, `clientLogger` (no `console.*`).

Both talk to the **new backend** described in
`PMTGW_Backend_Implementation.md`. Neither talks to PMTGW directly.

**In scope:** SBIEPAY redirect checkout + the §5/§7 contact capture.
**Out of scope:** SBIDQR, SBIPOS.

Everything marked **LEARNED** is a bug that was shipped and debugged in the
reference portal. They are not hypotheticals and they are not obvious from the
integration document.

---

## 1. The one thing to understand before writing code

`application_id` is **not** a frontend concern. The backend derives it from the
authenticated caller.

Do not put 27 or 28 in the payload, in an env var, or in a constant. If you
find yourself typing `application_id: 27`, the backend is under-specified —
go back to its §1. The only difference between the two portals' payment code
should be which backend host they point at and which credentials their session
carries.

This is why: `application_id` chooses whose merchant account the money lands
in. A value the browser controls is a value an attacker controls.

---

## 2. The flow

```
[Pay] clicked
  |
  |-- synchronously open the checkout tab            <-- §3.1, do this FIRST
  |-- POST /payment/indent          (server action)
  |-- encrypt indent_id             (server action)
  |-- navigate the claimed tab to {CHECKOUT_URL}/<encrypted>   (GET)
  |-- show the waiting screen
  |
  '-- poll POST /payment/status-check every 30s (backoff), up to ~5.5 min
        final_status SUCCESS -> success path
        final_status FAILED  -> show failure_reason, allow retry with a NEW indent
        timeout              -> "check your transaction history", do not claim failure
```

An indent is **single-use and valid 5 minutes**. A retry always creates a fresh
one.

---

## 3. Checkout redirect — two bugs you will otherwise write

### 3.1 LEARNED — claim the tab synchronously, before any `await`

**Symptom:** indent creation succeeds (201, valid `indent_id`), the waiting
screen and its countdown render, and the payment tab never opens. No console
error. Nothing in the logs.

**Cause:** a programmatic `window.open` / `form.submit()` into `_blank` after
two server round-trips is a popup. The click's transient user activation is
long gone, so Chrome, Edge and Safari block it **silently** — no exception, no
rejected promise. The lines after it still run, so the UI reports success for a
navigation that never happened.

**Fix:** claim the window inside the click, before anything async:

```js
// first statement after the debounce guard
pgWindow = window.open("", PG_WINDOW_NAME);
if (!pgWindow) {
  clientLogger.warn("PMTGW checkout window blocked by the browser");
  toast.error("Please allow pop-ups for this site to continue to the payment page.");
  return;                      // abort — do NOT create an indent, do NOT show the waiting screen
}
pgWindow.document.write(PG_WINDOW_PLACEHOLDER);   // "Opening the payment gateway…"

// …the awaits happen here…

pgWindow.location.href = checkoutUrl;             // navigating an EXISTING window
```

Declare `pgWindow` with `let` **above** the `try`, so the `catch` can close it —
a failed indent otherwise leaves an orphan blank tab. Close it on every failure
path.

Detecting the block up front also fixes the worse version of this problem: a
user who loses the tab is stranded with a dead 5-minute indent. Now no indent is
created until the tab is secured.

### 3.2 LEARNED — checkout is a GET, not a form POST

**Symptom:** with the tab opening, every attempt returns **500** from
`{CHECKOUT_URL}/<encrypted-indent-id>`.

**Proof:** the same indent opened twice, in order — the form POST with the value
repeated in an `encData` field → 500; then a plain GET on that *still-unused*
indent → the checkout page rendered, correct amount, live countdown. The POST
went first on a fresh indent, so this is not single-use consumption or expiry.
Both URLs were different ciphertexts of the same id (the cipher salts per call)
and both decrypt correctly, so the URL content was not the variable either. The
only difference was the method.

`encData` and the POST were never in the integration document — §2 defines
checkout as a URL you *navigate to*. They are leftovers from an older SBI ePay
integration.

```js
pgWindow.location.href = `${process.env.NEXT_PUBLIC_PMTGW_CHECKOUT_URL}/${encodedIndent}`;
```

The §3.1 tab claim is still required — it is what keeps this out of the popup
blocker. Using a **named** window also makes a second Pay click reuse the same
tab instead of spawning another.

### 3.3 Encryption

A server action, because the secret must never reach the browser:

```js
"use server";
import Cryptr from "cryptr";

export async function encryptIndentId(text) {
  return new Cryptr(process.env.PMTGW_ENCRYPTION_SECRET).encrypt(text);
}
```

Wire format, for reference: AES-256-GCM,
key = `pbkdf2(secret, salt, 100000, 32, sha512)`,
`hex(salt[64] ‖ iv[16] ‖ authTag[16] ‖ ciphertext)` — 232 hex characters for a
20-character indent id. This scheme is **confirmed** against the live gateway.

Each application has its own secret. Get 27's and 28's from the PG team; do not
assume another app's works.

---

## 4. The indent payload

Built by a pure Model function. Do not build it in a component.

```js
export function buildIndentPayload({
  amount, referenceNumber, customerId, officeId,
  productCategory, productId, pincode,
  mobileNumber, emailId,
  paymentChannel = "UPI", paymentMode = "UPI",
  transactionId,
} = {}) {
  const sanitizedMobile = sanitizeMobileNumber(mobileNumber);
  const sanitizedEmail = sanitizeEmailId(emailId);

  return {
    // NO application_id — the backend derives it from the session (§1).
    transaction_id: transactionId || generateTransactionId(),
    transaction_note: `…${referenceNumber ? ` - ${referenceNumber}` : ""}`.slice(0, 255),
    facility_id: officeId != null ? String(officeId) : "",
    user_id: customerId != null ? String(customerId) : "",
    app_params: {
      reference_number: referenceNumber ? String(referenceNumber) : "",
      office_id: officeId != null ? Number(officeId) || 0 : 0,
      created_by: customerId != null ? Number(customerId) || 0 : 0,
      product_category: productCategory || "",
      ...(sanitizedMobile ? { mobile_number: sanitizedMobile } : {}),
      ...(sanitizedEmail ? { email_id: sanitizedEmail } : {}),
    },
    product_id: String(productId || productCategory || ""),
    account_head: {},
    amount: String(Number(amount) || 0),
    gstbreakup: "NA",
    authtype: "CUSTOM",
    platform: "EXTERNAL",
    gateway: "SBIEPAY",
    payment_channel: paymentChannel,
    payment_mode: paymentMode,
    pincode: pincode != null ? String(pincode) : "",
  };
}
```

### 4.1 `transaction_note` is visible to the customer

The bank renders it on its checkout page. Put the human-meaningful reference
there. This is also why the reference is *not* encoded into `transaction_id`.

### 4.2 `app_params` is your context, not the bank's

The backend persists it and then **strips it** before calling PMTGW (the bank
rejects non-numeric app-param values). So it is free-form from your side, and
it is where post-payment context lives. Keys lowercase_with_underscores.

### 4.3 LEARNED — contact details, and why sanitising is not cosmetic

`mobile_number` drives the §7 refund SMS. Capture it at payment time: a refund
raised weeks later must reach the number that was current for *this* payment,
not whatever the customer record holds by then.

The column is `VARCHAR(15)` and the backend **inserts the row before calling
the bank**. So an over-length value does not merely degrade the refund path —
it fails the insert and **the customer cannot pay at all**. A stored
`+91 (0) 98765-43210 ext.2` is a payment outage.

```js
export function sanitizeMobileNumber(value) {
  const digits = String(value ?? "").replace(/\D/g, "");
  if (digits.length < 10 || digits.length > 15) return "";
  return digits;
}

export function sanitizeEmailId(value) {
  const trimmed = String(value ?? "").trim();
  if (!trimmed || trimmed.length > 255 || !trimmed.includes("@")) return "";
  return trimmed;
}
```

Omit the key entirely when blank — `""` stores as an empty string and reads
downstream as "we have a number". Keep email validation loose: rejecting an
unusual-but-valid address costs a customer their refund notification for no
gain.

### 4.4 `transaction_id`

```js
export function generateTransactionId() {
  const stamp = Date.now().toString(36).toUpperCase();     // 8 chars, 1972–2059
  const rand = Math.random().toString(36).slice(2, 6).toUpperCase().padEnd(4, "0");
  return `P${stamp}${rand}`;                                // 13 chars, cap is 30
}
```

Collisions need the same millisecond *and* the same 4 random characters
(1 in 1,679,616) — unreachable behind a debounced button, **not** safe for bulk
generation (200k back-to-back produced 57 collisions). Do not reuse this for
batch or seeding work.

If your backend prefixes per tenant, take the prefix from config rather than
hard-coding it here.

---

## 5. Status polling

```js
const INITIAL_WAIT_MS = 30000;                                  // before the first check
const MAX_POLLING_MS  = 300000;                                 // 5 min after that
const delay = (attempt) => Math.min(30000 * attempt, 180000);   // 30s, 60s, 90s … 180s
```

Read `res.data?.status?.final_status`, uppercase it, and match generously —
gateways are inconsistent about `SUCCESS` / `COMPLETED` / `S`, and
`FAILED` / `FAIL` / `CANCELLED` / `DECLINED` / `REJECTED` / `F` / `C` / `R`.

This polls **your backend**, which answers from its own table. It never reaches
PMTGW, whose Status Check API must not be polled (§4 Key Observations). Do not
point this loop at the bank.

Keep the countdown on the waiting screen **cosmetic** and separate from the
polling timer. They measure different things, and coupling them makes the
timeout behaviour depend on render timing.

Clean up both timers in the effect's cleanup and on unmount. A poll that
outlives the component fires toasts on a dead screen.

**On timeout, do not claim failure.** The payment may well have succeeded and
the callback may be in flight. "Payment verification timed out — please check
your transaction history" is the honest message.

---

## 6. Failure handling

Distinguish two failures; they need different UI:

| Failure | Message | Retry |
| --- | --- | --- |
| Indent creation failed | "Couldn't start the payment, please try again" | immediate; re-enable the button |
| Payment failed at the PSP | the backend's `failure_reason` / `status_description` | with a **fresh** indent — the old one is spent or expired |

Surface the real reason. "Payment failed" when the bank said "insufficient
funds" sends the customer to your support line instead of their banking app.

Debounce the Pay button (5s) and guard re-entrancy with a ref. Each click
otherwise mints an indent, and indents are single-use.

---

## 7. File layout

Mirror the reference portal. View = JSX only, no logic; Model = pure functions;
Controller = state, effects, orchestration.

```
src/features/<feature>/
  PaymentOptionsController.js          Controller — indent, redirect, polling, countdown
  payment-model.js                     Model — buildIndentPayload, generateTransactionId,
                                               sanitizeMobileNumber, sanitizeEmailId
  components/payment/
    PaymentScreen.jsx                  View — confirmation modal shell
    PaymentOptions.jsx                 View — picker or waiting screen
    PaymentMethodsDialog.jsx           View — UPI / CC / DC / NB tiles
    WaitingScreenView.jsx              View — countdown + cancel-with-confirm
src/services/<feature>/
  payment-service.js                   "use server" — createPaymentIndent, checkPaymentStatus
src/utils/
  encryption.js                        "use server" — encryptIndentId
```

A `"use server"` module may only export async functions — that is why the pure
builders live in the Model file, not the service.

Method tiles map to `(payment_channel, payment_mode)`:
`("UPI","UPI")`, `("CARD","CC")`, `("CARD","DC")`, `("NB","NB")`.

---

## 8. Environment

```
NEXT_PUBLIC_PMTGW_CHECKOUT_URL = https://test.cept.gov.in/pmtgw/unified
PMTGW_ENCRYPTION_SECRET        = <per-application, from the PG team>   # server-side only
```

Backend base URL goes through your existing API-client factory, not a bespoke
variable.

**LEARNED — check the environments match.** In the reference portal the
checkout URL resolved to `dev.cept.gov.in` while the backend created indents
against `test.cept.gov.in`. The indent does not exist at the dev checkout page,
and the failure looks like a gateway problem. `NEXT_PUBLIC_*` is **inlined at
build time**, so changing it needs a rebuild, not a restart.

---

## 9. Logging

`CLAUDE.md` forbids `console.*`; use `clientLogger` / `logger`. Beyond the
convention, there is a concrete rule here:

**Never log the payload.** It now carries the customer's mobile and email in
`app_params`, and previously it logged the encrypted checkout value. Log the
shape:

```js
clientLogger.info("PMTGW payload", {
  transactionId: payload.transaction_id,
  amount: payload.amount,
  gateway: payload.gateway,
  paymentChannel: payload.payment_channel,
  paymentMode: payload.payment_mode,
});
```

Same for the service layer — do not `console.log` full request and response
bodies "temporarily". The reference implementation still has those and they
print payment data.

---

## 10. What the frontend must NOT do

- **Do not send `application_id`.** §1.
- **Do not poll PMTGW directly.** Poll your backend. §5.
- **Do not perform the post-payment side effect** (recording the collection,
  issuing the thing bought). The backend does that when the callback confirms
  SUCCESS, with idempotency guards. Doing it from the browser races the
  backend's own call — a bug the reference portal had and removed.
- **Do not call `/payment/service-rendered` from the browser.** It arms the
  auto-refund, and the customer closes the tab after paying, so the flag never
  lands and the payment is never refunded — silently. It belongs on the
  backend's fulfilment path.
- **Do not reuse or regenerate an indent.** Single-use, 5 minutes.
- **Do not ship simulation flags** (`DUMMY_PAYMENT`, `SIMULATE_GATEWAY`) beside
  the live integration. Build them if you must, delete them before merge.

---

## 11. Checklist per portal

- [ ] No `application_id` anywhere in the frontend
- [ ] Checkout tab claimed synchronously on click; blocked popup detected and reported
- [ ] Checkout navigates by **GET**; no `encData`, no form POST
- [ ] `pgWindow` declared above the `try`; closed on every failure path
- [ ] Encryption secret is server-side only and is this application's own
- [ ] `NEXT_PUBLIC_PMTGW_CHECKOUT_URL` environment matches the backend's
- [ ] `mobile_number` / `email_id` sanitised, blank keys omitted
- [ ] `transaction_note` carries the customer-visible reference
- [ ] Polling hits the backend; backoff and cap in place; timers cleaned up
- [ ] Timeout message does not claim failure
- [ ] `failure_reason` surfaced on PSP failure
- [ ] Pay button debounced and re-entrancy guarded
- [ ] No `console.*`; no payload logged
- [ ] MVC placement matches `CLAUDE.md`; toolkit components used

---

## 12. Manual test

1. Pay → tab opens immediately, placeholder visible, then the bank's page with
   the right amount and a live countdown.
2. Block pop-ups → clear message, **no indent created** (check the backend).
3. Complete the payment → waiting screen resolves to success within a poll or
   two.
4. Abandon at the bank → resolves to failure with the bank's reason, and retry
   creates a **new** `transaction_id` and `indent_id`.
5. Let the indent expire (>5 min) → retry succeeds with a fresh indent.
6. Two rapid Pay clicks → one indent, one tab.
7. Verify `mobile_number` landed on the backend row.
8. **Cross-tenant:** with portal 27's session, forge `application_id: 28` in the
   request. The payment must be created against **27**, or rejected. If it
   lands on 28, stop and fix the backend.
