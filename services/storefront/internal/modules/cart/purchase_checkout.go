package cart

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"tabcommerce.io/domain/commerce/catalogstock"
	"tabcommerce.io/domain/commerce/replenishment"
	"tabcommerce.io/domain/platformevents"
	"tabcommerce.io/storefront/internal/modules/commerceread"
	"tabcommerce.io/storefront/internal/persistence/postgres/sqlc"
	"tabcommerce.io/storefront/internal/storeapi"
)

type PurchasePlans struct {
	Plans []PurchasePlan `json:"plans"`
}
type PurchaseInput struct {
	PlanID         uuid.UUID         `json:"plan_id"`
	Quantity       int64             `json:"quantity" minimum:"1" maximum:"999"`
	Address        map[string]string `json:"address"`
	BillingAddress map[string]string `json:"billing_address,omitempty"`
	Timezone       string            `json:"timezone" minLength:"1" maxLength:"100"`
}
type PurchaseCheckout struct {
	PurchaseInput
	ContactEmail    string    `json:"contact_email" maxLength:"254"`
	CustomerNote    string    `json:"customer_note,omitempty" maxLength:"2000"`
	QuoteDigest     string    `json:"quote_digest" pattern:"^[a-f0-9]{64}$"`
	AcceptRecurring bool      `json:"accept_recurring"`
	PaymentMethod   string    `json:"payment_method" maxLength:"255"`
	IdempotencyKey  uuid.UUID `json:"idempotency_key"`
}
type PurchaseQuote struct {
	replenishment.Quote
	PlanID             uuid.UUID `json:"plan_id"`
	PlanVersion        int64     `json:"plan_version"`
	Quantity           int64     `json:"quantity"`
	ShippingMethod     string    `json:"shipping_method"`
	ShippingMethodName string    `json:"shipping_method_name"`
	Weeks              int32     `json:"weeks"`
	DiscountBPS        int32     `json:"discount_bps"`
	Terms              string    `json:"terms"`
	NextDueAt          time.Time `json:"next_due_at"`
	QuoteDigest        string    `json:"quote_digest"`
}

func (s *Service) PurchasePlans(ctx context.Context, v Visit, product, quantity int64) (PurchasePlans, error) {
	out := PurchasePlans{Plans: []PurchasePlan{}}
	if quantity < 1 || quantity > maxQuantity {
		return out, errPurchaseInvalid
	}
	v.Pickup = false
	who, err := s.resolve(ctx, v)
	if err != nil {
		return out, err
	}
	q := sqlc.New(s.deps.DB)
	rows, err := q.AvailablePurchasePlans(ctx, sqlc.AvailablePurchasePlansParams{MarketID: cmp.Or(who.sel.Market.ID, "default"), ProductID: product})
	if err != nil || len(rows) == 0 {
		return out, err
	}
	if _, err = s.enrollmentGrant(ctx, q, uuid.Nil); errors.Is(err, errPurchaseUnavailable) {
		return out, nil
	} else if err != nil {
		return out, err
	}
	// Resolve the same market and quantity breaks as the order quote.
	// No address is available yet, so this preview excludes shipping and tax.
	catalog := q.CatalogStock()
	shop, err := catalog.NativeShop(ctx)
	if err != nil {
		return out, err
	}
	ids := make([]int64, 0, len(rows))
	for _, r := range rows {
		ids = append(ids, cmp.Or(r.CommercePurchasePlan.VariantID.Int64, product))
	}
	market, _, err := catalogstock.LoadMarket(ctx, catalog, shop, who.sel.Market.ID, ids)
	if err != nil {
		return out, err
	}
	items, err := catalog.CartProducts(ctx, ids)
	if err != nil {
		return out, err
	}
	byID := map[int64]catalogstock.CartProductsRow{}
	for _, item := range items {
		byID[item.ConcreteID] = item
	}
	titles, err := translatedTitles(ctx, q, who.sel, []int64{product})
	if err != nil {
		return out, err
	}
	for i, r := range rows {
		plan := purchasePlan(r.CommercePurchasePlan, r.CommercePurchasePlanVersion, who.sel.Locale)
		item, ok := byID[ids[i]]
		if !ok || item.ProductID != product || item.VariantID != plan.VariantID || item.Status != "active" || !item.OnlineStore || item.NeedsVariant || item.Virtual || market.Money.Currency != plan.Currency || market.Money.Decimals != 2 {
			continue
		}
		offer, err := market.Price(product, item.VariantID, item.RegularPrice, item.SalePrice, quantity)
		if err != nil {
			return out, err
		}
		regular, err := market.Price(product, item.VariantID, item.RegularPrice, "", quantity)
		if err != nil {
			return out, err
		}
		plan.OneTimeUnit = offer.Unit
		plan.Unit = purchaseUnit(regular.Unit, offer.Unit, int64(plan.DiscountBPS))
		if !regular.Visible || !offer.Visible || plan.Unit == 0 {
			continue
		}
		plan.Subtotal = plan.Unit * quantity
		plan.Image = commerceread.ImageSrc(item.Images, item.VariantImage)
		plan.ProductTitle = cmp.Or(titles[product], item.Title)
		if plan.VariantID != 0 {
			plan.VariantTitle = item.VariantTitle
		}
		out.Plans = append(out.Plans, plan)
	}
	return out, nil
}

