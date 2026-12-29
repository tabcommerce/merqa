package cart

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"net/mail"
	"net/url"
	"slices"
	"strconv"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"tabcommerce.io/domain/commerce/postal"
	"tabcommerce.io/domain/platformevents"
	"tabcommerce.io/domain/storefront"
	"tabcommerce.io/domain/storefront/data"
	"tabcommerce.io/storefront/internal/modules/markets"
	"tabcommerce.io/storefront/internal/modules/orders"
	"tabcommerce.io/storefront/internal/persistence/postgres/sqlc"
	"tabcommerce.io/storefront/internal/storeapi"
)

// Order is a checkout's order as status calls answer it.
type Order struct {
	// ID is the order's internal id: kept for the server, never sent.
	ID           string `json:"-"`
	Number       string `json:"number"`
	Status       string `json:"status"`
	Total        int64  `json:"total"`
	Currency     string `json:"currency"`
	NeedsPayment bool   `json:"needs_payment"`
	ReceivedURL  string `json:"received_url,omitempty"`
}

// Status is where a cart's checkout stands (storefront-api CheckoutStatus).
type Status struct {
	PaymentPart string `json:"payment_part,omitempty"`
	State       string `json:"state"`
	Order       *Order `json:"order,omitempty"`
}

// PickupSearch is a pickup point search's answer.
type PickupSearch struct {
	RateID   string `json:"rate_id"`
	Country  string `json:"country"`
	Postcode string `json:"postcode"`
	City     string `json:"city"`
	Points   []any  `json:"points"`
}

var (
	errCompanyCatalog  = &storeapi.CheckoutError{Status: 409, Code: "cart_changed", Message: "This location’s catalog is unavailable in this market. Choose another location or shop as an individual."}
	errCompanyLocation = &storeapi.CheckoutError{Status: 409, Code: "cart_changed", Message: "This company location is no longer available. Review your cart."}
	ErrStockUnassigned = &storeapi.CheckoutError{Status: 409, Code: "stock_unassigned", Message: "Some items have no stock assigned to a shipping location. Contact the store for help."}
	errCartEmpty       = &storeapi.CheckoutError{Status: 409, Code: "cart_empty", Message: "Your cart is empty."}
	errOutOfStock      = &storeapi.CheckoutError{Status: 409, Code: "out_of_stock", Message: "Some items in your cart are no longer available. Review your cart and try again."}
	errNoPayment       = &storeapi.CheckoutError{Status: 404, Code: "no_payment", Message: "There is no payment waiting for this cart."}
	errNoPickup        = &storeapi.CheckoutError{Status: 404, Code: "pickup_rate_unavailable", Message: "This delivery option is not available for your cart."}
	// errMethodUnavailable: the store does not offer this method (any more), or cannot take it for this order.
	errMethodUnavailable = &storeapi.CheckoutError{Status: 409, Code: "payment_method_unavailable", Message: "This payment method is not available. Choose another one."}
)

// offline are the payment methods the store settles itself, outside a payment provider.
// A method the merchant gave no title keeps the built-in English one; pages show it in the shopper's
// language (storefront.PaymentTitle).
var offline = map[string]string{"cod": storefront.DefaultPaymentTitle("cod"), "bacs": storefront.DefaultPaymentTitle("bacs"),
	"cheque": storefront.DefaultPaymentTitle("cheque"), "merqa_test": storefront.DefaultPaymentTitle("merqa_test")}

// settled are the offline methods Settings › Payments offers, in Admin's order.
var settled = []string{"bacs", "cod", "cheque"}

