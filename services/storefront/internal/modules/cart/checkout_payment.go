package cart

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"math/big"
	"slices"
	"strconv"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	checkoutwire "tabcommerce.io/domain/commerce/pricing/checkout"
	ledger "tabcommerce.io/domain/payments"
	"tabcommerce.io/domain/storefront"
	"tabcommerce.io/storefront/internal/modules/orders"
	"tabcommerce.io/storefront/internal/persistence/postgres/sqlc"
	"tabcommerce.io/storefront/internal/storeapi"
)

// online are the payment providers the Payments process charges, by the method a checkout names.
// The Storefront never talks to a provider: it places the order unpaid and hands Payments the intent.
var online = map[string]string{"merqa_stripe": "stripe", "merqa_paypal": "paypal"}

var onlineTitles = map[string]string{"stripe": storefront.DefaultPaymentTitle("merqa_stripe"), "paypal": "PayPal"}

var (
	errPaymentFailed = &storeapi.CheckoutError{Status: 402, Code: "payment_failed", Message: "The payment did not complete."}
	// errUnconfirmed: the answer was lost or does not name this cart's order. The order exists and may
	// be paid, so the shopper checks where it stands and never pays again blindly.
	errUnconfirmed     = &storeapi.CheckoutError{Status: 503, Code: "checkout_unconfirmed", Message: "We could not confirm your order yet. Check again in a moment."}
	errSettingsChanged = &storeapi.CheckoutError{Status: 409, Code: "payment_settings_changed", Message: "Payment settings changed — reload checkout."}
	errPayUnavailable  = &storeapi.CheckoutError{Status: 503, Code: "checkout_unavailable", Message: "Payment is temporarily unavailable. Nothing was charged; you can try again."}
)

const (
	// checkoutDeadline bounds a payment once it is detached from the shopper's request.
	checkoutDeadline = 3 * time.Minute
	// quoteLifetime is how long Payments may start charging a placed order; abandonAfterPayment is
	// when an order nobody paid gives its stock back.
	quoteLifetime       = 15 * time.Minute
	abandonAfterPayment = time.Hour
)

// providerMethods are the provider payments the merchant selected for checkout, each with what its
// page component loads from. A Storefront without a Payments process offers none.
func (s *Service) providerMethods(ctx context.Context, q *sqlc.Queries, store uuid.UUID) ([]storeapi.PaymentMethod, error) {
	if s.deps.Payments == nil {
		return nil, nil
	}
	raw, err := q.CheckoutPublicTenders(ctx)
	if err != nil {
		return nil, err
	}
	var tenders []struct {
		Provider   string `json:"provider"`
		Generation string `json:"generation"`
		Account    string `json:"account"`
		Key        string `json:"key"`
	}
	if json.Unmarshal(raw, &tenders) != nil {
		return nil, nil
	}
	var out []storeapi.PaymentMethod
	for _, t := range tenders {
		m := storeapi.PaymentMethod{ID: "merqa_" + t.Provider, Title: onlineTitles[t.Provider], Component: t.Provider, Config: map[string]any{"checkout_generation": t.Generation}}
		switch t.Provider {
		case "stripe":
			m.HasFields = true
			m.Config["publishable_key"], m.Config["stripe_generation"] = t.Key, t.Generation
			if t.Account != "" {
				m.Config["stripe_account"] = t.Account
			}
		case "paypal":
		default:
			continue
		}
		out = append(out, m)
	}
	return out, nil
}

// checkoutMethods are the methods a checkout offers: the selected providers, then the methods the store settles itself.
func (s *Service) checkoutMethods(ctx context.Context, q *sqlc.Queries, store uuid.UUID) ([]storeapi.PaymentMethod, error) {
	provider, err := s.providerMethods(ctx, q, store)
	if err != nil {
		return nil, err
	}
	own, err := paymentMethods(ctx, q, store)
	if err != nil {
		return nil, err
	}
	// Never nil: every answer carries payment_methods as an array, also when the store takes no payment.
	return append(append([]storeapi.PaymentMethod{}, provider...), own...), nil
}

type sessionGrant struct {
	Source     string `json:"source"`
	Provider   string `json:"provider"`
	Mode       string `json:"mode"`
	Merchant   string `json:"merchant"`
	Generation int64  `json:"connection_generation"`
}

