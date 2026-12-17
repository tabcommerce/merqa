package replenishment

import "time"

func (o Offer) matches(b Offer) bool {
	return o.SKU == b.SKU && o.Market == b.Market && o.Quantity == b.Quantity && o.Currency == b.Currency
}

func experiment(s Scenario, start, due time.Time, proposal Price) ([]Result, error) {
	ordinary, err := s.First.quote(0)
	if err != nil {
		return nil, err
	}
	rows := []Result{{Cycle: 1, Decision: "once", Price: &ordinary}}
	switch s.Choice {
	case "once", "interest":
		if s.OptIn || len(s.Events) != 0 {
			return nil, errInvalid
		}
		if s.Choice == "interest" {
			rows = append(rows, Result{Decision: "interest_only", Price: &proposal})
		}
		return rows, nil
	case "reminder":
		if !s.OptIn || len(s.Events) > 2 {
			return nil, errInvalid
		}
	default:
		return nil, errInvalid
	}
	rows[0].Decision = "reminder_opt_in"
	rows[0].Due = due
	accepted := false
	last := start
	for i, e := range s.Events {
		if e.At.Before(last) || e.At.Before(due) || e.Cycle != 0 {
			return nil, errInvalid
		}
		last = e.At
		switch {
		case i == 0 && e.Action == "remind":
			accepted = e.Accepted
			decision := "suppressed"
			if accepted {
				decision = "reminder_preview"
			}
			rows = append(rows, Result{Decision: decision, Due: due})
		case i == 1 && accepted && e.Action == "open" && s.First.matches(e.Offer) && e.Offer.Available >= e.Offer.Quantity:
			price, err := e.Offer.quote(0)
			if err != nil {
				return nil, err
			}
			rows = append(rows, Result{Decision: "ordinary_quote", Price: &price})
		default:
			return nil, errInvalid
		}
	}
	return rows, nil
}
