#!/usr/bin/env bash
# curl tests for the customer edit APIs. Case IDs match the Sheet
# "Customer details APIs – test scenarios".
#
#   PUT  /v1/policyissue/customer/editdetails   name, DOB, gender, Aadhaar, PAN
#   PUT  /v1/policyissue/customer/editcontact   mobile, email
#   POST /v1/customer/dob-gender/match
#
# Usage (Git Bash on Windows works):
#   ./test_customer_edit_apis.sh                run every case
#   ./test_customer_edit_apis.sh G- E-03 M-     run cases whose ID starts with any argument
#   DRY_RUN=1 ./test_customer_edit_apis.sh      only print the curl commands
#   BASE=http://localhost:8080/becrmpliportal/v1 ./test_customer_edit_apis.sh D-
#
# Fill in the customers below (see the Sheet's "Test data" tab), or export
# them before running. A case that still has a <placeholder> in its body is
# skipped, so you can test with only C1 and C2 filled in.
#
# NOTE: success cases change real data on these customers (name, DOB,
# Aadhaar, PAN, mobile, email), and the duplicate cases clear C1/C2's
# Aadhaar or PAN. Use test customers only.

BASE="${BASE:-https://training.cept.gov.in/becrmpliportal/v1}"
USER_ID="${USER_ID:-1}"            # updated_by, also sent as x-user-id

C1="${C1:-<C1>}"                   # non-eKYC, has Aadhaar, PAN, mobile, email, 3-part name
C2="${C2:-<C2>}"                   # eKYC (customer_identity.ekyc = true)
C3="${C3:-<C3>}"                   # no customer_identity row, no mobile/email rows
C4="${C4:-<C4>}"                   # Aadhaar shared with another active customer
C6="${C6:-<C6>}"                   # Policy Issue dob-editability says false
NOPROP="${NOPROP:-<NOPROP>}"       # customer with no proposal in Policy Issue (G-22)

C4_AADHAAR="${C4_AADHAAR:-<C4_AADHAAR>}"   # C4's own (shared) Aadhaar
C5_AADHAAR="${C5_AADHAAR:-<C5_AADHAAR>}"   # C5 = another active customer
C5_PAN="${C5_PAN:-<C5_PAN>}"
C5_MOBILE="${C5_MOBILE:-<C5_MOBILE>}"
C5_EMAIL="${C5_EMAIL:-<C5_EMAIL>}"
M1_AADHAAR="${M1_AADHAAR:-<M1_AADHAAR>}"   # Aadhaar held only by a MERGED customer
L1_AADHAAR="${L1_AADHAAR:-<L1_AADHAAR>}"   # legacy: aadhaar_hash NULL, raw value in aadhaar_encrypted
L2_AADHAAR="${L2_AADHAAR:-<L2_AADHAAR>}"   # legacy: raw Aadhaar stored in aadhaar_hash