func (s *Service) purchaseVisit(ctx context.Context, request Visit) (visit, error) {
	request.Pickup = false
	v, err := s.resolve(ctx, request)
	if err != nil {
		return visit{}, err
	}
	if v.customer.ID <= 0 || v.customer.Email == "" || v.Customer == "" {
		return visit{}, &storeapi.CheckoutError{Status: 401, Code: "sign_in_required", Message: "Sign in with your verified email to manage purchases."}
	}
	return v, nil
}

type enrollment struct {
	sourceTerms string
	answer      PurchaseQuote
	priced      *quote
	anchor      time.Time
	secondDue   time.Time
	grant       sessionGrant
}

func purchaseZone(name string) (*time.Location, error) {
	if name == "" || name == "Local" {
		return nil, errPurchaseInvalid
	}
	loc, err := time.LoadLocation(name)
	if err != nil {
		return nil, errPurchaseInvalid
	}
	return loc, nil
}

// The store, never the browser, selects the payment rail. Only the initial
// purchase may use the built-in gateway. Renewals require a provider grant.
func (s *Service) enrollmentGrant(ctx context.Context, q *sqlc.Queries, checkout uuid.UUID) (sessionGrant, error) {
	settings, err := q.StorePaymentMethods(ctx)
	if err != nil {
		return sessionGrant{}, err
	}
	if settings.SamplePayment {
		return sessionGrant{Provider: "merqa_test", Mode: "test"}, nil
	}
	if s.deps.Payments == nil {
		return sessionGrant{}, errPurchaseUnavailable
	}
	return testGrant(ctx, q, checkout)
}

func (s *Service) enrollmentQuote(ctx context.Context, q *sqlc.Queries, v visit, in PurchaseInput, checkout uuid.UUID, lock bool) (enrollment, error) {
	var e enrollment
	loc, err := purchaseZone(in.Timezone)
	if err != nil {
		return e, err
	}
	r, err := q.EnrollmentPlan(ctx, in.PlanID)
	if errors.Is(err, pgx.ErrNoRows) {
		return e, errPurchaseUnavailable
	}
	if err != nil {
		return e, err
	}
	if r.CommercePurchasePlan.MarketID != cmp.Or(v.sel.Market.ID, "default") {
		return e, errPurchaseUnavailable
	}
	e.grant, err = s.enrollmentGrant(ctx, q, checkout)
	if err != nil {
		return e, err
	}
	e.sourceTerms = r.CommercePurchasePlanVersion.Terms
	plan := purchasePlan(r.CommercePurchasePlan, r.CommercePurchasePlanVersion, v.sel.Locale)
	now := r.DbNow.Time
	e.priced, err = purchasePrice(ctx, q, v, plan, in.Quantity, in.Address, in.BillingAddress, now, checkout, lock)
	if errors.Is(err, replenishment.ErrStock) {
		return e, errOutOfStock
	}
	if err != nil {
		return e, err
	}
	y, m, d := now.In(loc).Date()
	e.anchor = time.Date(y, m, d, 0, 0, 0, 0, time.UTC)
	e.secondDue = replenishment.Resolve(e.anchor.AddDate(0, 0, int(plan.Weeks)*14).Add(9*time.Hour), loc)
	due := replenishment.Resolve(e.anchor.AddDate(0, 0, int(plan.Weeks)*7).Add(9*time.Hour), loc)
	e.answer = PurchaseQuote{Quote: purchaseAmounts(e.priced), PlanID: plan.ID, PlanVersion: plan.Version, Quantity: in.Quantity, ShippingMethod: plan.ShippingMethod, ShippingMethodName: e.priced.delivery.Title, Weeks: plan.Weeks, DiscountBPS: plan.DiscountBPS, Terms: plan.Terms, NextDueAt: due}
	// Bind consent to the exact offer, account, payment connection and address.
	raw, err := json.Marshal([]any{v.store, v.customer.ID, v.sel.Locale, in, e.sourceTerms, e.answer, e.grant})
	if err != nil {
		return e, err
	}
	e.answer.QuoteDigest = digest(string(raw))
	return e, nil
}

