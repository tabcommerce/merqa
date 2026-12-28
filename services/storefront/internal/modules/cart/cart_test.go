package cart

import (
	"context"
	"errors"
	"github.com/jackc/pgx/v5/pgconn"
	"maps"
	"slices"
	"strconv"
	"sync"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"tabcommerce.io/domain/storefront"
	"tabcommerce.io/domain/storefront/data"
	"tabcommerce.io/platform/pgtest"
	"tabcommerce.io/storefront/internal/modules/commerceread"
	"tabcommerce.io/storefront/internal/modules/markets"
	"tabcommerce.io/storefront/internal/persistence/postgres/sqlc"
	"tabcommerce.io/storefront/internal/storeapi"
	"tabcommerce.io/storefront/internal/testutil/nativefixture"
)

const saveTen = `{"version":1,"action":{"kind":"percent","basis_points":1000}}`

// shop is a store with a US market that ships at a flat 5.00 and takes cash on delivery.
type shop struct {
	nativefixture.Store
	svc      *Service
	customer int64
}

func newShop(t *testing.T) shop {
	t.Helper()
	db := pgtest.Pool(t)
	s := shop{Store: nativefixture.New(t, db)}
	s.Markets(nativefixture.USMarket)
	s.FlatShipping("us", "Standard", "5")
	s.Gateways("cod", "bacs")
	s.customer = s.Customer("ada@example.test")
	s.svc = service(db, s.ID, s.customer)
	return s
}

func service(db *pgxpool.Pool, store uuid.UUID, customer int64) *Service {
	return New(Deps{DB: db,
		Host: func(context.Context, string) (uuid.UUID, error) { return store, nil },
		Markets: func(ctx context.Context, id uuid.UUID) (*data.MarketDirectory, error) {
			row, err := sqlc.New(db).CatalogStock().NativeMarkets(ctx)
			if errors.Is(err, pgx.ErrNoRows) {
				return &data.MarketDirectory{}, nil
			}
			if err != nil {
				return nil, err
			}
			return markets.BuildDirectory(row.Markets)
		},
		Customer: func(_ context.Context, _ uuid.UUID, session string) (Customer, error) {
			if session == "ada" {
				return Customer{ID: customer, Email: "ada@example.test"}, nil
			}
			return Customer{}, nil
		}})
}

func (s shop) visit(token string) Visit {
	return Visit{Host: "shop.test", Market: "us", Locale: "en_US", Token: token}
}

func (s shop) add(t *testing.T, token string, id int64, quantity int) (*storeapi.Cart, string) {
	t.Helper()
	c, token, err := s.svc.Cart(t.Context(), s.visit(token), Change{Add: id, Quantity: quantity})
	if err != nil {
		t.Fatalf("add %d: %v", id, err)
	}
	return c, token
}

var home = map[string]any{"email": "ada@example.test", "first_name": "Ada", "last_name": "Lovelace", "address_1": "1 Main St", "city": "Austin", "state": "TX", "postcode": "73301", "country": "US"}

