#!/usr/bin/env bash
# Reference-data wrappers (public, no token) — docs/MasterData_BankMaster_Wrapper_APIs.md
# becrmpliportal -> bemasterdata / bebankreconciliation
BASE="${BASE:-http://localhost:8080/v1}"

# 1. Offices serving a pincode (same query the portal sends)
curl -s "$BASE/offices/limited-details?skip=0&limit=0&office-type=all&pincode=110001"

# 2. Serving office + Head Office (CPC) for a pincode -> data[].office_id / ho_id / ho_name
curl -s "$BASE/offices/pincode-ho?pincode=110001"

# 3. Urban / Rural classification of an office -> data.urban_rural
curl -s "$BASE/offices2/urban-rural?office-id=21410001"

# 4. Bank + branch for an IFSC (case-insensitive; trimmed server-side)
curl -s "$BASE/cddo-bankmaster/SBIN0000691" -H "Authorization: Bearer $TOKEN"   # bebankreconciliation needs the caller's token

# Negative checks
curl -s "$BASE/offices/pincode-ho?pincode=11000"        # validation error: pincode
curl -s "$BASE/offices2/urban-rural?office-id=0"        # validation error: office-id
curl -s "$BASE/cddo-bankmaster/NOTANIFSC"               # validation error: IFSC format
