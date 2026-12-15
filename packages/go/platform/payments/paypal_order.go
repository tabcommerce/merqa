package payments

import (
	"context"
	"fmt"
	"net/url"
	"slices"
	"strconv"
	"strings"
)

type paypalAmount struct {
	Currency string `json:"currency_code"`
	Value    string `json:"value"`
}

func moneyValue(m Money) paypalAmount {
	return paypalAmount{m.Currency, fmt.Sprintf("%d.%02d", m.Minor/100, m.Minor%100)}
}
func (m paypalAmount) minor(currency string) (int64, bool) {
	whole, frac, ok := strings.Cut(m.Value, ".")
	if !ok || len(frac) != 2 || whole == "" || strings.Trim(whole+frac, "0123456789") != "" || m.Currency != currency {
		return 0, false
	}
	n, err := strconv.ParseInt(whole+frac, 10, 64)
	return n, err == nil
}

type paypalLink struct{ Href, Rel string }
type paypalPayment struct {
	ID, Status string
	Final      bool   `json:"final_capture"`
	Custom     string `json:"custom_id"`
	Amount     paypalAmount
	Links      []paypalLink
	Breakdown  struct {
		Total *paypalAmount `json:"total_refunded_amount"`
	} `json:"seller_payable_breakdown"`
}
type paypalUnit struct {
	Payee struct {
		Merchant string `json:"merchant_id"`
	}

	Amount   paypalAmount
	Custom   string `json:"custom_id"`
	Payments struct{ Captures, Refunds, Authorizations []paypalPayment }
}
type paypalOrder struct {
	ID, Status, Intent string
	Units              []paypalUnit `json:"purchase_units"`
	Links              []paypalLink
	Source             map[string]any `json:"payment_source"`
}

const orderPath = "/v2/checkout/orders"