func (s shop) addressed(t *testing.T, token string) *storeapi.Checkout {
	t.Helper()
	c, _, err := s.svc.UpdateCustomer(t.Context(), s.visit(token), storeapi.CustomerInput{BillingAddress: home, ShippingAddress: home})
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func (s shop) submit(t *testing.T, v Visit, total int64, method string) (*storeapi.Result, error) {
	t.Helper()
	out, _, err := s.svc.Submit(t.Context(), v, storeapi.SubmitInput{BillingAddress: home, ShippingAddress: home, PaymentMethod: method, ExpectedTotal: total})
	return out, err
}

func refused(err error) string {
	var checkout *storeapi.CheckoutError
	var plain *storeapi.Error
	switch {
	case errors.As(err, &checkout):
		return checkout.Code
	case errors.As(err, &plain):
		return plain.Code
	case err != nil:
		return err.Error()
	}
	return ""
}

func TestCartIsPricedInGoWithTaxShippingAndDiscounts(t *testing.T) {
	ctx := t.Context()
	s := newShop(t)
	tee := s.Product("Tee", "tee", "10")
	mug := s.Product("Mug", "mug", "4.99")
	s.Exec(`UPDATE commerce.products SET tax_status = 'none' WHERE id = $1`, mug)
	s.TaxRate("US", "", "", "20", 1, false, true)

	// Tax-exclusive prices: tax is added to the taxable line only.
	c, token := s.add(t, "", tee, 2)
	if token == "" || len(c.Items) != 1 || c.Subtotal != 2000 || c.TaxTotal != 400 || c.Total != 2400 || c.TaxIncluded || c.Currency != "USD" || !c.NeedsShipping {
		t.Fatalf("exclusive cart: %+v", c)
	}
	c, _ = s.add(t, token, mug, 1)
	if len(c.Items) != 2 || c.Subtotal != 2499 || c.TaxTotal != 400 || c.Total != 2899 {
		t.Fatalf("exempt line taxed: %+v", c)
	}
	// Adding the same item again raises its line.
	c, _ = s.add(t, token, mug, 1)
	if len(c.Items) != 2 || c.Items[1].Quantity != 2 || c.Subtotal != 2998 {
		t.Fatalf("merged line: %+v", c)
	}
	if c, _, err := s.svc.Cart(ctx, s.visit(token), Change{Update: c.Items[1].Key, Quantity: 1}); err != nil || c.Subtotal != 2499 {
		t.Fatalf("update: %+v %v", c, err)
	}

	// The address brings delivery: 5.00 and its own 20% tax.
	checkout := s.addressed(t, token)
	if len(checkout.ShippingPackages) != 1 || len(checkout.ShippingPackages[0].Rates) != 1 || !checkout.ShippingPackages[0].Rates[0].Selected {
		t.Fatalf("rates: %+v", checkout.ShippingPackages)
	}
	if rate := checkout.ShippingPackages[0].Rates[0]; rate.Price != 500 || rate.Taxes != 100 || rate.Name != "Standard" {
		t.Fatalf("rate: %+v", rate)
	}
	if got := checkout.Cart; got.ShippingTotal != 500 || got.TaxTotal != 500 || got.Total != 2499+500+500 {
		t.Fatalf("delivered cart: %+v", got)
	}
	if len(checkout.PaymentMethods) != 2 || checkout.PaymentMethods[0] != "cod" || !checkout.NeedsPayment {
		t.Fatalf("payment methods: %+v", checkout.PaymentMethods)
	}

	// A 10% code is spread over the lines; tax follows the discounted taxable line.
	s.DiscountRule("SAVE10", "Save 10%", saveTen)
	if _, _, err := s.svc.Cart(ctx, s.visit(token), Change{ApplyCode: "nope"}); refused(err) != "coupon_invalid" {
		t.Fatalf("unknown code: %v", err)
	}
	c, _, err := s.svc.Cart(ctx, s.visit(token), Change{ApplyCode: "save10"})
	if err != nil {
		t.Fatal(err)
	}
	// 10% of 24.99 floors to 2.49, apportioned by the pricing domain: tee 20.00 -> 18.01 (tax 3.60), mug 4.99 -> 4.49; delivery 5.00 + 1.00.
	if c.DiscountTotal != 249 || len(c.Discounts) != 1 || c.Discounts[0].Code != "SAVE10" || c.Discounts[0].Amount != 249 ||
		c.Items[0].Total != 1801 || c.Items[1].Total != 449 || c.TaxTotal != 360+100 || c.Total != 1801+449+360+500+100 {
		t.Fatalf("discounted cart: %+v", c)
	}
	c, _, err = s.svc.Cart(ctx, s.visit(token), Change{RemoveCode: "SAVE10"})
	if err != nil || c.DiscountTotal != 0 || len(c.Discounts) != 0 {
		t.Fatalf("code removed: %+v %v", c, err)
	}
	if c, _, err = s.svc.Cart(ctx, s.visit(token), Change{Remove: c.Items[1].Key}); err != nil || len(c.Items) != 1 {
		t.Fatalf("remove: %+v %v", c, err)
	}
}

func TestInclusiveCompoundAndMarketPrices(t *testing.T) {
	ctx := t.Context()
	s := newShop(t)
	s.Exec(`UPDATE commerce.store_settings SET prices_include_tax = true`)
	coat := s.Product("Coat", "coat", "126")
	// 5% then a compound 20% on top: 126.00 gross holds 100.00 net, 5.00 and 21.00.
	s.TaxRate("US", "", "", "5", 1, false, true)
	s.TaxRate("US", "", "", "20", 2, true, true)
	c, token := s.add(t, "", coat, 1)
	if !c.TaxIncluded || c.Subtotal != 12600 || c.TaxTotal != 2600 || c.Total != 12600 {
		t.Fatalf("inclusive compound cart: %+v", c)
	}
	checkout := s.addressed(t, token)
	// Delivery is entered net: 5.00 + 0.25 + 1.05, shown with its tax.
	if got := checkout.Cart; got.ShippingTotal != 630 || got.TaxTotal != 2600+130 || got.Total != 12600+630 {
		t.Fatalf("inclusive delivery: %+v", got)
	}

	// The French market sells the same product in euros at its rate, untaxed there.
	fr := Visit{Host: "shop.test", Market: "fr", Locale: "fr_FR"}
	c, _, err := s.svc.Cart(ctx, fr, Change{Add: coat, Quantity: 1})
	if err != nil || c.Currency != "EUR" || c.Subtotal != 6300 || c.Total != 6300 || c.Items[0].URL != "/fr/products/coat" {
		t.Fatalf("market cart: %+v %v", c, err)
	}
	if _, _, err := s.svc.Cart(ctx, Visit{Host: "shop.test", Market: "nowhere"}, Change{}); !errors.Is(err, ErrMarket) {
		t.Fatalf("unknown market: %v", err)
	}
}

func TestSubmitWritesTheOrderAndItsStockInOneTransaction(t *testing.T) {
	ctx := t.Context()
	s := newShop(t)
	tee := s.Product("Tee", "tee", "10")
	s.TrackProduct(tee, 5)
	s.TaxRate("US", "", "", "20", 1, false, true)
	s.DiscountRule("SAVE10", "Save 10%", saveTen)
	_, token := s.add(t, "", tee, 2)
	if _, _, err := s.svc.Cart(ctx, s.visit(token), Change{ApplyCode: "SAVE10"}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.svc.Cart(ctx, s.visit(token), Change{Note: "Leave at the door", SetNote: true}); err != nil {
		t.Fatal(err)
	}
	checkout := s.addressed(t, token)
	total := checkout.Cart.Total // 18.00 + 3.60 + 5.00 + 1.00
	if total != 2760 {
		t.Fatalf("total: %+v", checkout.Cart)
	}
	v := s.visit(token)
	v.Customer = "ada"

	// A refused submit leaves nothing behind.
	if _, err := s.submit(t, v, total+1, "cod"); refused(err) != "total_changed" {
		t.Fatalf("stale total: %v", err)
	}
	if _, err := s.submit(t, v, total, "merqa_stripe"); refused(err) != "payment_method_unavailable" {
		t.Fatalf("provider method: %v", err)
	}
	if _, _, err := s.svc.Submit(ctx, v, storeapi.SubmitInput{BillingAddress: map[string]any{"email": "x"}, PaymentMethod: "cod", ExpectedTotal: total}); refused(err) != "invalid_fields" {
		t.Fatalf("missing address: %v", err)
	}
	if n := s.Count(`SELECT count(*) FROM commerce.orders`); n != 0 {
		t.Fatalf("a refused submit wrote %d orders", n)
	}
	if n := s.Count(`SELECT quantity FROM commerce.stock_balances WHERE owner_id = $1`, tee); n != 5 {
		t.Fatalf("a refused submit moved stock: %d", n)
	}

	out, err := s.submit(t, v, total, "cod")
	if err != nil {
		t.Fatal(err)
	}
	if out.Order.Number == "" || out.Order.Status != "processing" || out.Payment.Status != "success" || out.Order.ReceivedURL != "/checkouts/thank-you?key="+out.Order.Key {
		t.Fatalf("result: %+v", out)
	}
	id, _ := strconv.ParseInt(out.Order.ID, 10, 64)
	var state, funds, stock, method, note, currency string
	var customer, lines, deducted, plan, events int64
	var subtotal, discount, shipping, shippingTax, tax, grand string
	if err := s.DB.QueryRow(ctx, `SELECT o.order_state, o.funds_state, o.stock_state, o.payment_method, o.customer_note, o.currency, o.customer_id,
	        o.subtotal_amount::text, o.discount_total::text, o.shipping_total::text, o.shipping_tax::text, o.tax_total::text, o.total_amount::text,
	        (SELECT count(*) FROM commerce.order_lines l WHERE l.order_id = o.id),
	        (SELECT sum(l.deducted_qty) FROM commerce.order_lines l WHERE l.order_id = o.id),
	        (SELECT count(*) FROM commerce.order_fulfillment_plans p WHERE p.order_id = o.id AND p.location_id = 1 AND p.quantity = 2),
	        (SELECT count(*) FROM commerce.order_notes n WHERE n.order_id = o.id AND n.event_key = 'placed')
	      FROM commerce.orders o WHERE o.id = $1`, id).Scan(&state, &funds, &stock, &method, &note, &currency, &customer,
		&subtotal, &discount, &shipping, &shippingTax, &tax, &grand, &lines, &deducted, &plan, &events); err != nil {
		t.Fatal(err)
	}
	if state != "processing" || funds != "unpaid" || stock != "reduced" || method != "cod" || note != "Leave at the door" || currency != "USD" || customer != s.customer ||
		subtotal != "20.000000" || discount != "2.000000" || shipping != "5.000000" || shippingTax != "1.000000" || tax != "4.600000" || grand != "27.600000" ||
		lines != 1 || deducted != 2 || plan != 1 || events != 1 {
		t.Fatalf("order: %s %s %s %s %q %s %d | %s %s %s %s %s %s | %d %d %d %d", state, funds, stock, method, note, currency, customer, subtotal, discount, shipping, shippingTax, tax, grand, lines, deducted, plan, events)
	}
	if n := s.Count(`SELECT count(*) FROM commerce.order_discounts WHERE order_id = $1 AND code = 'SAVE10' AND discount_amount = 2`, id); n != 1 {
		t.Fatal("the order's discount was not recorded")
	}
	if n := s.Count(`SELECT count(*) FROM commerce.order_shipping_lines WHERE order_id = $1 AND method_title = 'Standard' AND amount = 5 AND tax = 1`, id); n != 1 {
		t.Fatal("the order's shipping line was not recorded")
	}
	if n := s.Count(`SELECT quantity FROM commerce.stock_balances WHERE owner_id = $1`, tee); n != 3 {
		t.Fatalf("balance after the order: %d", n)
	}
	if n := s.Count(`SELECT count(*) FROM commerce.stock_movements WHERE owner_id = $1 AND delta = -2 AND before_balance = 5 AND after_balance = 3
	        AND owner_total = 3 AND reason = 'order_placed' AND reference_id = $2`, tee, out.Order.ID); n != 1 {
		t.Fatal("the stock ledger has no movement for the order")
	}

	// A repeated submit of the same cart answers the same order, and the cart is empty.
	again, err := s.submit(t, v, total, "cod")
	if err != nil || again.Order.Number != out.Order.Number {
		t.Fatalf("double submit: %+v %v", again, err)
	}
	if n := s.Count(`SELECT count(*) FROM commerce.orders`); n != 1 {
		t.Fatalf("%d orders after a double submit", n)
	}
	if status, err := s.svc.Status(ctx, v); err != nil || status.State != "order" || status.Order.Number != out.Order.Number || status.Order.Total != total {
		t.Fatalf("status: %+v %v", status, err)
	}

	// The order page: the customer's own order opens, a stranger with a customer order's key must sign in.
	received, err := s.svc.Receipt(ctx, v, 0, out.Order.Key, "")
	if err != nil || received.State != "order" || received.Order.Number != out.Order.Number || received.Order.Totals.Total != total || received.Order.Totals.Discount != 200 ||
		received.Order.Totals.Shipping != 500 || received.Order.Totals.Tax != 460 || len(received.Order.LineItems) != 1 || received.Order.LineItems[0].Total != 1800 ||
		received.Order.ConfirmationSent || received.Order.TaxIncluded || received.Order.Email != "ada@example.test" || received.Order.BillingAddress.CountryCode != "US" || received.Order.ID != "" {
		t.Fatalf("receipt: %+v %v", received, err)
	}
	s.Exec(`INSERT INTO notification_deliveries(event_id,order_id,template,state,accepted_at) VALUES(gen_random_uuid(),$1,'customer_processing_order','accepted',now())`, id)
	if received, err := s.svc.Receipt(ctx, v, 0, out.Order.Key, ""); err != nil || !received.Order.ConfirmationSent {
		t.Fatalf("accepted confirmation missing: %v", err)
	}
	if stranger, err := s.svc.Receipt(ctx, s.visit(""), 0, out.Order.Key, ""); err != nil || stranger.State != "login_required" || stranger.Order != nil {
		t.Fatalf("stranger: %+v %v", stranger, err)
	}
	if _, err := s.svc.Receipt(ctx, v, 0, "order_wrong", ""); refused(err) != "no_order" {
		t.Fatalf("wrong key: %v", err)
	}

	// Cancelling the unpaid order returns its units and writes the ledger.
	if err := s.svc.CancelOrder(ctx, s.ID, s.customer+1, id); err == nil {
		t.Fatal("another customer cancelled the order")
	}
	if err := s.svc.CancelOrder(ctx, s.ID, s.customer, id); err != nil {
		t.Fatal(err)
	}
	if n := s.Count(`SELECT quantity FROM commerce.stock_balances WHERE owner_id = $1`, tee); n != 5 {
		t.Fatalf("balance after the cancellation: %d", n)
	}
	if n := s.Count(`SELECT count(*) FROM commerce.orders WHERE id = $1 AND order_state = 'cancelled' AND stock_state = 'released' AND cancelled_at IS NOT NULL`, id); n != 1 {
		t.Fatal("the order is not cancelled")
	}
	if n := s.Count(`SELECT count(*) FROM commerce.stock_movements WHERE owner_id = $1 AND delta = 2 AND reason = 'order_cancelled'`, tee); n != 1 {
		t.Fatal("the cancellation has no ledger movement")
	}
	if err := s.svc.CancelOrder(ctx, s.ID, s.customer, id); err == nil {
		t.Fatal("an order was cancelled twice")
	}
}

func TestConcurrentOrdersNeverOversell(t *testing.T) {
	ctx := t.Context()
	s := newShop(t)
	tee := s.Product("Tee", "tee", "10")
	s.TrackProduct(tee, 3)
	const shoppers = 8
	tokens := make([]string, shoppers)
	var total int64
	for i := range tokens {
		_, tokens[i] = s.add(t, "", tee, 1)
		total = s.addressed(t, tokens[i]).Cart.Total
	}
	results := make([]error, shoppers)
	var wg sync.WaitGroup
	for i := range tokens {
		wg.Go(func() {
			_, _, results[i] = s.svc.Submit(ctx, s.visit(tokens[i]), storeapi.SubmitInput{BillingAddress: home, ShippingAddress: home, PaymentMethod: "cod", ExpectedTotal: total})
		})
	}
	wg.Wait()
	placed := 0
	for _, err := range results {
		switch refused(err) {
		case "":
			placed++
		case "out_of_stock":
		default:
			t.Fatalf("unexpected refusal: %v", err)
		}
	}
	if placed != 3 {
		t.Fatalf("%d orders placed for 3 units", placed)
	}
	if n := s.Count(`SELECT quantity FROM commerce.stock_balances WHERE owner_id = $1`, tee); n != 0 {
		t.Fatalf("balance: %d", n)
	}
	if n := s.Count(`SELECT count(*) FROM commerce.orders`); n != 3 {
		t.Fatalf("orders: %d", n)
	}
	if n := s.Count(`SELECT COALESCE(sum(delta), 0) FROM commerce.stock_movements WHERE owner_id = $1`, tee); n != -3 {
		t.Fatalf("ledger: %d", n)
	}
	// The cart page already says so: the item is gone and cannot be added.
	if _, _, err := s.svc.Cart(ctx, s.visit(""), Change{Add: tee, Quantity: 1}); refused(err) != "out_of_stock" {
		t.Fatalf("sold out add: %v", err)
	}
}

func TestPrivateVariantsCannotBeBought(t *testing.T) {
	ctx := t.Context()
	s := newShop(t)
	shirt := s.Variable("Shirt", "shirt", "Size", "S", "M")
	small := s.Variant(shirt, "S", "20", "publish")
	medium := s.Variant(shirt, "M", "20", "private")

	// A private variant is not a thing the cart knows, and the variable product itself is not a line.
	if _, _, err := s.svc.Cart(ctx, s.visit(""), Change{Add: medium, Quantity: 1}); refused(err) != "product_unavailable" {
		t.Fatalf("private variant added: %v", err)
	}
	if _, _, err := s.svc.Cart(ctx, s.visit(""), Change{Add: shirt, Quantity: 1}); refused(err) != "product_unavailable" {
		t.Fatalf("variable product added without a variant: %v", err)
	}
	c, token := s.add(t, "", small, 1)
	if len(c.Items) != 1 || c.Items[0].ID != small || c.Items[0].Characteristics != "S" || c.Items[0].URL != "/products/shirt?variant="+strconv.FormatInt(small, 10) {
		t.Fatalf("published variant: %+v", c.Items)
	}
	total := s.addressed(t, token).Cart.Total

	// The merchant makes the variant private while it sits in a cart: it cannot be ordered.
	s.Exec(`UPDATE commerce.product_variants SET status = 'private' WHERE id = $1`, small)
	if _, err := s.submit(t, s.visit(token), total, "cod"); refused(err) != "out_of_stock" {
		t.Fatalf("private variant ordered: %v", err)
	}
	if n := s.Count(`SELECT count(*) FROM commerce.orders`); n != 0 {
		t.Fatalf("%d orders hold a private variant", n)
	}
	// The next read takes it out of the cart and says so.
	c, _, err := s.svc.Cart(ctx, s.visit(token), Change{})
	if err != nil || len(c.Items) != 0 || len(c.Problems) != 1 || c.Problems[0].Code != "item_unavailable" {
		t.Fatalf("cart with a private variant: %+v %v", c, err)
	}
}

func TestCartTriggerRefusals(t *testing.T) {
	for message, code := range map[string]string{"restoration outcome pending": "cart_restoring", "checkout has an original payment attempt": "checkout_in_progress"} {
		err := cartWriteError(&pgconn.PgError{Code: "P0001", Message: message})
		var refusal *storeapi.CheckoutError
		if !errors.As(err, &refusal) || refusal.Status != 409 || refusal.Code != code {
			t.Fatal(err)
		}
	}
}

func TestCheckoutPostcodePolicy(t *testing.T) {
	for _, tc := range []struct {
		cc, zip string
		valid   bool
	}{
		{"DE", "", false}, {"DE", "1234", false}, {"DE", "10115", true}, {"AT", "", false}, {"AT", "1010", true}, {"CH", "", false}, {"CH", "80000", false}, {"US", "ABCDE", false}, {"CA", "K1A 0B1", true}, {"HK", "", true},
	} {
		a := map[string]any{"country": tc.cc, "postcode": tc.zip}
		valid := true
		for _, e := range addressErrors("shipping", a, false) {
			if e.Field == "shipping.postcode" {
				valid = false
			}
		}
		if valid != tc.valid {
			t.Errorf("%s %q valid=%t", tc.cc, tc.zip, valid)
		}
	}
	s := newShop(t)
	form, err := s.svc.CheckoutForm(t.Context(), s.visit(""))
	if err != nil {
		t.Fatal(err)
	}
	us := form.AddressLocale["US"]["postcode"]
	if form.Fields.Contact[0].Label != "field_email" || us.Required == nil || !*us.Required || us.Pattern == "" {
		t.Fatalf("missing label key or US postcode rule")
	}
	de := localeFields("DE")
	if *de["postcode"].Index >= *de["city"].Index {
		t.Fatal("German postcode must precede city")
	}
}

func TestOrderKeepsTheSelectedOptionAtCheckout(t *testing.T) {
	s := newShop(t)
	product := s.Variable("Shirt", "option-snapshot", "Size", "Large")
	variant := s.Variant(product, "Large", "20", "publish")
	s.Exec("UPDATE commerce.product_variants SET title='Shirt' WHERE id=$1", variant)
	cart, token := s.add(t, "", variant, 1)
	if len(cart.Items) != 1 || cart.Items[0].Characteristics != "Large" {
		t.Fatalf("cart selections: %+v", cart.Items)
	}
	total := s.addressed(t, token).Cart.Total
	if _, err := s.submit(t, s.visit(token), total, "cod"); err != nil {
		t.Fatal(err)
	}
	s.Exec("UPDATE commerce.product_option_values SET name='L' WHERE name='Large'")
	var snapshot string
	if err := s.DB.QueryRow(t.Context(), "SELECT variant_title FROM commerce.order_lines WHERE variant_id=$1", variant).Scan(&snapshot); err != nil || snapshot != "Large" {
		t.Fatalf("order selection %q: %v", snapshot, err)
	}
}

func TestTranslatedCartAndCheckout(t *testing.T) {
	s := newShop(t)
	s.Exec(`UPDATE store_markets SET markets=jsonb_set(markets,'{0,languages}','["en_US","de_DE"]')`)
	product := s.Variable("Shirt", "shirt", "Size", "Large")
	variant := s.Variant(product, "Large", "20", "publish")
	s.Exec(`INSERT INTO commerce.translation_fields(source_id,object_type,object_id,market_id,locale,field,value,source_digest,revision)
 SELECT $1,k,i,'us','de_DE','name',v,repeat('a',64),gen_random_uuid() FROM (
 SELECT 'product_option' k,id i,'Größe' v FROM commerce.product_options WHERE product_id=$2
 UNION ALL SELECT 'product_option_value',id,'Groß' FROM commerce.product_option_values WHERE name='Large') t`, s.ID, product)
	s.Exec(`INSERT INTO commerce.translation_fields(source_id,object_type,object_id,market_id,locale,field,value,source_digest,revision)
 VALUES($1,'product',$2,'','de_DE','title','Hemd',repeat('a',64),gen_random_uuid())`, s.ID, product)
	source, token := s.add(t, "", variant, 1)
	if source.Items[0].Characteristics != "Large" || source.Items[0].Title != "Shirt" {
		t.Fatal(source.Items)
	}
	visit := s.visit(token)
	visit.Locale = "de_DE"
	cart, _, err := s.svc.Cart(t.Context(), visit, Change{})
	if err != nil {
		t.Fatal(err)
	}
	checkout, _, err := s.svc.UpdateCustomer(t.Context(), visit, storeapi.CustomerInput{BillingAddress: home, ShippingAddress: home})
	if err != nil {
		t.Fatal(err)
	}
	for _, item := range []storeapi.Item{cart.Items[0], checkout.Cart.Items[0]} {
		if item.Characteristics != "Groß" || item.Options[0].Name != "Größe" || item.Options[0].Value != "Groß" || item.Title != "Hemd" {
			t.Errorf("%+v", item)
		}
	}
	if items := checkout.ShippingPackages[0].Items; len(items) != 1 || items[0].Name != "Hemd" {
		t.Errorf("package %+v", items)
	}
	order, err := s.submit(t, visit, checkout.Cart.Total, "cod")
	if err != nil {
		t.Fatal(err)
	}
	var title, variantTitle string
	if err = s.DB.QueryRow(t.Context(), "SELECT title,variant_title FROM commerce.order_lines WHERE variant_id=$1", variant).Scan(&title, &variantTitle); err != nil || title != "Shirt" || variantTitle != "Large" {
		t.Fatal(title, variantTitle, err)
	}
	// The order-received page names the line in the language it is read in, while the words are still the order's.
	received := func(locale string) (string, string) {
		t.Helper()
		v := s.visit("")
		v.Locale = locale
		out, err := s.svc.Receipt(t.Context(), v, 0, order.Order.Key, "")
		if err != nil || out.Order == nil || len(out.Order.LineItems) != 1 || len(out.Order.LineItems[0].Attributes) != 1 {
			t.Fatalf("receipt %+v: %v", out, err)
		}
		return out.Order.LineItems[0].Name, out.Order.LineItems[0].Attributes[0].Value
	}
	if name, choice := received("de_DE"); name != "Hemd" || choice != "Groß" {
		t.Errorf("German receipt names %q, %q", name, choice)
	}
	if name, choice := received("en_US"); name != "Shirt" || choice != "Large" {
		t.Errorf("English receipt names %q, %q", name, choice)
	}
	// What happened to a line is said in the shopper's language too, under the name the page gives it.
	_, token = s.add(t, "", variant, 1)
	s.Exec("UPDATE commerce.product_variants SET stock_status='outofstock' WHERE id=$1", variant)
	visit = s.visit(token)
	visit.Locale = "de_DE"
	if cart, _, err = s.svc.Cart(t.Context(), visit, Change{}); err != nil || len(cart.Problems) != 1 || cart.Problems[0].Message != "Hemd ist ausverkauft und wurde aus deinem Warenkorb entfernt." {
		t.Errorf("sold-out line on a German cart: %+v, %v", cart, err)
	}
	s.Exec("UPDATE commerce.products SET title='Other shirt' WHERE id=$1", product)
	s.Exec("UPDATE commerce.product_option_values SET name='L' WHERE name='Large'")
	if name, choice := received("de_DE"); name != "Shirt" || choice != "Large" {
		t.Errorf("a product renamed since is shown as it was bought, got %q, %q", name, choice)
	}
}

func TestVariantOfferParity(t *testing.T) {
	s := newShop(t)
	id := s.Variable("Hat", "hat", "Size", "Missing", "Priced", "Sold", "Free")
	s.Exec("UPDATE commerce.products SET regular_price=99,sale_price=90 WHERE id=$1", id)
	missing := s.Variant(id, "Missing", "5", "publish")
	priced := s.Variant(id, "Priced", "12", "publish")
	sold := s.Variant(id, "Sold", "8", "publish")
	free := s.Variant(id, "Free", "0", "publish")
	s.Exec("UPDATE commerce.product_variants SET regular_price=NULL WHERE id=$1", missing)
	s.Exec("UPDATE commerce.product_variants SET stock_status='outofstock' WHERE id=$1", sold)
	reader := commerceread.Reader{DB: s.DB}
	page := func() *data.Product {
		t.Helper()
		v, err := reader.Page(t.Context(), s.ID, data.Context{Market: "us", Locale: "en_US"}, data.PageDataRequest{Route: data.Route{Kind: "product", Path: "hat"}})
		if err != nil || v.Product == nil || len(v.Product.Variants) != 4 {
			t.Fatalf("product: %v %+v", err, v)
		}
		return v.Product
	}
	p := page()
	for _, v := range p.Variants {
		key, err := strconv.ParseInt(v.ID, 10, 64)
		if err != nil {
			t.Fatal(err)
		}
		_, _, err = s.svc.Cart(t.Context(), s.visit(""), Change{Add: key, Quantity: 1})
		if v.InStock != (err == nil) || v.InStock != (key == priced || key == free) {
			t.Errorf("%s available=%v cart=%v", v.Title, v.InStock, err)
		}
	}
	if !p.InStock || p.PriceMin != 0 || p.PriceMax != 1200 || p.OnSale {
		t.Errorf("range %d..%d, on sale %v", p.PriceMin, p.PriceMax, p.OnSale)
	}
	s.Exec("UPDATE commerce.product_variants SET regular_price=NULL WHERE product_id=$1", id)
	p = page()
	drop := storefront.ProductDrop(*p, "")
	if p.InStock || drop["price_min"] != nil || drop["price_max"] != nil || drop["price"] != nil {
		t.Fatalf("unpriced product available=%v price=%v", p.InStock, drop["price"])
	}
	for _, v := range drop["variants"].([]any) {
		if v.(map[string]any)["price"] != nil || v.(map[string]any)["available"] != false {
			t.Fatal(v)
		}
	}
}

func singleFileShop(t *testing.T) (shop, int64) {
	t.Helper()
	s := newShop(t)
	id := s.Product("Book", "book", "19")
	s.Exec("UPDATE commerce.products SET virtual=true WHERE id=$1", id)
	s.Exec("INSERT INTO commerce.digital_files(id,name,bytes,digest) VALUES ('aaaaaaaa-aaaa-4aaa-aaaa-aaaaaaaaaaaa','guide.pdf',9,repeat('0',64))")
	s.Exec("INSERT INTO commerce.digital_product_offers(product_id) VALUES($1)", id)
	s.Exec("INSERT INTO commerce.digital_product_files(product_id,position,file_id) VALUES($1,1,'aaaaaaaa-aaaa-4aaa-aaaa-aaaaaaaaaaaa')", id)
	return s, id
}

func TestDigitalCheckoutExcludesCashOnDelivery(t *testing.T) {
	s, id := singleFileShop(t)
	_, token := s.add(t, "", id, 1)
	checkout := s.addressed(t, token)
	if !checkout.DigitalOnly || slices.Contains(checkout.PaymentMethods, "cod") || !slices.Contains(checkout.PaymentMethods, "bacs") {
		t.Errorf("digital methods: %v", checkout.PaymentMethods)
	}
	if _, err := s.submit(t, s.visit(token), checkout.Cart.Total, "cod"); refused(err) != "payment_method_unavailable" {
		t.Fatalf("cash on delivery for a download: %v", err)
	}
	if s.Count("SELECT count(*) FROM commerce.orders") != 0 {
		t.Fatal("order created for an unavailable method")
	}
	s.add(t, token, s.Product("Print", "print", "12"), 1)
	mixed := s.addressed(t, token)
	if mixed.DigitalOnly || !slices.Contains(mixed.PaymentMethods, "cod") {
		t.Fatalf("mixed methods: %v", mixed.PaymentMethods)
	}
}

func TestSingleFileCart(t *testing.T) {
	s, id := singleFileShop(t)
	reject := func(token string, c Change) {
		t.Helper()
		if _, _, err := s.svc.Cart(t.Context(), s.visit(token), c); refused(err) != "invalid_quantity" {
			t.Fatalf("expected single item limit: %v", err)
		}
	}
	reject("", Change{Add: id, Quantity: 2})
	c, token := s.add(t, "", id, 1)
	if c.NeedsShipping || c.Items[0].MaxQuantity != 1 {
		t.Fatalf("single file: %+v", c)
	}
	reject(token, Change{Add: id, Quantity: 1})
	reject(token, Change{Add: id, Quantity: 1, Properties: map[string]string{"name": "extra"}})
	reject(token, Change{Update: c.Items[0].Key, Quantity: 2})
	s.Exec("UPDATE commerce.digital_product_offers SET multiple=true")
	c, _ = s.add(t, token, id, 1)
	if c.Items[0].Quantity != 2 {
		t.Fatal(c)
	}
	// A merchant may change the policy while a shopper has checkout open.
	total := s.addressed(t, token).Cart.Total
	s.Exec("UPDATE commerce.digital_product_offers SET multiple=false")
	if _, err := s.submit(t, s.visit(token), total, "cod"); refused(err) != "cart_changed" {
		t.Fatalf("stale checkout must request a cart review, got %v", err)
	}
	if s.Count("SELECT count(*) FROM commerce.orders") != 0 {
		t.Fatal("order created at the stale quantity")
	}
}

func TestMixedFulfillment(t *testing.T) {
	s := newShop(t)
	book := s.Product("Book", "book", "19")
	shirt := s.Product("Shirt", "shirt", "39")
	s.Exec("UPDATE commerce.products SET virtual=true WHERE id=$1", book)
	_, token := s.add(t, "", book, 1)
	s.add(t, token, shirt, 2)
	total := s.addressed(t, token).Cart.Total
	if _, err := s.submit(t, s.visit(token), total, "cod"); err != nil {
		t.Fatal(err)
	}
	var virtual, physical int
	err := s.DB.QueryRow(t.Context(), `SELECT coalesce(sum(p.quantity) FILTER (WHERE l.virtual),0),coalesce(sum(p.quantity) FILTER (WHERE NOT coalesce(l.virtual,false)),0) FROM commerce.order_fulfillment_plans p JOIN commerce.order_lines l ON p.line_id=l.id`).Scan(&virtual, &physical)
	if err != nil || virtual != 0 || physical != 2 {
		t.Fatalf("planned virtual=%d physical=%d err=%v", virtual, physical, err)
	}
}

func TestCheckoutUSStateChoices(t *testing.T) {
	s := newShop(t)
	form, err := s.svc.CheckoutForm(t.Context(), s.visit(""))
	if err != nil {
		t.Fatal(err)
	}
	names := map[string]string{}
	for _, country := range form.Countries {
		if country.Code == "US" {
			for _, state := range country.States {
				names[state.Code] = state.Name
			}
		}
	}
	if len(names) != 51 || names["CA"] != "California" || names["DC"] != "District of Columbia" {
		t.Fatalf("expected state postal codes for US checkout, got %v", names)
	}
}

func TestStateValidation(t *testing.T) {
	if !invalidUSState("US", "ZZ") || invalidUSState("US", "OR") || invalidUSState("US", "DC") || invalidUSState("FR", "ZZ") {
		t.Fatal("invalid subdivision validation")
	}
	for _, f := range addressErrors("shipping_address", map[string]any{"country": "US", "state": "ZZ"}, false) {
		if f.Field == "shipping_address.state" {
			return
		}
	}
	t.Fatal("invalid US state missing from address errors")
}

func TestInvalidStateRemovesRates(t *testing.T) {
	s := newShop(t)
	id := s.Product("Vase", "vase", "38")
	s.TrackProduct(id, 3)
	_, token := s.add(t, "", id, 1)
	if len(s.addressed(t, token).ShippingPackages) == 0 {
		t.Fatal("expected shipping")
	}
	bad := maps.Clone(home)
	bad["state"] = "ZZ"
	c, _, err := s.svc.UpdateCustomer(t.Context(), s.visit(token), storeapi.CustomerInput{BillingAddress: bad, ShippingAddress: bad})
	if err != nil {
		t.Fatal(err)
	}
	if len(c.Cart.Items) != 1 || c.Cart.Total != 3800 {
		t.Fatal("invalid state must preserve tracked items and remove shipping", c.Cart.Total)
	}
	for _, pkg := range c.ShippingPackages {
		if len(pkg.Rates) != 0 {
			t.Fatal("invalid state got shipping rates")
		}
	}
	if len(s.addressed(t, token).ShippingPackages) == 0 {
		t.Fatal("valid state should restore shipping")
	}
}
