# Implementation prompts — PMTGW for application_id 27 + 28

Three prompts. Run **A** first (the backend contract is what the frontends code
against), then **B** twice, once in each portal repo.

Before running any of them, copy the matching design doc into that repo's
`docs/` folder — the prompts reference it by path and will not work without it:

| Repo | Copy |
| --- | --- |
| new backend | `PMTGW_Backend_Implementation.md` → `docs/` |
| portal 27 | `PMTGW_Frontend_Implementation.md` → `docs/` |
| portal 28 | `PMTGW_Frontend_Implementation.md` → `docs/` |

Also have ready, from the PG team:

- API keys — 27: `Yxh5640OPLaSjhurvkdyhF`, 28: `Yxh5640OPLaSjhurvkdyhE`
  (paste into the secret store, never into a prompt or a file in the repo)
- the checkout **encryption secret** for each application
- the **callback shared secret** for each application, plus the callback URLs
  you will register with them

---

## Prompt A — backend

> Read `docs/PMTGW_Backend_Implementation.md` in full before writing anything,
> then implement the PMTGW payment gateway integration it describes in this
> service. Also read this repo's `CLAUDE.md` and follow its conventions for
> layout, logging and error handling.
>
> Scope: SBIEPAY redirect plus the §5/§7 service-rendered and refund-streaming
> support. Not SBIDQR, not SBIPOS — but keep the schema enums that admit them
> so adding one later is config, not a migration.
>
> This service is multi-tenant over two applications, 27 and 28, each with its
> own PMTGW API key and callback shared secret. The single most important
> requirement: **`application_id` is derived from the authenticated caller and
> is never read from the request body.** It decides whose merchant account
> receives the money. Do not copy the reference implementation's
> `if req.ApplicationID == 0 { …default… }` pattern — it is safe only in a
> single-tenant service. An unresolvable caller is 401; an unknown application
> is 403; there is no default tenant.
>
> Build, in order:
>
> 1. The migration in §2, as one migration. Add a test asserting that the
>    column count in `information_schema.columns` equals the length of your
>    select-column list and the number of db-tagged fields on the domain
>    struct — if you scan rows by name, a mismatch breaks every read at runtime
>    while the build stays green.
> 2. Config and tenant resolution per §1.3, with the startup validation
>    described there. Keys come from the secret store.
> 3. The outbound PMTGW client, taking the API key from the resolved tenant.
> 4. Indent creation per §3, including the insert-before-call ordering, the
>    `app_params` persist-then-strip, `network_address` always populated, and
>    the `mobile_number` / `email_id` sanitising that §3.2 explains is a
>    payment-outage risk rather than a nicety.
> 5. The DB-backed status-check endpoint per §5, with the single staleness
>    fallback. Do not proxy PMTGW's status API on the polling path.
> 6. The callback per §6 — persist and ACK only, the bank's timestamps stored
>    verbatim, absent fields preserved, and the post-SUCCESS side effect
>    claimed with the conditional update before it fires.
> 7. The §7 endpoints: service-rendered, refund-assessment, refund-stream,
>    refund-stream-ack. Use `IS NOT TRUE` in the refund guards, never `<> true`
>    — §7.2 explains why the latter silently matches zero rows. A guard that
>    blocks returns 409, not 500.
> 8. `payment_gateway_api_log` writes for every outbound call and inbound
>    callback, including `application_id`. Never log an API key.
>
> Do not build a Kafka producer — the topic and broker details have not been
> shared. Expose the stream records over the endpoint instead.
>
> Then write `payment_curls.sh` covering the 12 cases in §11, including the
> cross-tenant check. **LF line endings** — a CRLF bash script fails by
> swallowing the rest of the file at the first heredoc.
>
> Work through it section by section. After each section, tell me what you
> built and what you had to decide. If the doc and this repo's existing
> conventions conflict, say so and ask rather than picking one silently.

---

## Prompt B — each portal

Run once per repo. Change nothing between the two runs: the portals' payment
code should be identical, and the difference between 27 and 28 lives entirely
in configuration and the session.