func (p *PayPalDirect) accepts(a Attempt) bool {
	return a.bound(p.merchant) && slices.Contains(SupportedCurrencies("paypal"), a.Amount.Currency)
}
func (p *PayPalDirect) Create(ctx context.Context, a Attempt, command string) (string, error) {
	if !p.accepts(a) || !token.MatchString(command) || !validPayPalHost(p.host) {
		return "", ErrInvalid
	}
	base := "https://" + p.host + "/checkout?payment_"
	experience := map[string]string{"return_url": base + "return=paypal", "cancel_url": base + "cancel=paypal", "shipping_preference": "NO_SHIPPING", "user_action": "PAY_NOW"}
	body := map[string]any{"intent": "CAPTURE", "purchase_units": []any{map[string]any{"custom_id": a.binding(), "amount": moneyValue(a.Amount)}}, "payment_source": map[string]any{"paypal": map[string]any{"experience_context": experience}}}
	var result struct{ ID string }
	err := p.request(ctx, "POST", orderPath, a.key("create", command), body, &result)
	if err != nil {
		return "", err
	}
	if !token.MatchString(result.ID) {
		return "", ErrUnknown
	}
	return result.ID, nil
}
func (p *PayPalDirect) order(ctx context.Context, a Attempt, id string) (paypalOrder, error) {
	var o paypalOrder
	if !p.accepts(a) || !token.MatchString(id) {
		return o, ErrInvalid
	}
	err := p.request(ctx, "GET", orderPath+"/"+id, "", nil, &o)
	if err != nil {
		return o, err
	}
	if o.ID != id || o.Intent != "CAPTURE" || len(o.Units) != 1 {
		return o, ErrMismatch
	}
	u := o.Units[0]
	if u.Custom != a.binding() || u.Amount != moneyValue(a.Amount) || len(u.Payments.Authorizations) > 0 {
		return o, ErrMismatch
	}
	if len(o.Source) > 0 && (len(o.Source) != 1 || o.Source["paypal"] == nil) {
		return o, ErrMismatch
	}
	return o, nil
}
func (o paypalOrder) capture(a Attempt) (paypalPayment, error) {
	captures := o.Units[0].Payments.Captures
	if len(captures) != 1 {
		return paypalPayment{}, ErrUnknown
	}
	c := captures[0]
	if !c.Final || !token.MatchString(c.ID) || c.Amount != moneyValue(a.Amount) {
		return c, ErrMismatch
	}
	return c, nil
}
func (o paypalOrder) observe(a Attempt) (Observation, error) {
	out := Observation{Reference: o.ID, Amount: a.Amount}
	if len(o.Units[0].Payments.Captures) > 0 {
		c, err := o.capture(a)
		if err != nil {
			return Observation{}, err
		}
		out.Reference = c.ID
		switch c.Status {
		case "COMPLETED":
			out.State = Captured
		case "PENDING":
			out.State = Processing
		case "DECLINED", "FAILED":
			out.State = Failed
		default:
			return Observation{}, ErrUnknown
		}
	} else {
		if len(o.Units[0].Payments.Refunds) > 0 {
			return Observation{}, ErrUnknown
		}
		switch o.Status {
		case "APPROVED":
			out.State = WalletApproved
		case "CREATED", "PAYER_ACTION_REQUIRED":
			out.State = RequiresAction
		case "VOIDED":
			out.State = Canceled
		default:
			return Observation{}, ErrUnknown
		}
	}
	return out, nil
}
func (p *PayPalDirect) CheckoutOrder(ctx context.Context, a Attempt, id string) (Observation, error) {
	o, err := p.order(ctx, a, id)
	if err != nil {
		return Observation{}, err
	}
	return o.observe(a)
}
func (p *PayPalDirect) ApprovalURL(ctx context.Context, a Attempt, id string) (string, error) {
	o, err := p.order(ctx, a, id)
	if err != nil {
		return "", err
	}
	obs, err := o.observe(a)
	if err != nil || obs.State != RequiresAction {
		return "", ErrUnknown
	}
	host := "www.sandbox.paypal.com"
	if a.Mode == "live" {
		host = "www.paypal.com"
	}
	for _, link := range o.Links {
		if link.Rel != "approve" && link.Rel != "payer-action" {
			continue
		}
		u, err := url.Parse(link.Href)
		if err == nil && u.Scheme == "https" && u.Host == host && u.User == nil && u.Path == "/checkoutnow" && u.Fragment == "" && u.RawQuery == "token="+id {
			return u.String(), nil
		}
	}
	return "", ErrUnknown
}
func (p *PayPalDirect) Abandon(ctx context.Context, a Attempt, id string) (Observation, error) {
	o, err := p.CheckoutOrder(ctx, a, id)
	if err == nil && (o.State == WalletApproved || o.State == RequiresAction) {
		o.State = Canceled
	}
	return o, err
}
func (p *PayPalDirect) LookupCapture(ctx context.Context, a Attempt, id string) (Observation, error) {
	o, err := p.order(ctx, a, id)
	if err != nil {
		return Observation{}, err
	}
	if _, err = o.capture(a); err != nil {
		return Observation{}, err
	}
	return o.observe(a)
}
func (p *PayPalDirect) Capture(ctx context.Context, a Attempt, id, command string, renew func(context.Context, Attempt, string, string) error) error {
	if !token.MatchString(command) || renew == nil {
		return ErrInvalid
	}
	o, err := p.CheckoutOrder(ctx, a, id)
	if err != nil {
		return err
	}
	if o.State != WalletApproved {
		return ErrMismatch
	}
	if err = renew(ctx, a, id, command); err != nil {
		return err
	}
	var receipt struct{ ID string }
	err = p.request(ctx, "POST", orderPath+"/"+id+"/capture", a.key("capture", command), struct{}{}, &receipt)
	if err != nil {
		return err
	}
	if receipt.ID != id {
		return ErrUnknown
	}
	return nil
}