// sessionOriginal is the cart's latest payment attempt as Payments journaled it.
type sessionOriginal struct {
	sessionGrant
	Mirror    int64           `json:"generation"`
	Quote     json.RawMessage `json:"quote"`
	Inventory json.RawMessage `json:"inventory"`
	Attempt   int64           `json:"attempt"`
	Revision  int64           `json:"revision"`
	Change    uuid.UUID       `json:"change"`
	Prepare   uuid.UUID       `json:"prepare"`
	AbandonAt time.Time       `json:"abandon_at"`
	Order     int64           `json:"order"`
	Funds     ledger.Funds    `json:"funds"`
	Retryable bool            `json:"retryable"`
	frozen    ledger.FrozenCheckout
}

type sessionPayment struct {
	Grant    *sessionGrant    `json:"grant"`
	Original *sessionOriginal `json:"original"`
}

func (o *sessionOriginal) intent(store, checkout uuid.UUID) ledger.CheckoutIntent {
	return ledger.CheckoutIntent{Store: store, Checkout: checkout.String(), Revision: o.Revision, Attempt: o.Attempt, Source: o.Source, Generation: o.Mirror,
		Quote: o.Quote, Inventory: o.Inventory, Change: o.Change, Prepare: o.Prepare, AbandonAt: o.AbandonAt, Provider: o.Provider, Mode: o.Mode,
		Merchant: o.Merchant, ConnectionGeneration: o.Generation}
}

// payable is the cart's order and its payment attempt, read outside any transaction.
type payable struct {
	order   sqlc.CheckoutPayableRow
	session sessionPayment
}

// waiting says a provider may still be paid for the order.
func waiting(o sqlc.CheckoutPayableRow) bool {
	if o.HasDeposit {
		return o.PaymentPart != "" && o.PaymentMethod == "merqa_stripe" && o.FundsState == "unpaid"
	}
	return online[o.PaymentMethod] != "" && o.FundsState == "unpaid" && (o.OrderState == "pending" || o.OrderState == "failed")
}

func (s *Service) payment(ctx context.Context, store, checkout uuid.UUID, provider string) (payable, error) {
	return readPayment(ctx, sqlc.New(s.deps.DB), checkout, provider)
}

func readPayment(ctx context.Context, q *sqlc.Queries, checkout uuid.UUID, provider string) (payable, error) {
	var p payable
	var err error
	if p.order, err = q.CheckoutPayable(ctx, checkout); err != nil {
		return p, err
	}
	if provider == "" {
		provider = online[p.order.PaymentMethod]
	}
	raw, err := q.CheckoutSessionPayment(ctx, sqlc.CheckoutSessionPaymentParams{CheckoutID: checkout, Provider: provider})
	if err != nil {
		return p, err
	}
	if json.Unmarshal(raw, &p.session) != nil {
		return p, errUnconfirmed
	}
	if o := p.session.Original; o != nil && (o.Order != p.order.ID || json.Unmarshal(o.Quote, &o.frozen) != nil) {
		// The attempt belongs to another order of this cart, or is not one this code wrote.
		return p, errUnconfirmed
	}
	return p, nil
}

func paymentResult(o sqlc.CheckoutPayableRow, prefix, status string, action *ledger.BuyerAction) *storeapi.Result {
	out := &storeapi.Result{Order: storeapi.ResultOrder{ID: strconv.FormatInt(o.ID, 10), Number: o.Number, Status: o.OrderState, Key: o.OrderKey,
		ReceivedURL: receivedURL(prefix, o.OrderKey)}, Payment: storeapi.Payment{Status: status}}
	if action != nil {
		out.Payment.NextAction = &storeapi.NextAction{Type: action.Type, Provider: action.Provider, Data: action.Data}
	}
	return out
}

// standing answers where the order's payment stands from what is recorded, without asking Payments.
func standing(p payable, prefix string) (*storeapi.Result, error) {
	switch o := p.session.Original; {
	case p.order.HasDeposit && p.order.FundsState == "unpaid" && o != nil && o.frozen.Quote.PaymentPart == "deposit" && o.Funds == ledger.Captured && p.order.PaymentPart == "balance":
		return paymentResult(p.order, prefix, "awaiting_payment", nil), nil
	case p.order.HasDeposit && p.order.FundsState == "refunded":
		return nil, errNotPayable
	case !waiting(p.order) && p.order.FundsState != "unpaid":
		return paymentResult(p.order, prefix, "success", nil), nil
	case !waiting(p.order):
		return nil, errNotPayable
	case o != nil && (o.Funds == ledger.Failed || o.Funds == ledger.Cancelled):
		return nil, errPaymentFailed
	}
	return paymentResult(p.order, prefix, "pending", nil), nil
}

