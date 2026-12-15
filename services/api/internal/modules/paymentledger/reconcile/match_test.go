package reconcile

import (
	"tabcommerce.io/platform/payments"
	"testing"
	"time"
)

func TestFiveMismatchKindsAreDetected(t *testing.T) {
	start := time.Unix(100, 0)
	row := payments.StatementEntry{ID: "both", Amount: 100, Currency: "EUR", Status: "completed", At: start}
	left, right, other := row, row, row
	left.ID = "ledger"
	right.ID = "provider"
	other.Amount = 99
	other.Currency = "USD"
	other.Status = "pending"
	got, err := match(start, start.Add(time.Hour), []payments.StatementEntry{left, row}, []payments.StatementEntry{right, other})
	if err != nil || len(got) != 5 {
		t.Fatal(got, err)
	}
	want := map[string]string{"missing_in_ledger": "provider", "missing_at_provider": "ledger", "amount": "both", "currency": "both", "status": "both"}
	for _, f := range got {
		if want[f.Kind] != f.ID {
			t.Fatal(f)
		}
		delete(want, f.Kind)
	}
}
func TestInFlightEntriesAreNotFindings(t *testing.T) {
	now := time.Now()
	for _, tc := range []struct {
		provider string
		age      time.Duration
	}{{"stripe", 59 * time.Minute}, {"paypal", 179 * time.Minute}} {
		start, end := window(tc.provider, now)
		got, err := match(start, end, []payments.StatementEntry{{ID: "inflight", At: now.Add(-tc.age)}}, nil)
		if err != nil || len(got) != 0 {
			t.Fatal(got, err)
		}
	}
}

func TestDuplicateAndAmountInSameWindow(t *testing.T) {
	start := time.Now()
	duplicate := payments.StatementEntry{ID: "repeated", At: start}
	expected := payments.StatementEntry{ID: "other", Amount: 100, At: start}
	actual := expected
	actual.Amount--
	got, err := match(start, start.Add(time.Hour), []payments.StatementEntry{duplicate, expected}, []payments.StatementEntry{duplicate, actual, duplicate, duplicate})
	if err != nil || len(got) != 2 || got[0].ID != "other" || got[0].Kind != "amount" || got[1].ID != "repeated" || got[1].Kind != "duplicate_at_provider" {
		t.Fatal(got, err)
	}
}