// paymentMethods are the offline methods the merchant enabled, in the merchant's order: Settings › Payments
// first, then what the retired gateway scan of a seeded store still lists. Never nil.
func paymentMethods(ctx context.Context, q *sqlc.Queries, store uuid.UUID) ([]storeapi.PaymentMethod, error) {
	row, err := q.StorePaymentMethods(ctx)
	if err != nil {
		return nil, err
	}
	out := []storeapi.PaymentMethod{}
	if row.SamplePayment {
		out = append(out, storeapi.PaymentMethod{ID: "merqa_test", Title: offline["merqa_test"], HasFields: true, Component: "test", Config: map[string]any{"test_mode": true}})
	}
	// A group that is not a flat object of strings enables nothing.
	var settings map[string]string
	_ = json.Unmarshal(row.Settings, &settings)
	for _, id := range settled {
		if settings[id+".enabled"] != "yes" {
			continue
		}
		title := strings.TrimSpace(settings[id+".title"])
		if title == "" {
			title = offline[id]
		}
		out = append(out, storeapi.PaymentMethod{ID: id, Title: title, Description: strings.TrimSpace(settings[id+".description"])})
	}
	var gateways []struct {
		ID      string `json:"id"`
		Title   string `json:"title"`
		Enabled bool   `json:"enabled"`
	}
	_ = json.Unmarshal(row.Gateways, &gateways)
	for _, g := range gateways {
		title, ok := offline[g.ID]
		if !ok || g.ID == "merqa_test" || !g.Enabled || slices.ContainsFunc(out, func(m storeapi.PaymentMethod) bool { return m.ID == g.ID }) {
			continue
		}
		if g.Title != "" {
			title = g.Title
		}
		out = append(out, storeapi.PaymentMethod{ID: g.ID, Title: title})
	}
	return out, nil
}

func field(key, kind, autocomplete string, required bool, index int) storeapi.CheckoutField {
	return storeapi.CheckoutField{Key: key, Label: "field_" + key, Type: kind, Required: required, Autocomplete: autocomplete, Index: index}
}

// CheckoutForm is what a checkout page renders its inputs from.
func (s *Service) CheckoutForm(ctx context.Context, v Visit) (*storeapi.CheckoutForm, error) {
	resolved, err := s.resolve(ctx, v)
	if err != nil {
		return nil, err
	}
	return s.Form(ctx, resolved.store, resolved.sel)
}

// Form is the checkout form of a store's market and language.
func (s *Service) Form(ctx context.Context, store uuid.UUID, sel markets.Selection) (*storeapi.CheckoutForm, error) {
	var err error
	out := &storeapi.CheckoutForm{Countries: []storeapi.Country{}, ShippingCountries: []string{}, AddressLocale: map[string]map[string]storeapi.LocaleRule{}}
	out.Fields.Contact = []storeapi.CheckoutField{field("email", "email", "email", true, 0)}
	out.Fields.Address = []storeapi.CheckoutField{
		field("country", "country", "country", true, 1), field("first_name", "text", "given-name", true, 10),
		field("last_name", "text", "family-name", true, 20), field("company", "text", "organization", false, 30),
		field("address_1", "text", "address-line1", true, 40), field("address_2", "text", "address-line2", false, 50),
		field("city", "text", "address-level2", true, 70), field("state", "state", "address-level1", false, 80),
		field("postcode", "text", "postal-code", false, 90), field("phone", "tel", "tel", false, 100),
	}
	out.Fields.Order = []storeapi.CheckoutField{}
	q := sqlc.New(s.deps.DB)
	if out.PaymentMethods, err = s.checkoutMethods(ctx, q, store); err != nil {
		return nil, err
	}
	for i, m := range out.PaymentMethods {
		out.PaymentMethods[i].Title = storefront.PaymentTitle(m.ID, m.Title, sel.Locale)
	}
	codes := markets.Countries(sel)
	for _, code := range codes {
		out.AddressLocale[code] = localeFields(code)
		states := []storeapi.State{}
		if code == "US" {
			for postal, name := range storefront.Subdivisions(code) {
				states = append(states, storeapi.State{Code: postal, Name: name})
			}
		}
		out.Countries = append(out.Countries, storeapi.Country{Code: code, Name: markets.CountryName(code, sel.Locale), States: states})
	}
	slices.SortFunc(out.Countries, func(a, b storeapi.Country) int { return strings.Compare(a.Name, b.Name) })
	out.ShippingCountries = append(out.ShippingCountries, codes...)
	return out, nil
}

// Identical merchant texts share one checkbox. The submit must match the
// words on the current quote, even when an editor changed them mid-checkout.
func (qt *quote) downloadNotice() *storeapi.CheckoutAcknowledgement {
	var notices []string
	for _, p := range qt.lines {
		notice := strings.TrimSpace(p.row.DownloadNotice)
		if p.row.Digital && notice != "" && !slices.Contains(notices, notice) {
			notices = append(notices, notice)
		}
	}
	return deliveryNotice(notices)
}