# Fresh Aadhaar/PAN values for this run, so success cases don't hit the
# duplicate check. Separate values for C1, C2 and C3.
rand_digits() { local n=$1 s=""; while [ ${#s} -lt "$n" ]; do s="$s$RANDOM"; done; printf '%s' "${s:0:$n}"; }
rand_pan() {
	local L=ABCDEFGHIJKLMNOPQRSTUVWXYZ p="" i
	for i in 1 2 3 4 5; do p="$p${L:RANDOM%26:1}"; done
	printf '%s%s%s' "$p" "$(rand_digits 4)" "${L:RANDOM%26:1}"
}
AADHAAR_C1="9$(rand_digits 11)"
AADHAAR_C3="8$(rand_digits 11)"
PAN_C1="$(rand_pan)"
PAN_C2="$(rand_pan)"
PAN_C3="$(rand_pan)"
TOMORROW="$(date -d tomorrow +%F 2>/dev/null || date -v+1d +%F)"

# ---------------------------------------------------------------- helpers
# json k=v ...   string values;  k:raw=v  for true/false/numbers.
json() {
	local out="" sep="" kv k v
	for kv in "$@"; do
		k="${kv%%=*}"; v="${kv#*=}"
		if [[ "$k" == *:raw ]]; then
			out+="$sep\"${k%:raw}\":$v"
		else
			v="${v//\\/\\\\}"; v="${v//\"/\\\"}"
			out+="$sep\"$k\":\"$v\""
		fi
		sep=","
	done
	printf '{%s}' "$out"
}

selected() {
	[ ${#FILTERS[@]} -eq 0 ] && return 0
	local f; for f in "${FILTERS[@]}"; do [[ "$1" == "$f"* ]] && return 0; done
	return 1
}

# call ID "description" METHOD path body
call() {
	local id=$1 desc=$2 method=$3 path=$4 body=$5
	selected "$id" || return 0
	echo "### $id  $desc"
	echo "curl -sS -X $method '$BASE$path' -H 'Content-Type: application/json' -H 'x-user-id: $USER_ID' -d '$body'"
	if [ -n "$DRY_RUN" ]; then echo; return 0; fi
	if [[ "$body" == *"<"*">"* ]]; then echo "SKIPPED: fill in the <placeholder> values at the top"; echo; return 0; fi
	curl -sS -X "$method" "$BASE$path" -H 'Content-Type: application/json' -H "x-user-id: $USER_ID" \
		-d "$body" -w $'\nHTTP %{http_code}\n'
	echo
}

DETAILS=/policyissue/customer/editdetails
CONTACT=/policyissue/customer/editcontact
MATCH=/customer/dob-gender/match

# details ID "desc" k=v ...  /  contact ID "desc" k=v ...   (bodies built as given)
details() { local id=$1 d=$2; shift 2; call "$id" "$d" PUT "$DETAILS" "$(json "$@")"; }
contact() { local id=$1 d=$2; shift 2; call "$id" "$d" PUT "$CONTACT" "$(json "$@")"; }
# both ID "desc" k=v ...   runs the case on both endpoints (IDs get /details and /contact)
both() {
	local id=$1 d=$2; shift 2
	details "$id" "$d (editdetails)" "$@" edited_name="Ravi Kumar Reddy"
	contact "$id" "$d (editcontact)" "$@" edited_mobile=9876543210
}

FILTERS=("$@")
OK="is_dob_editable:raw=true"
NO="is_dob_editable:raw=false"
BY="updated_by=$USER_ID"

if [ -z "$DRY_RUN" ] && [[ "$C1" == "<"* ]]; then
	echo "Fill in at least C1 and C2 at the top of this script (or export C1=... C2=...)." >&2
	exit 1
fi

# ========================================================== G: both endpoints
both G-01 "customer_id missing"            $OK ekyc_flag=false $BY
both G-02 "customer_id not numeric"        customer_id=abc $OK $BY
both G-03a "customer_id zero"              customer_id=0 $OK $BY
both G-03b "customer_id negative"          customer_id=-5 $OK $BY
both G-04 "is_dob_editable missing"        customer_id=$C1 $BY
both G-05 "updated_by blank"               customer_id=$C1 $OK updated_by=
both G-06 "updated_by not numeric"         customer_id=$C1 $OK updated_by=abc
both G-07 "customer does not exist"        customer_id=999999999 $OK $BY

if selected G-08; then
	call G-08 "malformed JSON (editdetails)" PUT "$DETAILS" '{"customer_id": "1", "is_dob_editable": tru'
	call G-08 "malformed JSON (editcontact)" PUT "$CONTACT" '{"customer_id": "1", "is_dob_editable": tru'
fi

both G-10 "non-eKYC, is_dob_editable=false"   customer_id=$C1 $NO ekyc_flag=false $BY
both G-11 "eKYC, is_dob_editable=false"       customer_id=$C2 $NO ekyc_flag=true $BY
details G-12 "flag false and no fields (editdetails)" customer_id=$C1 $NO $BY
contact G-12 "flag false and no fields (editcontact)" customer_id=$C1 $NO $BY
details G-13 "flag false, invalid DOB not validated"   customer_id=$C1 $NO edited_dob=abc $BY
contact G-13 "flag false, invalid mobile not validated" customer_id=$C1 $NO edited_mobile=123 $BY

details G-14 "no fields sent (editdetails)"  customer_id=$C1 $OK $BY
contact G-14 "no fields sent (editcontact)"  customer_id=$C1 $OK $BY
details G-15 "spaces-only values (editdetails)" customer_id=$C1 $OK "edited_name=   " "edited_pan=   " $BY
contact G-15 "spaces-only values (editcontact)" customer_id=$C1 $OK "edited_mobile=   " "edited_email=   " $BY

# Policy Issue recheck. G-16 is covered by every success case.
both G-17 "Policy Issue says not editable"        customer_id=$C6 $OK $BY
details G-18 "Policy Issue says no, invalid DOB"   customer_id=$C6 $OK edited_dob=abc $BY
contact G-18 "Policy Issue says no, invalid mobile" customer_id=$C6 $OK edited_mobile=123 $BY
# G-19..G-21 need Policy Issue down or stubbed: point policyissue.baseurl at a
# dead host / a stub, redeploy, then rerun E-02 and expect 503 / 502.
both G-22 "customer with no proposal in Policy Issue" customer_id=$NOPROP $OK $BY
details G-23 "Policy Issue answers for another customer_id" customer_id=10115678 $OK edited_name="Ravi Kumar" $BY

details G-24 "ekyc_flag true for non-eKYC"   customer_id=$C1 $OK ekyc_flag=true edited_name="Ravi Kumar Reddy" $BY
contact G-24 "ekyc_flag true for non-eKYC"   customer_id=$C1 $OK ekyc_flag=true edited_mobile=9876543210 $BY
details G-25 "ekyc_flag false for eKYC: name ignored, PAN saved" customer_id=$C2 $OK ekyc_flag=false edited_name="Changed Name" edited_pan=$PAN_C2 $BY
for f in Y N 1 0 yes no TRUE; do
	details G-26 "ekyc_flag=$f accepted (look for no 'not true or false' warning)" customer_id=$C1 $OK ekyc_flag=$f edited_gender=MALE $BY
done
details G-27 "ekyc_flag unrecognised"        customer_id=$C1 $OK ekyc_flag=abc edited_gender=MALE $BY
details G-28 "ekyc_flag blank"               customer_id=$C1 $OK ekyc_flag= edited_gender=MALE $BY
both G-29 "ekyc mismatch on a not-editable call" customer_id=$C1 $NO ekyc_flag=true $BY

if selected G-34 && [ -z "$DRY_RUN" ]; then
	echo "### G-34  two editcontact calls for C1 at the same time"
	B1=$(json customer_id=$C1 $OK edited_mobile=9876500001 $BY)
	B2=$(json customer_id=$C1 $OK edited_mobile=9876500002 $BY)
	curl -sS -X PUT "$BASE$CONTACT" -H 'Content-Type: application/json' -H "x-user-id: $USER_ID" -d "$B1" -w $'\nHTTP %{http_code}\n' &
	curl -sS -X PUT "$BASE$CONTACT" -H 'Content-Type: application/json' -H "x-user-id: $USER_ID" -d "$B2" -w $'\nHTTP %{http_code}\n' &
	wait; echo
fi
details G-35a "back to back: details" customer_id=$C1 $OK edited_name="Ravi Kumar Reddy" $BY
contact G-35b "back to back: contact" customer_id=$C1 $OK edited_email=ravi.kumar@example.com $BY

# ========================================================== D: editdetails
details D-01 "non-eKYC, all fields" customer_id=$C1 $OK ekyc_flag=false \
	edited_name="Ravi Kumar Reddy" edited_dob=1988-04-15 edited_gender=MALE \
	edited_aadhar=$AADHAAR_C1 edited_pan=$PAN_C1 $BY
details D-02 "name only"            customer_id=$C1 $OK edited_name="Ravi Kumar Reddy" $BY
details D-03 "DOB only"             customer_id=$C1 $OK edited_dob=1988-04-15 $BY
details D-04 "gender lower case"    customer_id=$C1 $OK edited_gender=female $BY
details D-05 "PAN only"             customer_id=$C1 $OK edited_pan=$PAN_C1 $BY
details D-06 "Aadhaar only"         customer_id=$C1 $OK edited_aadhar=$AADHAAR_C1 $BY
details D-07 "one-word name"        customer_id=$C1 $OK edited_name=Ravi $BY
details D-08 "two-word name"        customer_id=$C1 $OK edited_name="Ravi Reddy" $BY
details D-09 "four-word name"       customer_id=$C1 $OK edited_name="Ravi Kumar Venkata Reddy" $BY
details D-10 "extra spaces in name" customer_id=$C1 $OK edited_name="  Ravi   Kumar  " $BY
details D-11 "Aadhaar with hyphens" customer_id=$C1 $OK edited_aadhar="${AADHAAR_C1:0:4}-${AADHAAR_C1:4:4}-${AADHAAR_C1:8:4}" $BY
details D-12 "PAN lower case"       customer_id=$C1 $OK edited_pan="$(printf '%s' "$PAN_C1" | tr 'A-Z' 'a-z')" $BY
details D-13 "customer without identity row" customer_id=$C3 $OK edited_aadhar=$AADHAAR_C3 edited_pan=$PAN_C3 $BY
details D-14 "same values as D-01 again" customer_id=$C1 $OK ekyc_flag=false \
	edited_name="Ravi Kumar Reddy" edited_dob=1988-04-15 edited_gender=MALE \
	edited_aadhar=$AADHAAR_C1 edited_pan=$PAN_C1 $BY

details D-15 "eKYC, PAN only"       customer_id=$C2 $OK ekyc_flag=true edited_pan=$PAN_C2 $BY
details D-16 "eKYC, PAN plus others" customer_id=$C2 $OK ekyc_flag=true edited_pan=$PAN_C2 \
	edited_name="Changed Name" edited_dob=1990-01-01 edited_gender=FEMALE edited_aadhar=$AADHAAR_C3 $BY
details D-17 "eKYC, only fields not allowed" customer_id=$C2 $OK edited_name="Changed Name" edited_dob=1990-01-01 $BY
details D-18 "eKYC, invalid ignored field"   customer_id=$C2 $OK edited_aadhar=123 edited_pan=$PAN_C2 $BY
details D-19 "eKYC, other customer's Aadhaar ignored" customer_id=$C2 $OK edited_aadhar=$C5_AADHAAR edited_pan=$PAN_C2 $BY

details D-20 "old payload: mobile/email + name" customer_id=$C1 $OK edited_mobile=9876543210 edited_email=ravi@example.com edited_name="Ravi Kumar Reddy" $BY
details D-21 "old payload: mobile only"         customer_id=$C1 $OK edited_mobile=9876543210 $BY

details D-22 "DOB wrong format"     customer_id=$C1 $OK edited_dob=15-04-1988 $BY
details D-23 "DOB in the future"    customer_id=$C1 $OK edited_dob=$TOMORROW $BY
details D-24 "DOB over 110 years"   customer_id=$C1 $OK edited_dob=1900-01-01 $BY
details D-25 "gender short code"    customer_id=$C1 $OK edited_gender=M $BY
for a in 23456789012 123456789012 222222222222 23456789012A; do
	details D-26 "invalid Aadhaar $a" customer_id=$C1 $OK edited_aadhar=$a $BY
done
details D-27a "invalid PAN 12345"     customer_id=$C1 $OK edited_pan=12345 $BY
details D-27b "invalid PAN ABCD1234F" customer_id=$C1 $OK edited_pan=ABCD1234F $BY
details D-28 "name part over 100 chars" customer_id=$C1 $OK edited_name="Ravi $(printf 'a%.0s' $(seq 1 101))" $BY
details D-29 "several invalid fields" customer_id=$C1 $OK edited_dob=15-04-1988 edited_gender=M edited_pan=12345 $BY
details D-30 "valid name + invalid PAN (nothing saved)" customer_id=$C1 $OK edited_name="Should Not Save" edited_pan=12345 $BY

# Duplicates. Each clears C1's Aadhaar or PAN; D-01 puts them back.
details D-31 "Aadhaar of another customer" customer_id=$C1 $OK edited_aadhar=$C5_AADHAAR $BY
details D-32 "PAN of another customer"     customer_id=$C1 $OK edited_pan=$C5_PAN $BY
details D-33 "Aadhaar and PAN duplicates"  customer_id=$C1 $OK edited_aadhar=$C5_AADHAAR edited_pan=$C5_PAN $BY
details D-34 "duplicate plus other fields" customer_id=$C1 $OK edited_aadhar=$C5_AADHAAR edited_name="Should Not Save" edited_dob=1991-01-01 $BY
details D-35 "own shared Aadhaar again"    customer_id=$C4 $OK edited_aadhar=$C4_AADHAAR $BY
details D-36 "cleared and shared together" customer_id=$C4 $OK edited_aadhar=$C4_AADHAAR edited_pan=$C5_PAN $BY
details D-37 "Aadhaar held only by a MERGED customer" customer_id=$C1 $OK edited_aadhar=$M1_AADHAAR $BY
details D-38 "legacy: raw Aadhaar in aadhaar_encrypted" customer_id=$C1 $OK edited_aadhar=$L1_AADHAAR $BY
details D-39 "legacy: raw Aadhaar in aadhaar_hash"      customer_id=$C1 $OK edited_aadhar=$L2_AADHAAR $BY
details D-40 "eKYC, PAN duplicate"         customer_id=$C2 $OK edited_pan=$C5_PAN $BY
details D-99 "restore C1 after the duplicate tests" customer_id=$C1 $OK edited_aadhar=$AADHAAR_C1 edited_pan=$PAN_C1 $BY

# ========================================================== E: editcontact
contact E-01 "non-eKYC, mobile and email" customer_id=$C1 $OK ekyc_flag=false edited_mobile=9876543210 edited_email=ravi.kumar@example.com $BY
contact E-02 "mobile only"           customer_id=$C1 $OK edited_mobile=9876543211 $BY
contact E-03 "email only"            customer_id=$C1 $OK edited_email=ravi.k@example.com $BY
contact E-04 "eKYC, no restriction"  customer_id=$C2 $OK ekyc_flag=true edited_mobile=9876543212 edited_email=ekyc.user@example.com $BY
contact E-05 "customer without contact rows" customer_id=$C3 $OK edited_mobile=9876543213 edited_email=new.contact@example.com $BY
contact E-06 "replace existing mobile" customer_id=$C1 $OK edited_mobile=9876543214 $BY
contact E-07 "same values again"     customer_id=$C1 $OK edited_mobile=9876543214 $BY
contact E-08 "spaces around mobile"  customer_id=$C1 $OK "edited_mobile= 9876543215 " $BY
contact E-09 "mobile of another customer" customer_id=$C1 $OK edited_mobile=$C5_MOBILE $BY
contact E-10 "email of another customer"  customer_id=$C1 $OK edited_email=$C5_EMAIL $BY
for m in 5876543210 987654321 +919876543210 98765abcde; do
	contact E-11 "invalid mobile $m" customer_id=$C1 $OK edited_mobile=$m $BY
done
LONG_EMAIL="$(printf 'a%.0s' $(seq 1 250))@example.com"
for e in abc @ "$LONG_EMAIL"; do
	contact E-12 "invalid email ${e:0:20}" customer_id=$C1 $OK edited_email="$e" $BY
done
contact E-13 "both invalid"          customer_id=$C1 $OK edited_mobile=123 edited_email=abc $BY
contact E-14 "valid mobile + invalid email (nothing saved)" customer_id=$C1 $OK edited_mobile=9876543216 edited_email=abc $BY
contact E-15 "details fields sent to editcontact" customer_id=$C1 $OK edited_name="Should Not Save" edited_pan=ABCDE1234F edited_mobile=9876543217 $BY
contact E-16 "only details fields sent"           customer_id=$C1 $OK edited_name="Should Not Save" $BY

# ========================================================== M: DOB + gender match
# Run after D-01, which sets C1 to 1988-04-15 / MALE (D-04 changes gender to
# FEMALE, so run D-01 or D-14 last if you run M- separately).
match() { local id=$1 d=$2; shift 2; call "$id" "$d" POST "$MATCH" "$(json "$@")"; }
match M-01 "both match"            customer_id:raw=$C1 date_of_birth=1988-04-15 gender=MALE user_id=$USER_ID
match M-02 "gender differs"        customer_id:raw=$C1 date_of_birth=1988-04-15 gender=FEMALE user_id=$USER_ID
match M-03 "DOB differs"           customer_id:raw=$C1 date_of_birth=1999-01-01 gender=MALE user_id=$USER_ID
match M-04 "both differ"           customer_id:raw=$C1 date_of_birth=1999-01-01 gender=OTHER user_id=$USER_ID
match M-05 "gender case and spaces" customer_id:raw=$C1 date_of_birth=1988-04-15 "gender= male " user_id=$USER_ID
match M-06 "gender short code"     customer_id:raw=$C1 date_of_birth=1988-04-15 gender=M user_id=$USER_ID
match M-07 "DOB wrong format"      customer_id:raw=$C1 date_of_birth=15/04/1988 gender=MALE user_id=$USER_ID
match M-08 "unknown customer"      customer_id:raw=999999999 date_of_birth=1988-04-15 gender=MALE user_id=$USER_ID
match M-09a "customer_id missing"  date_of_birth=1988-04-15 gender=MALE user_id=$USER_ID
match M-09b "date_of_birth missing" customer_id:raw=$C1 gender=MALE user_id=$USER_ID
match M-09c "gender missing"       customer_id:raw=$C1 date_of_birth=1988-04-15 user_id=$USER_ID
match M-11 "customer_id as a string" customer_id=$C1 date_of_birth=1988-04-15 gender=MALE user_id=$USER_ID

if [ -z "$DRY_RUN" ]; then cat <<'SQL'
-- Log check (G-30..G-32): latest rows for your customers
SELECT log_id, customer_id, outcome, http_status, message, sent_fields, updated_fields,
       ignored_fields, cleared_fields, shared_fields, duplicate_customer_ids, warnings, created_at
FROM customer_core.customer_details_update_log
ORDER BY log_id DESC
LIMIT 50;
SQL
fi