func tenderOf(data []storeapi.KeyValue) (method, generation string, err error) {
	var found bool
	for _, kv := range data {
		switch kv.Key {
		case "merqa_payment_method":
			if found || len(kv.Value) > 255 {
				return "", "", errMethodUnavailable
			}
			method, found = kv.Value, true
		case "merqa_checkout_generation", "merqa_stripe_generation":
			if generation != "" && generation != kv.Value {
				return "", "", errSettingsChanged
			}
			generation = kv.Value
		}
	}
	return method, generation, nil
}

// pay asks the Payments process to charge the cart's placed order, or to carry on with the charge it
// already started. It holds no transaction: Payments and the provider are called with nothing locked.
// A repeated call re-sends the journaled intent, which Payments answers without charging again.
func (s *Service) pay(ctx context.Context, v visit, checkout uuid.UUID, in storeapi.SubmitInput) (*storeapi.Result, error) {
	provider := online[in.PaymentMethod]
	if provider == "" || s.deps.Payments == nil {
		return nil, errMethodUnavailable
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), checkoutDeadline)
	defer cancel()
	p, err := s.payment(ctx, v.store, checkout, provider)
	if err != nil {
		return nil, err
	}
	if !waiting(p.order) {
		return standing(p, v.sel.Prefix)
	}
	method, generation, err := tenderOf(in.PaymentData)
	if err != nil {
		return nil, err
	}
	digest := ledger.CheckoutTenderDigest(method)
	var intent ledger.CheckoutIntent
	o := p.session.Original
	nextPart := false
	if p.order.HasDeposit {
		due, balance := instalment(p.order)
		if p.order.PaymentPart == "balance" {
			due = balance
		}
		if method == "" || provider != "stripe" || due <= 0 || !confirmedInstalment(in.PaymentData, p.order.PaymentPart, due) {
			return nil, errNotPayable
		}
		if o != nil && o.frozen.Quote.PaymentPart != p.order.PaymentPart {
			if o.frozen.Quote.PaymentPart != "deposit" || p.order.PaymentPart != "balance" || o.Funds != ledger.Captured || o.frozen.TenderDigest == digest {
				return nil, errNotPayable
			}
			// Only this transition may issue a fresh intent after a capture.
			nextPart = true
		}
	}
	same := o != nil && o.Provider == provider && o.frozen.TenderDigest == digest
	switch {
	case o != nil && !nextPart && (same || !o.Retryable):
		// The attempt is under way, or it was declined and the shopper sent the same tender again.
		if !same {
			return nil, errUnconfirmed
		}
		intent = o.intent(v.store, checkout)
	default:
		g := p.session.Grant
		if g == nil || g.Provider != provider {
			return nil, errMethodUnavailable
		}
		if generation != strconv.FormatInt(g.Generation, 10) {
			return nil, errSettingsChanged
		}
		attempt := int64(1)
		if o != nil {
			attempt = o.Attempt + 1
		}
		if intent, err = newIntent(v.store, checkout, p.order, *g, attempt, in.PaymentMethod, digest); err != nil {
			return nil, err
		}
	}
	ctx, err = s.deps.Payments.WithShopper(ctx, v.store, v.Shopper.IP, v.Shopper.Challenge)
	if err != nil {
		return nil, errPayUnavailable
	}
	answer, err := s.deps.Payments.Submit(ctx, intent, method)
	if err != nil {
		return nil, paymentError(err)
	}
	return s.answered(ctx, v, checkout, answer)
}

// answered turns what Payments said into the shopper's answer, against the order as it now stands.
func (s *Service) answered(ctx context.Context, v visit, checkout uuid.UUID, answer ledger.CheckoutResult) (*storeapi.Result, error) {
	o, err := sqlc.New(s.deps.DB).CheckoutPayable(ctx, checkout)
	if err != nil || answer.Order != o.ID {
		return nil, errUnconfirmed
	}
	switch axes := answer.Axes; {
	case o.HasDeposit && o.FundsState == "unpaid" && axes.Woo == ledger.DepositReceived:
		return paymentResult(o, v.sel.Prefix, "awaiting_payment", nil), nil
	case o.HasDeposit && o.FundsState == "refunded":
		return nil, errNotPayable
	case o.FundsState != "unpaid":
		return paymentResult(o, v.sel.Prefix, "success", nil), nil
	case axes.Funds == ledger.Failed || axes.Funds == ledger.Cancelled:
		return nil, errPaymentFailed
	case axes.Stock == ledger.Shortfall && axes.Funds == ledger.Unpaid:
		// Nothing was charged: the units went to another order while this one was being placed.
		return nil, errOutOfStock
	case answer.Action != nil && axes.Funds == ledger.RequiresAction:
		return paymentResult(o, v.sel.Prefix, "pending", answer.Action), nil
	}
	return paymentResult(o, v.sel.Prefix, "pending", nil), nil
}