func deliveryNotice(notices []string) *storeapi.CheckoutAcknowledgement {
	if len(notices) == 0 {
		return nil
	}
	text := strings.Join(notices, "\n")
	return &storeapi.CheckoutAcknowledgement{ID: "digital_delivery", Text: text, Required: true, Links: []data.Policy{}, Proof: fmt.Sprintf("%x", sha256.Sum256([]byte("digital_delivery\x00"+text)))}
}

func (qt *quote) digitalOnly() bool {
	if qt.needsShipping || len(qt.lines) == 0 {
		return false
	}
	for _, p := range qt.lines {
		if !p.row.Digital || !p.row.Virtual {
			return false
		}
	}
	return true
}

func (qt *quote) allowsPaymentMethod(id string) bool {
	return id != "cod" || !qt.digitalOnly()
}

// A provider may require a full billing address. For store-settled file
// orders keep the location fields for tax and omit name and street.
func (qt *quote) checkout(prefix string, methods []storeapi.PaymentMethod) storeapi.Checkout {
	out := storeapi.Checkout{Locations: qt.locations, LocationID: qt.state.LocationID, DigitalOnly: qt.digitalOnly(), Cart: qt.cart(prefix), BillingAddress: qt.state.Billing, ShippingAddress: qt.state.Shipping, NeedsShipping: qt.needsShipping,
		NeedsPayment: qt.total > 0, ShippingPackages: []storeapi.ShippingPackage{}, PaymentMethods: []string{}, CalculatedShipping: qt.destination.Country != ""}
	if n := qt.downloadNotice(); n != nil {
		out.Acknowledgements = []storeapi.CheckoutAcknowledgement{*n}
	}
	out.Problems = out.Cart.Problems
	if out.BillingAddress == nil {
		out.BillingAddress = map[string]any{}
	}
	if out.ShippingAddress == nil {
		out.ShippingAddress = map[string]any{}
	}
	if qt.catalogUnavailable {
		return out
	}
	if qt.purchase != nil {
		out.CompanyDeposit = qt.deposit
		out.CompanyTaxExempt = qt.purchase.TaxExempt
		out.CompanyReverseCharge = qt.purchase.ReverseCharge
	}
	if qt.purchase != nil && (qt.purchase.Review || qt.purchase.Terms > 0) {
		offerCard := !qt.purchase.Review && qt.deposit != nil && slices.ContainsFunc(methods, func(m storeapi.PaymentMethod) bool { return m.ID == "merqa_stripe" })
		methods = []storeapi.PaymentMethod{{ID: "company_terms"}}
		if offerCard {
			methods = append([]storeapi.PaymentMethod{{ID: "merqa_stripe"}}, methods...)
		}
		out.NeedsPayment = offerCard
	}
	for _, m := range methods {
		if qt.allowsPaymentMethod(m.ID) {
			out.PaymentMethods = append(out.PaymentMethods, m.ID)
		}
	}
	if !qt.needsShipping || len(qt.lines) == 0 {
		return out
	}
	pkg := storeapi.ShippingPackage{PackageID: "0", Name: "Shipping", Items: []storeapi.PackageItem{}, Rates: []storeapi.ShippingRate{}}
	for _, p := range qt.lines {
		if !p.row.Virtual {
			pkg.Items = append(pkg.Items, storeapi.PackageItem{Key: p.Key, Name: qt.title(p), Quantity: int(p.Quantity)})
		}
	}
	for i := range qt.rates {
		r := qt.rates[i]
		rate := storeapi.ShippingRate{RateID: shippingMethod + strconv.FormatInt(r.OptionID, 10), Name: r.Title, Description: r.DeliveryDetails, Price: r.CostMinor, Taxes: r.TaxMinor,
			Selected: qt.delivery != nil && qt.delivery.OptionID == r.OptionID, Shipments: []storeapi.RateShipment{}}
		if len(r.PickupCarriers) > 0 {
			rate.Pickup = qt.pickupRate(r)
			if rate.Selected && qt.state.Point != nil {
				rate.Pickup.Point = &qt.state.Point.SelectedPoint
			}
		}
		if qt.displayInclusive {
			rate.Price += r.TaxMinor
		}
		if r.TransitTime != nil {
			rate.TransitTime = &storeapi.TransitTime{Minimum: r.TransitTime.Minimum, Maximum: r.TransitTime.Maximum}
		}
		for _, sh := range r.Shipments {
			shipment := storeapi.RateShipment{Items: []storeapi.ShipmentItem{}, Price: sh.PriceMinor, Included: sh.Included}
			if sh.TransitTime != nil {
				shipment.TransitTime = &storeapi.TransitTime{Minimum: sh.TransitTime.Minimum, Maximum: sh.TransitTime.Maximum}
			}
			for _, l := range sh.Lines {
				shipment.Items = append(shipment.Items, storeapi.ShipmentItem{Key: l.Key, Quantity: int(l.Quantity)})
			}
			rate.Shipments = append(rate.Shipments, shipment)
		}
		pkg.Rates = append(pkg.Rates, rate)
	}
	out.ShippingPackages = append(out.ShippingPackages, pkg)
	return out
}