func (s *Service) QuotePurchase(ctx context.Context, request Visit, in PurchaseInput) (PurchaseQuote, error) {
	v, err := s.purchaseVisit(ctx, request)
	if err != nil {
		return PurchaseQuote{}, err
	}
	e, err := s.enrollmentQuote(ctx, sqlc.New(s.deps.DB), v, in, uuid.New(), false)
	return e.answer, err
}

var purchaseCard = regexp.MustCompile(`^pm_[A-Za-z0-9_]{1,252}$`)

// PurchaseDecline identifies the signed-in shopper's committed enrollment.
// It does not establish retry eligibility. Only the ledger can do that.
type PurchaseDecline struct{ ContractID uuid.UUID }

func (e *PurchaseDecline) Error() string { return errPaymentFailed.Error() }
func (e *PurchaseDecline) Unwrap() error { return errPaymentFailed }

func (s *Service) CheckoutPurchase(ctx context.Context, request Visit, in PurchaseCheckout) (*storeapi.Result, error) {
	v, err := s.purchaseVisit(ctx, request)
	if err != nil {
		return nil, err
	}
	in.ContactEmail = strings.TrimSpace(in.ContactEmail)
	if !validContactEmail(in.ContactEmail) || strings.ContainsRune(in.CustomerNote, 0) || utf8.RuneCountInString(in.CustomerNote) > 2000 {
		return nil, errPurchaseInvalid
	}
	scenario, sample := strings.CutPrefix(in.PaymentMethod, "merqa_test:")
	validSample := sample && (scenario == "1" || scenario == "2" || scenario == "3")
	if !in.AcceptRecurring || in.IdempotencyKey == uuid.Nil || (!validSample && !purchaseCard.MatchString(in.PaymentMethod)) || in.QuoteDigest == "" {
		return nil, errPurchaseInvalid
	}
	if !sample && s.deps.Payments == nil {
		return nil, errPurchaseUnavailable
	}
	contract := uuid.NewSHA1(v.store, []byte("purchase/"+strconv.FormatInt(v.customer.ID, 10)+"/"+in.IdempotencyKey.String()))
	raw, err := json.Marshal(in)
	if err != nil {
		return nil, err
	}
	fingerprint := digest(string(raw))
	checkout := uuid.New()
	var generation string
	var replay bool
	err = pgx.BeginFunc(ctx, s.deps.DB, func(tx pgx.Tx) error {
		q := sqlc.New(tx)
		if err := q.LockPurchaseEnrollment(ctx, contract); err != nil {
			return err
		}
		existing, err := q.ExistingPurchaseEnrollment(ctx, sqlc.ExistingPurchaseEnrollmentParams{ID: contract, CustomerID: v.customer.ID})
		if err == nil {
			if existing.RequestDigest != fingerprint {
				return errPurchaseChanged
			}
			replay = true
			if existing.CanSubmit {
				generation = existing.PaymentGeneration
			}
			checkout, err = uuid.Parse(existing.Checkout)
			return err
		}
		if !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
		e, err := s.enrollmentQuote(ctx, q, v, in.PurchaseInput, checkout, true)
		if err != nil {
			return err
		}
		if sample != (e.grant.Provider == "merqa_test") {
			return errPurchaseUnavailable
		}
		if sample {
			if err := samplePayment([]storeapi.KeyValue{{Key: "merqa_test_result", Value: scenario}}); err != nil {
				return err
			}
		}
		a := e.answer
		if a.QuoteDigest != in.QuoteDigest {
			return errPurchaseChanged
		}
		generation = strconv.FormatInt(e.grant.Generation, 10)
		addr, err := json.Marshal(e.priced.state.Shipping)
		if err != nil {
			return err
		}
		if err = q.EnrollPurchase(ctx, sqlc.EnrollPurchaseParams{ID: contract, CustomerID: v.customer.ID, PlanID: a.PlanID, PlanVersion: a.PlanVersion, Quantity: a.Quantity, Address: addr, Timezone: in.Timezone, AnchorDate: pgtype.Date{Time: e.anchor, Valid: true}, Weeks: a.Weeks, NextDueAt: pgtype.Timestamptz{Time: a.NextDueAt, Valid: true}}); err != nil {
			return err
		}
		if err = q.AuthorizePurchase(ctx, sqlc.AuthorizePurchaseParams{ContractID: contract, Version: 1, Terms: e.sourceTerms, DisplayedTerms: a.Terms, Locale: cmp.Or(v.sel.Locale, "en_US"), UnitCap: a.Unit, ShippingCap: a.Shipping, TotalCap: a.Total}); err != nil {
			return err
		}
		// Contact details belong to the first order. Only the authenticated
		// customer owns the agreement and receives renewal notices.
		e.priced.state.Billing["email"] = in.ContactEmail
		e.priced.state.Note = strings.TrimSpace(in.CustomerNote)
		var order int64
		if sample {
			v.Tracking = nil
			o, placeErr := s.place(ctx, tx, v, checkout, e.priced, storeapi.PaymentMethod{ID: "merqa_test", Title: offline["merqa_test"]})
			if placeErr != nil {
				return placeErr
			}
			order = o.id
			if err = platformevents.Publish(ctx, tx, "order.created", 0, order); err == nil {
				err = platformevents.Publish(ctx, tx, "order.paid", 0, order)
			}
		} else {
			order, err = s.placePurchase(ctx, tx, v, checkout, e.priced)
		}
		if err != nil {
			return err
		}
		snap, err := json.Marshal(struct {
			replenishment.Quote
			Digest      string    `json:"request_digest"`
			Generation  string    `json:"payment_generation"`
			FirstDueAt  time.Time `json:"first_due_at"`
			SecondDueAt time.Time `json:"second_due_at"`
		}{a.Quote, fingerprint, generation, a.NextDueAt, e.secondDue})
		if err != nil {
			return err
		}
		if err = q.InitialPurchaseCycle(ctx, sqlc.InitialPurchaseCycleParams{ContractID: contract, Quote: snap, OrderID: pgtype.Int8{Int64: order, Valid: true}, CheckoutID: text(checkout.String())}); err != nil {
			return err
		}
		if err := q.CustomerPurchaseEvent(ctx, sqlc.CustomerPurchaseEventParams{ContractID: contract, Version: 1, Kind: "authorized"}); err != nil || !sample {
			return err
		}
		n, err := q.ActivateSamplePurchase(ctx, contract)
		if err != nil {
			return err
		}
		if n != 1 {
			return errPurchaseUnavailable
		}
		return q.CustomerPurchaseEvent(ctx, sqlc.CustomerPurchaseEventParams{ContractID: contract, Version: 2, Kind: "activated"})
	})
	if err != nil {
		return nil, err
	}
	if sample {
		order, err := sqlc.New(s.deps.DB).CheckoutPayable(ctx, checkout)
		if err != nil {
			return nil, err
		}
		if order.PaymentMethod != "merqa_test" || order.FundsState != "paid" {
			return nil, errPurchaseUnavailable
		}
		return paymentResult(order, v.sel.Prefix, "success", nil), nil
	}
	enrolled := func(result *storeapi.Result, err error) (*storeapi.Result, error) {
		if errors.Is(err, errPaymentFailed) {
			return nil, &PurchaseDecline{ContractID: contract}
		}
		return result, err
	}
	if replay {
		p, err := s.payment(ctx, v.store, checkout, "stripe")
		if err != nil {
			return nil, err
		}
		// A shopper challenge can interrupt the first submission after
		// placement but before Payments journals an attempt. Resume only
		// that identical request and its original connection generation.
		if p.session.Original != nil || generation == "" || !waiting(p.order) {
			return enrolled(standing(p, v.sel.Prefix))
		}
	}
	return enrolled(s.pay(ctx, v, checkout, storeapi.SubmitInput{PaymentMethod: "merqa_stripe", PaymentData: []storeapi.KeyValue{{Key: "merqa_payment_method", Value: in.PaymentMethod}, {Key: "merqa_checkout_generation", Value: generation}}}))
}

