package activities

import (
	"encoding/json"
	"reflect"
	"testing"

	"customer-service/core/dto"
)

func refused(code int) dto.StoredItem {
	d, _ := json.Marshal(map[string]any{"success": false, "status_code": code})
	return dto.StoredItem{Success: false, Data: d}
}

func TestItemRefusals(t *testing.T) {
	booked := dto.StoredItem{Success: true, Data: json.RawMessage(`{"receipt_number":"R1"}`)}
	noAnswer := dto.StoredItem{Success: false, Error: "no response for this item"}
	final := []int{400, 422}

	cases := []struct {
		name       string
		items      []dto.StoredItem
		duplicate  bool
		definitive bool
	}{
		{"single 400", []dto.StoredItem{refused(400)}, false, true},
		{"400 and 422", []dto.StoredItem{refused(400), refused(422)}, false, true},
		{"one booked, rest 400", []dto.StoredItem{booked, refused(400)}, false, true},
		{"404 is not final", []dto.StoredItem{refused(404)}, false, false},
		{"400 mixed with 404", []dto.StoredItem{refused(400), refused(404)}, false, false},
		{"404 mixed with 500", []dto.StoredItem{refused(404), refused(500)}, false, false},
		{"400 mixed with 500", []dto.StoredItem{refused(400), refused(500)}, false, false},
		{"unanswered item", []dto.StoredItem{refused(400), noAnswer}, false, false},
		{"409 is a duplicate", []dto.StoredItem{refused(409)}, true, false},
		{"409 wins over 400", []dto.StoredItem{refused(400), refused(409)}, true, false},
		{"all booked", []dto.StoredItem{booked}, false, false},
		{"no items", nil, false, false},
	}
	for _, c := range cases {
		dup, def := itemRefusals(dto.StoredAuthorize{Items: c.items}, final)
		if dup != c.duplicate || def != c.definitive {
			t.Errorf("%s: duplicate=%v definitive=%v, want %v %v", c.name, dup, def, c.duplicate, c.definitive)
		}
	}

	// With 404 added to the list, a 404-only answer becomes final.
	if _, def := itemRefusals(dto.StoredAuthorize{Items: []dto.StoredItem{refused(404)}}, []int{400, 404, 422}); !def {
		t.Error("404 in the list must be final")
	}
	if !reflect.DeepEqual(defaultRejectStatuses, []int{400, 422}) {
		t.Errorf("default list = %v", defaultRejectStatuses)
	}
}

func TestParseRejectStatuses(t *testing.T) {
	if got := parseRejectStatuses(" 400, 422 ,,404"); !reflect.DeepEqual(got, []int{400, 422, 404}) {
		t.Fatalf("got %v", got)
	}
	// 409 is the duplicate signal, 5xx and junk are not refusals of the request.
	if got := parseRejectStatuses("409,500,abc,200"); len(got) != 0 {
		t.Fatalf("got %v, want none", got)
	}
	if got := parseRejectStatuses(""); len(got) != 0 {
		t.Fatalf("got %v, want none", got)
	}
}

func TestItemStatusCode(t *testing.T) {
	if c := itemStatusCode(json.RawMessage(`{"index":0,"message":"issue_ho_id must be a positive integer for CP authorize","success":false,"status_code":400}`)); c != 400 {
		t.Fatalf("got %d", c)
	}
	for _, d := range []string{"", "null", "[]", `{"message":"x"}`, "not json"} {
		if c := itemStatusCode(json.RawMessage(d)); c != 0 {
			t.Errorf("%q: got %d, want 0", d, c)
		}
	}
}