func (s *Service) checkoutWith(ctx context.Context, v Visit, edit func(*selection) error, check func(*quote) error) (*storeapi.Checkout, string, error) {
	resolved, err := s.resolve(ctx, v)
	if err != nil {
		return nil, "", err
	}
	qt, token, err := s.change(ctx, resolved, edit, check)
	if err != nil {
		return nil, "", err
	}
	methods, err := s.checkoutMethods(ctx, sqlc.New(s.deps.DB), resolved.store)
	if err != nil {
		return nil, "", err
	}
	out := qt.checkout(resolved.sel.Prefix, methods)
	return &out, token, nil
}

// Checkout is the visit's cart with what a checkout page needs.
func (s *Service) Checkout(ctx context.Context, v Visit) (*storeapi.Checkout, string, error) {
	return s.checkoutWith(ctx, v, nil, nil)
}

// UpdateCustomer sets the cart's addresses; a nil address keeps the one it has.
func (s *Service) UpdateCustomer(ctx context.Context, v Visit, in storeapi.CustomerInput) (*storeapi.Checkout, string, error) {
	return s.checkoutWith(ctx, v, func(sel *selection) error {
		// A buyer may need the location's catalog to find the first item.
		// Address writes still require a cart with merchandise.
		if sel.empty() && (in.LocationID == nil || in.BillingAddress != nil || in.ShippingAddress != nil) {
			return errCartEmpty
		}
		if in.LocationID != nil && *in.LocationID != sel.LocationID {
			sel.selectLocation(*in.LocationID)
		}
		if in.BillingAddress != nil {
			sel.Billing = in.BillingAddress
		}
		if in.ShippingAddress != nil {
			sel.Shipping = in.ShippingAddress
		}
		return nil
	}, func(qt *quote) error {
		if in.LocationID != nil && qt.state.LocationID != *in.LocationID {
			return errCompanyLocation
		}
		return nil
	})
}

// SelectShippingFor chooses a delivery rate the cart was offered.
func (s *Service) SelectShippingFor(ctx context.Context, v Visit, packageID, rateID string, pickup bool) (*storeapi.Checkout, string, error) {
	v.Pickup = pickup
	return s.checkoutWith(ctx, v, func(sel *selection) error {
		if sel.empty() {
			return errCartEmpty
		}
		sel.Method = rateID
		return nil
	}, func(qt *quote) error {
		if packageID != "0" || qt.state.Method != rateID {
			return &storeapi.CheckoutError{Status: 400, Code: "invalid_shipping_rate", Message: "This delivery option is not available for your cart."}
		}
		return nil
	})
}

func receivedURL(prefix, key string) string {
	if key == "" {
		return ""
	}
	return prefix + "/checkouts/thank-you?key=" + url.QueryEscape(key)
}

func invalid(fields ...storeapi.FieldError) error {
	return &storeapi.CheckoutError{Status: 422, Code: "invalid_fields", Message: "Please check the highlighted fields.", Fields: fields}
}

func validContactEmail(email string) bool {
	parsed, err := mail.ParseAddress(email)
	_, domain, _ := strings.Cut(email, "@")
	return err == nil && parsed.Address == email && len(email) <= 254 && strings.Contains(domain, ".")
}

func invalidUSState(country, code string) bool {
	return postal.InvalidUSState(country, code)
}