func paymentError(err error) error {
	switch {
	case errors.Is(err, ledger.ErrCheckoutPolicyChanged):
		return &storeapi.CheckoutError{Status: 422, Code: "acknowledgement_required", Message: "Review the current checkout acknowledgements."}
	case errors.Is(err, ledger.ErrPaymentChallenge):
		return &storeapi.CheckoutError{Status: 403, Code: "payment_challenge_required", Message: "Complete the security check to pay."}
	case errors.Is(err, ledger.ErrPaymentRate):
		seconds := 0
		var cooldown *ledger.PaymentCooldown
		if errors.As(err, &cooldown) {
			seconds = cooldown.Seconds
		}
		return &storeapi.CheckoutError{Status: 429, Code: "payment_rate_limited", Message: "Too many payment attempts. Try again later.", RetryAfter: seconds}
	}
	return errUnconfirmed
}

// amount is one part of an order's total (a line's net, a tax of it, a delivery charge), in millionths of a minor unit.
type amount struct {
	micro, minor int64
}

// allocate rounds the parts of an order to minor units that add up to its total exactly: every part is
// cut down to a whole minor unit and the units still missing go to the parts that lost the most. A
// refund of one line is later bounded by these amounts, so they must never exceed what was charged.
func allocate(parts []*amount, total int64) bool {
	var sum int64
	for _, p := range parts {
		if p.micro < 0 {
			return false
		}
		p.minor = p.micro / 1_000_000
		if p.minor > total-sum {
			return false
		}
		sum += p.minor
	}
	left := total - sum
	order := slices.Clone(parts)
	slices.SortStableFunc(order, func(a, b *amount) int { return cmp.Compare(b.micro%1_000_000, a.micro%1_000_000) })
	for _, p := range order {
		if left == 0 {
			break
		}
		if p.micro%1_000_000 == 0 {
			return false
		}
		p.minor++
		left--
	}
	return left == 0
}

func micro(v string, scale int) int64 {
	r, ok := new(big.Rat).SetString(v)
	if !ok {
		return -1
	}
	r.Mul(r, new(big.Rat).SetInt(new(big.Int).Exp(big.NewInt(10), big.NewInt(int64(scale+6)), nil)))
	n := new(big.Int).Quo(r.Num(), r.Denom())
	if !n.IsInt64() {
		return -1
	}
	return n.Int64()
}

