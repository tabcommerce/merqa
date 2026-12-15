package reconcile

import (
	"errors"
	"sort"
	"tabcommerce.io/platform/payments"
	"time"
)

type finding struct {
	ID       string                   `json:"txn"`
	Kind     string                   `json:"kind"`
	Expected *payments.StatementEntry `json:"expected,omitempty"`
	Actual   *payments.StatementEntry `json:"actual,omitempty"`
	Occurred time.Time                `json:"occurred"`
}

func window(provider string, now time.Time) (time.Time, time.Time) {
	now = now.UTC().Truncate(time.Second)
	lag := time.Hour
	if provider == "paypal" {
		lag = 3 * time.Hour
	}
	return now.Add(-7 * 24 * time.Hour), now.Add(-lag)
}
func index(start, end time.Time, rows []payments.StatementEntry, duplicates map[string]bool) (map[string]*payments.StatementEntry, error) {
	out := make(map[string]*payments.StatementEntry)
	for i := range rows {
		r := &rows[i]
		if r.At.Before(start) || !r.At.Before(end) {
			continue
		}
		if duplicates != nil && r.ID != "" && out[r.ID] != nil {
			duplicates[r.ID] = true
			continue
		}
		if r.ID == "" || out[r.ID] != nil {
			return nil, errors.New("ambiguous statement reference")
		}
		out[r.ID] = r
	}
	return out, nil
}
func match(start, end time.Time, ledger, statement []payments.StatementEntry) ([]finding, error) {
	left, err := index(start, end, ledger, nil)
	if err != nil {
		return nil, err
	}
	duplicates := map[string]bool{}
	right, err := index(start, end, statement, duplicates)
	if err != nil {
		return nil, err
	}
	found := []finding{}
	for id := range duplicates {
		r := right[id]
		found = append(found, finding{id, "duplicate_at_provider", left[id], r, r.At})
		delete(left, id)
		delete(right, id)
	}
	for id, l := range left {
		r := right[id]
		add := func(kind string) { found = append(found, finding{id, kind, l, r, l.At}) }
		if r == nil {
			add("missing_at_provider")
			continue
		}
		// A dispute records the case decision only. A partial hold has no
		// independent monetary amount on the original capture.
		hold := l.Status == "open" || l.Status == "cleared" || l.Status == "lost" || l.Status == "review"
		if !hold && l.Amount != r.Amount {
			add("amount")
		}
		if !hold && l.Currency != r.Currency {
			add("currency")
		}
		if l.Status != r.Status {
			add("status")
		}
		delete(right, id)
	}
	for id, r := range right {
		found = append(found, finding{id, "missing_in_ledger", nil, r, r.At})
	}
	sort.Slice(found, func(i, j int) bool {
		if found[i].ID == found[j].ID {
			return found[i].Kind < found[j].Kind
		}
		return found[i].ID < found[j].ID
	})
	return found, nil
}