// ContinuePurchase only presents the current provider challenge of the
// authenticated customer's original order. There is no new tender or attempt.
func (s *Service) ContinuePurchase(ctx context.Context, request Visit, id uuid.UUID, number string) (*storeapi.Result, error) {
	v, err := s.purchaseVisit(ctx, request)
	if err != nil {
		return nil, err
	}
	checkout, err := sqlc.New(s.deps.DB).CustomerPurchasePayment(ctx, sqlc.CustomerPurchasePaymentParams{ID: id, CustomerID: v.customer.ID, OrderNumber: number})
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, errNoPayment
	}
	if err != nil {
		return nil, err
	}
	p, err := s.payment(ctx, v.store, checkout, "stripe")
	if err != nil {
		return nil, err
	}
	if p.order.Number != number {
		return nil, errNoPayment
	}
	o := p.session.Original
	if o == nil || !waiting(p.order) || s.deps.Payments == nil {
		return standing(p, v.sel.Prefix)
	}
	if o.Provider != "stripe" || o.Mode != "test" {
		return nil, errNoPayment
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), checkoutDeadline)
	defer cancel()
	ctx, err = s.deps.Payments.WithShopper(ctx, v.store, v.Shopper.IP, v.Shopper.Challenge)
	if err != nil {
		return nil, errPayUnavailable
	}
	answer, err := s.deps.Payments.Continue(ctx, o.intent(v.store, checkout))
	if err != nil {
		return nil, paymentError(err)
	}
	return s.answered(ctx, v, checkout, answer)
}
