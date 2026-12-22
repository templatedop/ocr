package activities

import (
	"testing"
	"time"

	"customer-service/core/domain"
)

// The window and the customer's screen must agree: the default is the 5-minute
// indent life, above the longest polling loop (about 4 minutes) and well below the
// old 15 minutes the screen never reached.
func TestDefaultBookingWindow(t *testing.T) {
	if defaultBookingWindow != 5*time.Minute {
		t.Fatalf("defaultBookingWindow = %s, want 5m", defaultBookingWindow)
	}
}

func TestBookingWindowElapsed(t *testing.T) {
	now := time.Date(2026, 11, 10, 12, 0, 0, 0, time.UTC)
	at := func(d time.Duration) *time.Time { v := now.Add(-d); return &v }
	w := 5 * time.Minute

	cases := []struct {
		name string
		txn  domain.PaymentTransaction
		want bool
	}{
		{"inside window", domain.PaymentTransaction{IndentCreatedAt: at(4 * time.Minute)}, false},
		{"exactly at the limit", domain.PaymentTransaction{IndentCreatedAt: at(5 * time.Minute)}, false},
		{"past window", domain.PaymentTransaction{IndentCreatedAt: at(6 * time.Minute)}, true},
		{"no indent time uses row creation (inside)", domain.PaymentTransaction{CreatedAt: now.Add(-3 * time.Minute)}, false},
		{"no indent time uses row creation (past)", domain.PaymentTransaction{CreatedAt: now.Add(-2 * time.Hour)}, true},
		{"indent time wins over row creation", domain.PaymentTransaction{IndentCreatedAt: at(2 * time.Minute), CreatedAt: now.Add(-2 * time.Hour)}, false},
	}
	for _, c := range cases {
		c := c
		if got := bookingWindowElapsed(&c.txn, w, now); got != c.want {
			t.Errorf("%s: got %v, want %v", c.name, got, c.want)
		}
	}
}
