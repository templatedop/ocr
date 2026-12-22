# Postman collections (scenario-wise)

One collection per business scenario, generated from `docs/resolved_swagger.json`
(plus the flows in the `*_curls.sh` scripts at the repo root).

| File | Scenario |
|---|---|
| Name_Change / Address_Change / Bank_Detail_Change / Billing_Change | NFS journeys (initiate → data-entry → qc-review → approve) |
| Email_Change / Mobile_Change | Manual contact-change journeys |
| PAN_Change | Manual PAN change (initiate → data-entry → qc-review → approve) |
| Policy_Assignment | Policy assignment / re-assignment (2FA) |
| Form_121_UIN | Form 121 declaration and UIN |
| Common_NFS_Request_Actions | Withdraw, missing documents (any NFS request) |
| CID_Merge_and_Unmerge | Customer ID merge candidates, merge, unmerge |
| CPC_Applications | CPC application review / approve / reject |
| Payments_PMTGW_and_eNACH | PMTGW indent, callback, eNACH |
| Customer_Lead_and_Onboarding / Customer_Portal_Registration | Lead capture, portal registration |
| Aadhaar_OTP, Master_Data, Documents, Policy_Mapping, Status_and_Tracking | Supporting APIs |

## Use
1. Import the collection(s) and `CRM_PLI_Portal_Local.postman_environment.json`.
2. Set `token` (Bearer) and `customer_id` / `office_id` for your DB.
3. Run requests top to bottom; `initiate` stores `request_id` / `ticket_number` automatically.
4. `channel_prefix`: empty for the default routes, or `/cp` (customer portal), `/ap` (agent portal), `/cg`.

## Regenerate
`python3 scripts/gen_postman.py` after the swagger changes.
