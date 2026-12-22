package activities

import (
	"reflect"
	"testing"
)

func TestAppendUniquePolicies(t *testing.T) {
	got := appendUniquePolicies([]string{"P1", "P2"}, []string{"P2", " ", "P3", "P3", "P1"})
	if want := []string{"P1", "P2", "P3"}; !reflect.DeepEqual(got, want) {
		t.Errorf("got %v, want %v", got, want)
	}
	if got := appendUniquePolicies([]string{"P1"}, nil); !reflect.DeepEqual(got, []string{"P1"}) {
		t.Errorf("nil extra: got %v", got)
	}
	if got := appendUniquePolicies(nil, []string{"P9"}); !reflect.DeepEqual(got, []string{"P9"}) {
		t.Errorf("nil base: got %v", got)
	}
}
