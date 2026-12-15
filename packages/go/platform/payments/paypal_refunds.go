package payments

import (
	"cmp"
	"context"

	"encoding/json"
	"net/http"
	"slices"
	"strings"
)

type paypalRefundWrite struct{ ID string }

func (*paypalRefundWrite) rejected(status int, h http.Header, body []byte) error {
	var e struct {
		Name    string
		Details []struct{ Issue string }
	}
	if json.Unmarshal(body, &e) != nil {
		return nil
	}
	for _, d := range e.Details {
		if strings.Contains(strings.ReplaceAll(strings.ToUpper(d.Issue), "-", "_"), "REQUEST_ID") {
			return nil
		}
	}
	switch {
	case status == 400 && e.Name == "INVALID_REQUEST", status == 422 && e.Name == "UNPROCESSABLE_ENTITY":
		return ErrRefused
	case status == 429 && e.Name == "RATE_LIMIT_REACHED":
		return Deferred{retryAfter(h)}
	}
	return nil
}
func (p *PayPalDirect) refundUnit(ctx context.Context, a Attempt, c RefundClaim) (paypalUnit, paypalPayment, error) {
	if !c.valid(a, "") {
		return paypalUnit{}, paypalPayment{}, ErrInvalid
	}
	o, err := p.order(ctx, a, c.Order)
	if err != nil {
		return paypalUnit{}, paypalPayment{}, err
	}
	cap, err := o.capture(a)
	if err != nil {
		return paypalUnit{}, cap, err
	}
	if cap.ID != c.Payment {
		return paypalUnit{}, cap, ErrMismatch
	}
	return o.Units[0], cap, nil
}
func historyMatches(rows []paypalPayment, c RefundClaim) bool {
	type interval struct{ start, end int64 }
	var intervals []interval
	var loose []int64
	var total int64
	seen := map[string]bool{}
	for _, r := range rows {
		n, ok := r.Amount.minor(c.Amount.Currency)
		if !ok || n <= 0 || n > c.PriorRefunded-total || r.Status != "COMPLETED" || !token.MatchString(r.ID) || seen[r.ID] {
			return false
		}
		total += n
		seen[r.ID] = true
		if r.Breakdown.Total == nil {
			loose = append(loose, n)
			continue
		}
		end, ok := r.Breakdown.Total.minor(c.Amount.Currency)
		if !ok || end < n || end > c.PriorRefunded {
			return false
		}
		intervals = append(intervals, interval{end - n, end})
	}
	if total != c.PriorRefunded {
		return false
	}
	slices.SortFunc(intervals, func(a, b interval) int { return cmp.Compare(a.start, b.start) })
	end := int64(0)
	var gaps []int64
	for _, i := range intervals {
		if i.start < end {
			return false
		}
		if i.start > end {
			gaps = append(gaps, i.start-end)
		}
		end = i.end
	}
	if end < total {
		gaps = append(gaps, total-end)
	}
	slices.Sort(loose)
	slices.Reverse(loose)
	for _, n := range loose {
		placed := false
		for i, g := range gaps {
			if g >= n {
				gaps[i] -= n
				placed = true
				break
			}
		}
		if !placed {
			return false
		}
	}
	return true
}
func (p *PayPalDirect) Refund(ctx context.Context, a Attempt, c RefundClaim, start StartRefund) (string, error) {
	u, cap, err := p.refundUnit(ctx, a, c)
	if err != nil {
		return "", err
	}
	if (c.PriorRefunded == 0 && cap.Status != "COMPLETED") || (c.PriorRefunded > 0 && cap.Status != "PARTIALLY_REFUNDED") {
		return "", ErrMismatch
	}
	if !historyMatches(u.Payments.Refunds, c) {
		return "", ErrUnknown
	}
	key := a.key("refund", c.Command)
	for _, r := range u.Payments.Refunds {
		if r.Custom == key {
			return "", ErrUnknown
		}
	}
	if err = start.claim(); err != nil {
		return "", err
	}
	var receipt paypalRefundWrite
	err = p.request(ctx, "POST", "/v2/payments/captures/"+c.Payment+"/refund", key, map[string]any{"custom_id": key, "amount": moneyValue(c.Amount)}, &receipt)
	if err != nil {
		return "", err
	}
	if !token.MatchString(receipt.ID) {
		return "", ErrUnknown
	}
	return receipt.ID, nil
}
func (p *PayPalDirect) RecoverRefund(ctx context.Context, a Attempt, c RefundClaim) (RefundObservation, error) {
	return p.readRefund(ctx, a, c, "")
}
func (p *PayPalDirect) LookupRefund(ctx context.Context, a Attempt, c RefundClaim, id string) (RefundObservation, error) {
	if !token.MatchString(id) {
		return RefundObservation{}, ErrInvalid
	}
	return p.readRefund(ctx, a, c, id)
}
func (p *PayPalDirect) readRefund(ctx context.Context, a Attempt, c RefundClaim, id string) (RefundObservation, error) {
	u, _, err := p.refundUnit(ctx, a, c)
	if err != nil {
		return RefundObservation{}, err
	}
	key := a.key("refund", c.Command)
	if id == "" {
		for _, r := range u.Payments.Refunds {
			if r.Custom != key {
				continue
			}
			if id != "" || !token.MatchString(r.ID) || r.Amount != moneyValue(c.Amount) {
				return RefundObservation{}, ErrUnknown
			}
			id = r.ID
		}
		if id == "" {
			return RefundObservation{}, ErrUnknown
		}
	}
	var r paypalPayment
	if err = p.request(ctx, "GET", "/v2/payments/refunds/"+id, "", nil, &r); err != nil {
		return RefundObservation{}, err
	}
	if r.ID != id || r.Amount != moneyValue(c.Amount) || r.Custom != key {
		return RefundObservation{}, ErrMismatch
	}
	found := false
	for _, l := range r.Links {
		if l.Rel == "up" {
			if found || l.Href != p.endpoint+"/v2/payments/captures/"+c.Payment {
				return RefundObservation{}, ErrMismatch
			}
			found = true
		}
	}
	if !found {
		return RefundObservation{}, ErrMismatch
	}
	state := RefundPending
	switch r.Status {
	case "COMPLETED":
		state = RefundSucceeded
	case "PENDING":
	case "FAILED":
		state = RefundFailed
	case "CANCELLED":
		state = RefundCanceled
	default:
		return RefundObservation{}, ErrUnknown
	}
	return RefundObservation{State: state, Amount: c.Amount, Reference: id}, nil
}
