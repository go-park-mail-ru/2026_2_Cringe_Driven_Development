package billing

import (
	"testing"
	"time"

	"github.com/google/uuid"
)

// TestVerifiedStatus не пропускает чужой платёж, сумму, валюту, режим или неподтверждённое списание.
func TestVerifiedStatus(t *testing.T) {
	p := Payment{ID: uuid.New(), Amount: 85000, Test: true, ProviderID: "provider"}
	r := ProviderPayment{ID: p.ProviderID, Intent: p.ID.String(), Amount: p.Amount, Currency: "RUB", Paid: true, Test: true, Status: "succeeded"}
	if status, err := verifiedStatus(p, r); err != nil || status != "succeeded" {
		t.Fatalf("%s %v", status, err)
	}
	for _, change := range []func(*ProviderPayment){
		func(r *ProviderPayment) { r.Intent = uuid.NewString() },
		func(r *ProviderPayment) { r.ID = "another" },
		func(r *ProviderPayment) { r.Amount++ },
		func(r *ProviderPayment) { r.Currency = "USD" },
		func(r *ProviderPayment) { r.Test = false },
		func(r *ProviderPayment) { r.Paid = false },
	} {
		wrong := r
		change(&wrong)
		if _, err := verifiedStatus(p, wrong); err == nil {
			t.Fatalf("accepted %+v", wrong)
		}
	}
}

// TestMonthEnd ограничивает число дня последним днём короткого месяца.
func TestMonthEnd(t *testing.T) {
	start := time.Date(2027, 1, 31, 12, 25, 0, 0, time.UTC)
	want := time.Date(2027, 2, 28, 12, 25, 0, 0, time.UTC)
	if got := MonthEnd(start); !got.Equal(want) {
		t.Fatalf("got %s, want %s", got, want)
	}
}
