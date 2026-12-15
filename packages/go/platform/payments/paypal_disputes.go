package payments

import "context"

type paypalDispute struct {
	ID      string `json:"dispute_id"`
	Status  string
	State   string `json:"dispute_state"`
	Outcome struct {
		Code     string        `json:"outcome_code"`
		Refunded *paypalAmount `json:"amount_refunded"`
	} `json:"dispute_outcome"`
	Transactions []struct {
		Capture string `json:"seller_transaction_id"`
		Custom  string
		Gross   *paypalAmount `json:"gross_amount"`
		Seller  struct {
			ID string `json:"merchant_id"`
		}
	} `json:"disputed_transactions"`
}

func (d paypalDispute) decision(cap paypalPayment) DisputeState {
	switch d.Status {
	case "RESOLVED_WITH_APPEAL", "OPEN", "WAITING_FOR_BUYER_RESPONSE", "WAITING_FOR_SELLER_RESPONSE", "UNDER_REVIEW":
		return DisputeOpen
	case "RESOLVED":
		if d.State != "RESOLVED" {
			return DisputeReview
		}
		switch d.Outcome.Code {
		case "RESOLVED_BUYER_FAVOUR", "ACCEPTED":
			return DisputeLost
		case "RESOLVED_SELLER_FAVOUR", "CANCELED_BY_BUYER":
			if r := d.Outcome.Refunded; r != nil {
				if n, ok := r.minor(cap.Amount.Currency); !ok || n != 0 {
					return DisputeReview
				}
			}
			if cap.Status == "COMPLETED" || cap.Status == "REFUNDED" || cap.Status == "PARTIALLY_REFUNDED" {
				return DisputeCleared
			}
		}
	}
	return DisputeReview
}
func (p *PayPalDirect) LookupDisputes(ctx context.Context, a Attempt, order, payment string) (map[string]DisputeState, error) {
	o, err := p.order(ctx, a, order)
	if err != nil {
		return nil, err
	}
	cap, err := o.capture(a)
	if err != nil {
		return nil, err
	}
	if cap.ID != payment {
		return nil, ErrMismatch
	}
	const path = "/v1/customer/disputes"
	var list struct {
		Items []paypalDispute
		Links []paypalLink
	}
	if err = p.request(ctx, "GET", path+"?disputed_transaction_id="+payment+"&page_size=10", "", nil, &list); err != nil {
		return nil, err
	}
	if len(list.Items) == 0 || len(list.Items) >= 10 {
		return nil, ErrUnknown
	}
	for _, l := range list.Links {
		if l.Rel == "next" {
			return nil, ErrUnknown
		}
	}
	decisions := map[string]DisputeState{}
	for _, row := range list.Items {
		if !token.MatchString(row.ID) || decisions[row.ID] != "" {
			return nil, ErrMismatch
		}
		var d paypalDispute
		if err = p.request(ctx, "GET", path+"/"+row.ID, "", nil, &d); err != nil {
			return nil, err
		}
		if d.ID != row.ID || len(d.Transactions) != 1 {
			return nil, ErrMismatch
		}
		tx := d.Transactions[0]
		if tx.Capture != payment || (tx.Gross != nil && *tx.Gross != cap.Amount) || (tx.Custom != "" && tx.Custom != a.binding()) || (tx.Seller.ID != "" && tx.Seller.ID != o.Units[0].Payee.Merchant) {
			return nil, ErrMismatch
		}
		state := d.decision(cap)
		if state == DisputeCleared && (row.Status != d.Status || row.State != d.State || row.decision(cap) != state || row.Outcome.Code != d.Outcome.Code) {
			state = DisputeReview
		}
		decisions[row.ID] = state
	}
	return decisions, nil
}
