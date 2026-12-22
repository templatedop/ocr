#!/usr/bin/env bash
# Customer lead capture via mobile OTP (no service request / ticket)
BASE="${BASE:-http://localhost:8080/v1}"

# 1. Request OTP  -> returns request_id, otp_reference_id, expires_at
curl -s -X POST "$BASE/customer/lead/otp/request" \
  -H 'Content-Type: application/json' \
  -d '{"mobile_number":"9886557929"}'

# 2. Verify OTP + capture details (use request_id from step 1)
curl -s -X POST "$BASE/customer/lead/otp/verify" \
  -H 'Content-Type: application/json' \
  -d '{
    "request_id": "<request_id>",
    "otp": "123456",
    "is_defence_personnel": false,
    "gender": "MALE",
    "name": "Ravi Kumar",
    "mobile_number": "9886557929",
    "dob": "1990-05-14",
    "pincode": "500081",
    "is_rural": false
  }'

# 3. Direct capture (no OTP) -> returns lead_id
curl -s -X POST "$BASE/customer/lead" \
  -H 'Content-Type: application/json' \
  -d '{
    "is_defence_personnel": false,
    "gender": "MALE",
    "name": "Ravi Kumar",
    "mobile_number": "9886557929",
    "dob": "1990-05-14",
    "pincode": "500081",
    "is_rural": false
  }'
