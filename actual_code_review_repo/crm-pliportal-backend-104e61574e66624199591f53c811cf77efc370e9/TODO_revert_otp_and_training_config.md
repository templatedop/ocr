# TODO — revert after a few days

## 1. Fixed OTP = 123456 in test (ims-stg) and training

**Why it's there:** so testers in training/ims-stg don't need a live SMS/email
to get the OTP — every OTP this service generates always comes back as
`123456` in those two environments.

**Files touched:**
- `utils/otp.go` — added `SetFixedOTP(value string)` + an override check at
  the top of `GenerateOTP()`. Harmless no-op when no fixed value is set.
- `bootstrap/bootstrapper.go` — new `FxOTP` module, reads `otp.fixedvalue`
  from config at startup and calls `utils.SetFixedOTP`.
- `main.go` — wired `bootstrap.FxOTP` into the app's module list.
- `configs/config.training.yaml` — added:
  ```yaml
  otp:
    fixedvalue: "123456"
  ```
- `configs/config.ims-stg.yaml` — same `otp.fixedvalue: "123456"` block.

**To revert fully (code + config):**
```
git checkout -- utils/otp.go bootstrap/bootstrapper.go main.go \
  configs/config.training.yaml configs/config.ims-stg.yaml
```
(this also reverts item 2 below, since it's in the same config.training.yaml file)

**To revert just the fixed-OTP behavior and keep the host/temporal fix (item 2):**
Delete the `otp:` block (the `fixedvalue: "123456"` lines) from
`configs/config.training.yaml` and `configs/config.ims-stg.yaml`. The code
in `otp.go`/`bootstrapper.go`/`main.go` is then inert and can be left in
place or cleaned up later.

---

## 2. config.training.yaml — training host + Temporal host fix

**What changed:**
- `db.host`: was `10.249.130.245` (actually railtelstg, per a workaround
  comment saying the real training host wasn't restored yet) → now
  `172.24.23.126` (the restored IMS Training Host), port 30501, db
  `customercoredb`.
- `temporal.host`: was `127.0.0.1` (placeholder) → now
  `temporaltrgext.cept.gov.in` (172.24.23.128).

**To revert:**
```
git checkout -- configs/config.training.yaml
```
(note: this also reverts item 1's `otp:` block in this file, since it's the
same file — re-add the fixedvalue lines above if you want to keep that part)

---
*Created by Claude on 2026-10-13. Delete this file once you've either
reverted or decided to keep the changes permanently.*

---

## 3. SMS templates — to be added

Pending: SMS templates still need to be added. (Details TBD — note added as
a reminder; fill in which flows/journeys need templates when known.)
