package client

import "testing"

// Body copied from payment_gateway_api_log (production, HTTP 202).
const pmtgwInitiatedBody = `{"status_code":202,"success":true,"message":"request accepted for processing","data":{"indent_details":{"application_id":"26","transaction_id":"PMVP85W7RE84C","transaction_note":"PLI First Premium","product_id":"1001","account_head":null,"indent_id":"YXCS63nplwlUWqLotR73","gateway":"SBIEPAY","platform":"EXTERNAL","payment_channel":"UPI","payment_mode":"UPI"},"amount":{"indent_amount":"4179","transaction_processed_amount":null,"currency":null},"status":{"indent_status":"Payment Initiated","interim_status":"Processing","final_status":null,"sub_status":null,"status_description":null},"identifiers":{"rrn":null,"arn":"NA","bank_transaction_id":null,"cin":null},"timestamps":{"indent_created_at":"2026-10-26T17:56:03.972458+05:30","transaction_processed_at":null,"indent_updated_at":"2026-10-26T17:56:21.079681+05:30"}}}`

// Same nested shape with a settled payment (values illustrative).
const pmtgwSuccessBody = `{"status_code":200,"success":true,"data":{"indent_details":{"transaction_id":"PMVP8CS9N1MV8","indent_id":"OP8fjqQ3gbd3axs8Llwb"},"amount":{"indent_amount":"4179","transaction_processed_amount":4179.5,"currency":"INR"},"status":{"indent_status":"Payment Successful","interim_status":"NA","final_status":"SUCCESS","sub_status":null,"status_description":"Payment Success"},"identifiers":{"rrn":"530912345678","arn":"NA","bank_transaction_id":"SBI987654321012","cin":null}}}`

func TestParseStatusCheckResponse_NestedNotFinal(t *testing.T) {
	out, err := ParseStatusCheckResponse([]byte(pmtgwInitiatedBody), "REQ-TXN", "REQ-IND")
	if err != nil {
		t.Fatal(err)
	}
	if out.TransactionID != "PMVP85W7RE84C" || out.IndentID != "YXCS63nplwlUWqLotR73" {
		t.Fatalf("ids = %q / %q", out.TransactionID, out.IndentID)
	}
	if out.Status.IndentStatus != "Payment Initiated" || out.Status.InterimStatus != "Processing" {
		t.Fatalf("status group lost: %+v", out.Status)
	}
	if out.Status.FinalStatus != "" || out.Status.ARN != "" || out.Status.RRN != "" || out.Status.ProcessedAmount != "" {
		t.Fatalf("null / NA must read as empty: %+v", out.Status)
	}
}

func TestParseStatusCheckResponse_NestedSuccessCarriesIdentifiers(t *testing.T) {
	out, err := ParseStatusCheckResponse([]byte(pmtgwSuccessBody), "", "")
	if err != nil {
		t.Fatal(err)
	}
	s := out.Status
	if s.FinalStatus != "SUCCESS" || s.RRN != "530912345678" || s.BankTransactionID != "SBI987654321012" || s.ProcessedAmount != "4179.5" {
		t.Fatalf("got %+v", s)
	}
	if s.ARN != "" || s.CIN != "" {
		t.Fatalf("NA / null must read as empty: %+v", s)
	}
}

func TestParseStatusCheckResponse_FlatShapeStillRead(t *testing.T) {
	body := `{"transaction_id":"T1","indent_id":"I1","status":{"final_status":"FAIL","rrn":"R1","transaction_processed_amount":"100.00"}}`
	out, err := ParseStatusCheckResponse([]byte(body), "", "")
	if err != nil {
		t.Fatal(err)
	}
	if out.TransactionID != "T1" || out.Status.FinalStatus != "FAIL" || out.Status.RRN != "R1" || out.Status.ProcessedAmount != "100.00" {
		t.Fatalf("got %+v", out)
	}
	// ids fall back to the request when the body has none
	out, _ = ParseStatusCheckResponse([]byte(`{"data":{"status":{"final_status":"NA"}}}`), "REQ-TXN", "REQ-IND")
	if out.TransactionID != "REQ-TXN" || out.IndentID != "REQ-IND" || out.Status.FinalStatus != "NA" {
		t.Fatalf("got %+v", out)
	}
	if _, err := ParseStatusCheckResponse([]byte("not json"), "", ""); err == nil {
		t.Fatal("bad body accepted")
	}
}