// addressErrors checks what every order needs of an address.
func addressErrors(kind string, a map[string]any, email bool) []storeapi.FieldError {
	var out []storeapi.FieldError
	missing := func(key, label string) {
		if address(a, key) == "" {
			out = append(out, storeapi.FieldError{Field: kind + "." + key, Message: label + " is required."})
		}
	}
	if email && !validContactEmail(address(a, "email")) {
		out = append(out, storeapi.FieldError{Field: kind + ".email", Message: "Enter a valid email address."})
	}
	missing("first_name", "First name")
	missing("last_name", "Last name")
	for _, issue := range postal.DestinationErrors(address(a, "country"), address(a, "address_1"), address(a, "city"), address(a, "state"), address(a, "postcode")) {
		out = append(out, storeapi.FieldError{Field: kind + "." + issue.Field, Message: issue.Message})
	}
	return out
}

// Submit places the cart's order. One transaction locks the cart, prices it
// again on locked stock rows, decrements the stock it routed, writes the order
// with its lines, charges, plan, ledger and first event, and empties the cart.
// Any refusal rolls all of it back.
//
// An order paid through a provider is placed unpaid with its stock untouched,
// and only once that transaction is committed is the Payments process asked to
// charge it: Payments reserves the stock, charges and settles the order. A
// repeated submit of the same cart finds the order and carries on with the
// same payment, so a lost answer never places or charges twice.
func (s *Service) Submit(ctx context.Context, v Visit, in storeapi.SubmitInput) (*storeapi.Result, string, error) {
	resolved, err := s.resolve(ctx, v)
	if err != nil {
		return nil, "", err
	}
	if !tokenShape.MatchString(v.Token) {
		return nil, "", errCartEmpty
	}
	var out *storeapi.Result
	// provider is the checkout whose placed order a provider is to be paid for, once the transaction is committed.
	var provider uuid.UUID
	err = pgx.BeginFunc(ctx, s.deps.DB, func(tx pgx.Tx) error {
		q := sqlc.New(tx)
		h, err := lock(ctx, q, resolved.store, v.Token)
		if err != nil {
			return err
		}
		if !h.found {
			return errCartEmpty
		}
		earlier, err := q.CheckoutPayable(ctx, h.checkout)
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
		ordered := err == nil
		if h.state.empty() {
			// The cart already became an order (a double submit): answer that order.
			if !ordered {
				return errCartEmpty
			}
			if online[earlier.PaymentMethod] != "" && earlier.FundsState == "unpaid" {
				// Its provider payment has no result yet, or was declined: carry on with it.
				if earlier.HasDeposit && earlier.PaymentPart == "balance" {
					out = paymentResult(earlier, resolved.sel.Prefix, "awaiting_payment", nil)
					return nil
				}
				if !waiting(earlier) {
					return errNotPayable
				}
				if h.state.Retry != nil && (in.ExpectedTotal != orders.Minor(earlier.TotalAmount, int(earlier.PriceDecimals)) || in.PaymentMethod != earlier.PaymentMethod) {
					return errChanged
				}
				provider = h.checkout
				return nil
			}
			out = paymentResult(earlier, resolved.sel.Prefix, "success", nil)
			return nil
		}
		if ordered {
			// A cart filled again after it became an order is a new purchase, with a checkout of its own:
			// the earlier order keeps its payment.
			if h.checkout, err = q.RenewCartCheckout(ctx, sqlc.RenewCartCheckoutParams{SourceID: resolved.store, SessionHash: sessionHash(v.Token)}); err != nil {
				return err
			}
		}
		h.state.Billing = in.BillingAddress
		if len(in.ShippingAddress) > 0 {
			h.state.Shipping = in.ShippingAddress
		} else {
			h.state.Shipping = map[string]any{}
			for key, value := range in.BillingAddress {
				if key != "email" {
					h.state.Shipping[key] = value
				}
			}
		}
		if note := strings.TrimSpace(in.CustomerNote); note != "" {
			h.state.Note = note
		}
		now := s.now()
		if h.state.LocationID != "" && !h.quoteExpires.After(now) {
			return errCompanyLocation
		}
		qt, err := price(ctx, q, quoteInput{pickup: resolved.Pickup, store: resolved.store, sel: resolved.sel, state: h.state, customer: resolved.customer, checkout: h.checkout, lockStock: true, now: now})
		if err != nil {
			return err
		}
		if slices.ContainsFunc(h.state.Lines, func(l line) bool { return qt.refused[l.Key] == "invalid_quantity" }) {
			return &storeapi.CheckoutError{Status: 409, Code: "cart_changed", Message: "A download is now limited to one per order. Review your cart before paying."}
		}
		if len(qt.refused) > 0 && slices.ContainsFunc(h.state.Lines, func(l line) bool { return qt.refused[l.Key] != "" }) || !qt.routed {
			return errOutOfStock
		}
		if len(qt.lines) == 0 {
			return errCartEmpty
		}
		if n := qt.downloadNotice(); n != nil {
			if !slices.Contains(in.AcceptedAcknowledgements, n.Proof) {
				return &storeapi.CheckoutError{Status: 422, Code: "acknowledgement_required", Message: "Review the current download terms."}
			}
			qt.acceptedText = n.Text
		}
		if qt.state.LocationID != in.LocationID {
			return errCompanyLocation
		}
		if qt.purchase != nil {
			if in.LocationRevision != qt.purchase.Revision || !strings.EqualFold(address(qt.state.Billing, "email"), resolved.customer.Email) {
				return errCompanyLocation
			}
			authorized, e := q.CheckPurchaseLocation(ctx, sqlc.CheckPurchaseLocationParams{LocationID: in.LocationID, Buyer: resolved.customer.ID, Expected: in.LocationRevision})
			if e != nil {
				return e
			}
			if !authorized {
				return errCompanyLocation
			}
			qt.purchase.PO = strings.TrimSpace(in.PO)
			h.state.Shipping = qt.state.Shipping
			h.state.Billing = qt.state.Billing
		} else if in.PO != "" || in.PaymentMethod == "company_terms" {
			return errMethodUnavailable
		}
		fields := addressErrors("billing_address", h.state.Billing, true)
		if qt.digitalOnly() && (qt.total == 0 || offline[in.PaymentMethod] != "") {
			fields = slices.DeleteFunc(fields, func(e storeapi.FieldError) bool {
				switch e.Field {
				case "billing_address.first_name", "billing_address.last_name", "billing_address.address_1":
					return true
				}
				return false
			})
		}
		if qt.needsShipping {
			fields = append(fields, addressErrors("shipping_address", h.state.Shipping, false)...)
		}
		if len(fields) > 0 {
			return invalid(fields...)
		}
		if h.state.Point != nil && (h.state.Method != qt.state.Method || qt.delivery == nil || len(qt.delivery.PickupCarriers) == 0) {
			return &storeapi.CheckoutError{Status: 409, Code: "cart_changed", Message: "Review your delivery option."}
		}
		if qt.needsShipping && qt.delivery == nil {
			return &storeapi.CheckoutError{Status: 409, Code: "shipping_unavailable", Message: "We can't deliver to this address. Choose another address."}
		}
		if qt.delivery != nil && len(qt.delivery.PickupCarriers) > 0 && qt.state.Point == nil {
			if qt.pointError != nil {
				return qt.pointError
			}
			return pointRequired
		}
		if in.ExpectedTotal != qt.total {
			return &storeapi.CheckoutError{Status: 409, Code: "total_changed", Message: "Your order total changed. Review it and try again."}
		}
		method := storeapi.PaymentMethod{}
		review := qt.purchase != nil && qt.purchase.Review
		cardDeposit := qt.deposit != nil && !review && in.PaymentMethod == "merqa_stripe"
		if cardDeposit && !confirmedInstalment(in.PaymentData, "deposit", qt.deposit.Amount) {
			return errNotPayable
		}
		if qt.purchase != nil && (review || qt.purchase.Terms > 0) && !cardDeposit {
			if in.PaymentMethod != "company_terms" {
				return errMethodUnavailable
			}
			method = storeapi.PaymentMethod{ID: "company_terms", Title: fmt.Sprintf("Net %d", qt.purchase.Terms)}
			if review {
				method.Title = "Awaiting approval"
			}
		} else if qt.total > 0 {
			methods, err := s.checkoutMethods(ctx, q, resolved.store)
			if err != nil {
				return err
			}
			i := slices.IndexFunc(methods, func(m storeapi.PaymentMethod) bool { return m.ID == in.PaymentMethod })
			if i < 0 || !qt.allowsPaymentMethod(in.PaymentMethod) {
				return errMethodUnavailable
			}
			method = methods[i]
			if method.ID == "merqa_test" {
				if err := samplePayment(in.PaymentData); err != nil {
					return err
				}
			}
			if online[method.ID] != "" {
				// Refuse a stale page before anything is placed: nothing was charged.
				if tender, generation, err := tenderOf(in.PaymentData); err != nil {
					return err
				} else if cardDeposit && tender == "" {
					return errMethodUnavailable
				} else if generation != method.Config["checkout_generation"] {
					return errSettingsChanged
				}
				provider = h.checkout
			}
		}
		placed, err := s.place(ctx, tx, resolved, h.checkout, qt, method)
		if err != nil {
			return err
		}
		if review {
			// Draft approval publishes the order.
		} else if provider == uuid.Nil || cardDeposit {
			err = platformevents.Publish(ctx, tx, "order.created", 0, placed.id)
		} else {
			err = platformevents.QueueProviderOrder(ctx, tx, placed.id)
		}
		if err != nil {
			return err
		}
		if placed.paid {
			if err := platformevents.Publish(ctx, tx, "order.paid", 0, placed.id); err != nil {
				return err
			}
		}
		// An order awaiting its provider payment keeps a pending conversion: Jobs announces it at the first payment.
		if !review {
			if err := s.recordConversion(ctx, tx, resolved, placed.id, placed.paid, h.state.Billing); err != nil {
				return err
			}
		}
		// The cart keeps its row, emptied: a repeated submit of the same cart finds its order by the checkout id.
		h.state = selection{}
		if method.ID == "merqa_stripe" {
			h.state.Retry = &qt.state
		}
		if _, _, err := s.save(ctx, q, resolved.store, v.Token, h, summary{}); err != nil {
			return err
		}
		out = &storeapi.Result{Order: storeapi.ResultOrder{ID: strconv.FormatInt(placed.id, 10), Number: placed.number, Status: placed.state, Key: placed.key,
			ReceivedURL: receivedURL(resolved.sel.Prefix, placed.key)}, Payment: storeapi.Payment{Status: "success"}}
		return nil
	})
	if err != nil {
		return nil, "", err
	}
	if provider != uuid.Nil {
		if out, err = s.pay(ctx, resolved, provider, in); err != nil {
			return nil, "", err
		}
		return out, keptToken(v.Token, out), nil
	}
	// The order has the cart now: the browser's cart cookie is cleared.
	return out, "", nil
}