> Read `docs/PMTGW_Frontend_Implementation.md` in full before writing anything,
> then implement the PMTGW payment flow it describes in this portal. Also read
> this repo's `CLAUDE.md` and follow its Controller/Model/View rules, its
> component-library rule, and its ban on `console.*`.
>
> Scope: the SBIEPAY redirect flow — confirmation modal, method picker, indent
> creation, checkout redirect, status polling, success and failure handling —
> plus the contact-detail capture the refund path depends on.
>
> Three things in that document are bugs that were shipped and debugged in the
> reference portal. Implement them exactly as written; they are not obvious and
> they fail silently:
>
> - §3.1 — claim the checkout tab with `window.open` **synchronously inside the
>   click**, before any `await`. Opened after the server round-trips it is a
>   popup, and browsers block it with no error while the UI still reports
>   success. Detect the block, tell the user, and create no indent.
> - §3.2 — checkout is a **GET you navigate to**. Do not POST, and do not send
>   an `encData` field; that returns 500 every time.
> - §4.3 — sanitise `mobile_number` before it leaves the browser. The backend
>   column is `VARCHAR(15)` and the row is inserted before the bank is called,
>   so an over-length value does not degrade the refund — it blocks the payment.
>
> Do **not** send `application_id` in any request. The backend derives it from
> the session. If you find yourself needing it, stop and tell me — it means the
> backend is under-specified.
>
> Do not call the service-rendered endpoint from the browser, do not perform any
> post-payment side effect (recording the collection, issuing the purchased
> item), and do not poll PMTGW directly — poll the backend's status-check
> endpoint. The document's §10 lists these and why.
>
> Follow the file layout in §7. Keep views JSX-only; pure functions in the
> Model; state, effects and orchestration in the Controller. Log the shape of
> the payload, never the payload — it carries the customer's mobile and email.
>
> When you are done, walk me through the 8 manual test cases in §12 and tell me
> which you could verify locally and which need the test gateway.

---

## Prompt C — wiring service-rendered (after the fulfilment path exists)

Run in the backend repo once you know where fulfilment is decided.

> In `docs/PMTGW_Backend_Implementation.md` §7.1, the service-rendered write is
> described as the thing that arms an auto-refund: PMTGW refunds rows where
> `final_status = 'SUCCESS'` and `service_rendered_status = FALSE`, so a
> collection whose fulfilment is never recorded is never refunded, silently.
>
> Find the place in this service that knows whether the thing the customer paid
> for was actually delivered, and call the service-rendered write from there —
> `RENDERED` on success, `NOT_RENDERED` on failure or abandonment past a
> threshold, `PARTIAL` with an amount when only part was delivered.
>
> It must not be called from a browser: the customer closes the tab after
> paying. If the fulfilment decision is asynchronous or human-driven, wire it to
> whatever durable mechanism this service already uses for such steps.
>
> Before you write anything, show me where you propose to hook it and why, and
> what happens to a collection whose fulfilment is never decided at all.

---

## Sequencing

1. **A** — backend. Get indent → checkout → callback → status working against
   the test gateway for application 27 before touching a portal.
2. Register callback URLs and shared secrets with the PG team, per application.
3. **B** — portal 27. Prove the full round trip end to end.
4. **B** — portal 28. Should be a repeat; if it isn't, something tenant-specific
   leaked into the frontend.
5. **C** — service-rendered wiring, once fulfilment is defined.
6. Kafka producer, once the PG team provides topic and broker details.

## Before going near production

- Cross-tenant test from the backend doc §11 case 12 must pass in both
  directions. A payment from portal 27 landing on application 28 is the one
  failure here that costs real money and is invisible until reconciliation.
- Both API keys verified against the right application — they differ only in
  the last character, `F` for 27 and `E` for 28.
- Checkout URL environment matches the backend's indent environment. An indent
  created on `test` does not exist on `dev`, and `NEXT_PUBLIC_*` is inlined at
  build time.