// newIntent freezes a placed order as the payment Payments is asked to take: what is charged, for
// which lines, until when. Everything in it comes from the order, never from the shopper's request.
func newIntent(store, checkout uuid.UUID, o sqlc.CheckoutPayableRow, g sessionGrant, attempt int64, method, tender string) (ledger.CheckoutIntent, error) {
	scale := int(o.PriceDecimals)
	total := orders.Minor(o.TotalAmount, scale)
	var lines []struct {
		Product  int64  `json:"product_id"`
		Variant  int64  `json:"variant_id"`
		Quantity int64  `json:"quantity"`
		Total    string `json:"total"`
		Taxes    []struct {
			Rate  int64  `json:"rate_id"`
			Total string `json:"total"`
		} `json:"taxes"`
	}
	var shipping []struct {
		Rate  string            `json:"rate_id"`
		Total string            `json:"total"`
		Taxes map[string]string `json:"taxes"`
	}
	var billing map[string]any
	if (scale != 0 && scale != 2 && scale != 3) || total <= 0 || json.Unmarshal(o.Lines, &lines) != nil || json.Unmarshal(o.Shipping, &shipping) != nil ||
		json.Unmarshal(o.BillingAddress, &billing) != nil || len(lines) == 0 || !o.ReadAt.Valid {
		return ledger.CheckoutIntent{}, errPayUnavailable
	}
	var parts []*amount
	part := func(v string) *amount {
		p := &amount{micro: micro(v, scale)}
		parts = append(parts, p)
		return p
	}
	type taxed struct {
		net   *amount
		rates []int64
		taxes []*amount
	}
	charges := make([]taxed, 0, len(lines)+len(shipping))
	for _, l := range lines {
		c := taxed{net: part(l.Total)}
		for _, t := range l.Taxes {
			c.rates, c.taxes = append(c.rates, t.Rate), append(c.taxes, part(t.Total))
		}
		charges = append(charges, c)
	}
	for _, sh := range shipping {
		c := taxed{net: part(sh.Total)}
		for _, key := range slices.Sorted(func(yield func(string) bool) {
			for k := range sh.Taxes {
				if !yield(k) {
					return
				}
			}
		}) {
			rate, err := strconv.ParseInt(key, 10, 64)
			if err != nil {
				return ledger.CheckoutIntent{}, errPayUnavailable
			}
			c.rates, c.taxes = append(c.rates, rate), append(c.taxes, part(sh.Taxes[key]))
		}
		charges = append(charges, c)
	}
	if !allocate(parts, total) {
		return ledger.CheckoutIntent{}, errPayUnavailable
	}
	revision := int64(1)
	if o.HasDeposit {
		d, b := instalment(o)
		if d <= 0 || method != "merqa_stripe" || o.PaymentPart != "deposit" && o.PaymentPart != "balance" {
			return ledger.CheckoutIntent{}, errNotPayable
		}
		splitInstalment(parts, total, d, o.PaymentPart == "balance")
		total = d
		if o.PaymentPart == "balance" {
			revision, total = 2, b
		}
	}
	taxes := func(c taxed) []checkoutwire.PrepareAmount {
		out := []checkoutwire.PrepareAmount{}
		for i, rate := range c.rates {
			out = append(out, checkoutwire.PrepareAmount{Rate: rate, Amount: decimal(c.taxes[i].minor, scale)})
		}
		return out
	}
	quote := checkoutwire.PrepareQuote{PaymentPart: o.PaymentPart, Currency: o.Currency, PaymentMethod: method, Billing: map[string]string{}, Totals: map[string]string{"total": decimal(total, scale)},
		Items: []checkoutwire.PrepareItem{}, Shipping: []checkoutwire.PrepareShipping{}}
	for key, value := range billing {
		if text, ok := value.(string); ok && text != "" {
			quote.Billing[key] = text
		}
	}
	for i, l := range lines {
		c := charges[i]
		net := decimal(c.net.minor, scale)
		quote.Items = append(quote.Items, checkoutwire.PrepareItem{Product: l.Product, Variant: l.Variant, Quantity: l.Quantity, Subtotal: net, Total: net, Taxes: taxes(c), SubtotalTaxes: taxes(c)})
	}
	for i, sh := range shipping {
		c := charges[len(lines)+i]
		quote.Shipping = append(quote.Shipping, checkoutwire.PrepareShipping{Rate: sh.Rate, Total: decimal(c.net.minor, scale), Taxes: taxes(c)})
	}
	issued := o.ReadAt.Time.UTC().Truncate(time.Second)
	identity, err := json.Marshal(struct {
		Checkout uuid.UUID
		Order    int64
		Attempt  int64
		Quote    checkoutwire.PrepareQuote
	}{checkout, o.ID, attempt, quote})
	if err != nil {
		return ledger.CheckoutIntent{}, err
	}
	fingerprint := sha256.Sum256(identity)
	frozen, err := json.Marshal(ledger.FrozenCheckout{TenderDigest: tender, Quote: quote, Fingerprint: hex.EncodeToString(fingerprint[:]), Issued: issued,
		Expires: issued.Add(quoteLifetime), Minor: total, Scale: scale})
	if err != nil {
		return ledger.CheckoutIntent{}, err
	}
	inventory, err := json.Marshal(map[string]int64{"Order": o.ID})
	if err != nil {
		return ledger.CheckoutIntent{}, err
	}
	name := strconv.FormatInt(o.ID, 10) + "/" + strconv.FormatInt(attempt, 10)
	return ledger.CheckoutIntent{Store: store, Checkout: checkout.String(), Revision: revision, Attempt: attempt, Source: g.Source, Generation: 1, Quote: frozen,
		Inventory: inventory, Change: uuid.NewSHA1(checkout, []byte("order/"+name)), Prepare: uuid.NewSHA1(checkout, []byte("prepare/"+name)),
		AbandonAt: issued.Add(abandonAfterPayment), Provider: g.Provider, Mode: g.Mode, Merchant: g.Merchant, ConnectionGeneration: g.Generation}, nil
}