// Status is where the visit's cart stands: "order" once it became one, else "none".
func (s *Service) Status(ctx context.Context, v Visit) (*Status, error) {
	resolved, err := s.resolve(ctx, v)
	if err != nil {
		return nil, err
	}
	if !tokenShape.MatchString(v.Token) {
		return &Status{State: "none"}, nil
	}
	q := sqlc.New(s.deps.DB)
	row, err := q.ReadCart(ctx, sqlc.ReadCartParams{SourceID: resolved.store, SessionHash: sessionHash(v.Token)})
	if errors.Is(err, pgx.ErrNoRows) {
		return &Status{State: "none"}, nil
	}
	if err != nil {
		return nil, err
	}
	placed, err := q.OrderByCheckout(ctx, row.CheckoutID)
	if errors.Is(err, pgx.ErrNoRows) {
		return &Status{State: "none"}, nil
	}
	if err != nil {
		return nil, err
	}
	o, err := orders.Read(ctx, q, resolved.store, placed.ID, "")
	if err != nil {
		return nil, err
	}
	return &Status{State: "order", Order: orderStatus(o, resolved.sel.Prefix)}, nil
}

// A sample checkout never receives a card. Reject extra fields and refuse
// unsuccessful simulations before placing an order or consuming stock.
func samplePayment(data []storeapi.KeyValue) error {
	if len(data) == 1 && data[0].Key == "merqa_test_result" {
		switch data[0].Value {
		case "1":
			return nil
		case "2":
			return &storeapi.CheckoutError{Status: 402, Code: "payment_failed", Message: "The test card was declined. Try 1 to approve."}
		case "3":
			return &storeapi.CheckoutError{Status: 422, Code: "checkout_unavailable", Message: "Simulated gateway error. Try 1 to approve."}
		}
	}
	return &storeapi.CheckoutError{Status: 422, Code: "payment_failed", Message: "Choose test card 1, 2 or 3."}
}
