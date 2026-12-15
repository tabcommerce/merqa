package payments

import (
	"context"
	"net/http"
	"net/url"
)

type DisputeState string

const (
	DisputeOpen    DisputeState = "open"
	DisputeLost    DisputeState = "lost"
	DisputeCleared DisputeState = "cleared"
	DisputeReview  DisputeState = "review"
)

// LookupDisputes returns decisions for individual disputes, not a funds outcome
// or an instruction to ship. Absence of a previously seen dispute is not closure.
func (s *Stripe) LookupDisputes(ctx context.Context, a Attempt, payment string) (map[string]DisputeState, error) {
	ch, err := s.capturedCharge(ctx, a, payment)
	if err != nil {
		return nil, err
	}
	var list struct {
		Object string
		More   *bool `json:"has_more"`
		Data   []struct {
			Object, ID, Charge, Status string
			Intent                     string `json:"payment_intent"`
			Live                       *bool  `json:"livemode"`
		}
	}
	q := url.Values{"payment_intent": {payment}, "limit": {"100"}}
	if err := exchange(ctx, s.transport, http.MethodGet, "https://api.stripe.com/v1/disputes?"+q.Encode(), s.auth.Clone(), nil, &list); err != nil {
		return nil, err
	}
	if list.Object != "list" || list.More == nil || *list.More || len(list.Data) == 0 || len(list.Data) > 100 {
		return nil, ErrUnknown
	}
	rows := make(map[string]DisputeState, len(list.Data))
	for _, d := range list.Data {
		if d.Object != "dispute" || (!reference(d.ID, "dp_") && !reference(d.ID, "du_")) || d.Charge != ch.ID || d.Intent != payment || d.Live == nil || *d.Live != *ch.Live || rows[d.ID] != "" {
			return nil, ErrMismatch
		}
		switch d.Status {
		case "needs_response", "under_review", "warning_needs_response", "warning_under_review", "appeal_needs_response", "appeal_under_review":
			rows[d.ID] = DisputeOpen
		case "lost":
			rows[d.ID] = DisputeLost
		case "won", "warning_closed":
			rows[d.ID] = DisputeCleared
		default:
			rows[d.ID] = DisputeReview
		}
	}
	return rows, nil
}