// cartCheckout is the checkout of the visit's cart, the zero UUID when the visit has no cart.
func (s *Service) cartCheckout(ctx context.Context, store uuid.UUID, token string) (uuid.UUID, error) {
	if !tokenShape.MatchString(token) {
		return uuid.Nil, nil
	}
	row, err := sqlc.New(s.deps.DB).ReadCart(ctx, sqlc.ReadCartParams{SourceID: store, SessionHash: sessionHash(token)})
	if errors.Is(err, pgx.ErrNoRows) {
		return uuid.Nil, nil
	}
	return row.CheckoutID, err
}

// waitingPayment is the provider payment of the visit's cart; errNoPayment when its order has none.
func (s *Service) waitingPayment(ctx context.Context, v visit) (payable, uuid.UUID, error) {
	checkout, err := s.cartCheckout(ctx, v.store, v.Token)
	if err != nil || checkout == uuid.Nil {
		return payable{}, uuid.Nil, cmp.Or(err, error(errNoPayment))
	}
	p, err := s.payment(ctx, v.store, checkout, "")
	if errors.Is(err, pgx.ErrNoRows) || err == nil && online[p.order.PaymentMethod] == "" {
		return payable{}, uuid.Nil, errNoPayment
	}
	return p, checkout, err
}

// CompletePayment answers where the provider payment of the visit's cart stands. It only reads: a
// return from a provider's page supplies no order, payment reference or decision.
func (s *Service) CompletePayment(ctx context.Context, v Visit) (*storeapi.Result, string, error) {
	resolved, err := s.resolve(ctx, v)
	if err != nil {
		return nil, "", err
	}
	p, _, err := s.waitingPayment(ctx, resolved)
	if err != nil {
		return nil, "", err
	}
	out, err := standing(p, resolved.sel.Prefix)
	if err != nil {
		return nil, "", err
	}
	return out, keptToken(v.Token, out), nil
}

// FinancialResume carries on with the payment the cart's order already started, after the shopper did
// what the provider asked. It cannot start a payment, change its tender or adopt another cart's order.
func (s *Service) FinancialResume(ctx context.Context, v Visit, key string) (*storeapi.Result, error) {
	return s.ResumePayment(ctx, v, key, "")
}

// ResumePayment also accepts verified order-pay visits without a cart. Only
// the original tender and the already journaled order can be continued.
func (s *Service) ResumePayment(ctx context.Context, v Visit, key, email string) (*storeapi.Result, error) {
	resolved, err := s.resolve(ctx, v)
	if err != nil {
		return nil, err
	}
	p, checkout, err := s.waitingPayment(ctx, resolved)
	if key != "" && (errors.Is(err, errNoPayment) || err == nil && p.order.OrderKey != key) {
		order, e := s.order(ctx, resolved.store, 0, key)
		if e != nil || order.Source != "admin" && !order.AwaitingCompanyPayment() || !order.CheckoutID.Valid || access(order, resolved.customer, email, s.now()) != "order" {
			return nil, errNoPayment
		}
		checkout = uuid.UUID(order.CheckoutID.Bytes)
		p, err = s.payment(ctx, resolved.store, checkout, "")
		if err == nil && p.order.ID != order.ID {
			return nil, errNoPayment
		}
	}
	if err != nil {
		return nil, err
	}
	o := p.session.Original
	if o == nil || key != "" && key != p.order.OrderKey {
		return nil, errNoPayment
	}
	if o.frozen.Quote.PaymentPart == "balance" {
		order, e := s.order(ctx, resolved.store, 0, key)
		if e != nil || order.ID != p.order.ID || order.CustomerID <= 0 || order.CustomerID != resolved.customer.ID {
			return nil, errNoPayment
		}
	}
	if !waiting(p.order) || s.deps.Payments == nil || p.order.HasDeposit && p.order.PaymentPart != o.frozen.Quote.PaymentPart {
		return standing(p, resolved.sel.Prefix)
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), checkoutDeadline)
	defer cancel()
	ctx, err = s.deps.Payments.WithShopper(ctx, resolved.store, v.Shopper.IP, v.Shopper.Challenge)
	if err != nil {
		return nil, errPayUnavailable
	}
	answer, err := s.deps.Payments.Continue(ctx, o.intent(resolved.store, checkout))
	if err != nil {
		return nil, paymentError(err)
	}
	return s.answered(ctx, resolved, checkout, answer)
}

// keptToken keeps the cart cookie while its order still waits for a payment: the cart names the checkout.
func keptToken(token string, out *storeapi.Result) string {
	if out.Payment.Status == "pending" {
		return token
	}
	return ""
}
