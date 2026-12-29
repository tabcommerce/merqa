package account

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"

	"tabcommerce.io/domain/storefront/data"
	"tabcommerce.io/platform/pgtest"
	"tabcommerce.io/platform/sealedbox"
	"tabcommerce.io/storefront/internal/modules/cart"
	"tabcommerce.io/storefront/internal/modules/commerceread"
	"tabcommerce.io/storefront/internal/modules/markets"
	"tabcommerce.io/storefront/internal/persistence/postgres/sqlc"
	"tabcommerce.io/storefront/internal/storeapi"
	"tabcommerce.io/storefront/internal/testutil/nativefixture"
)

// center is a store's account center and cart on the store's own database; the
// sign-in codes it "emails" are kept by address.
type center struct {
	nativefixture.Store
	native *Native
	svc    *Service
	cart   *cart.Service
	codes  map[string]string
	// locales is the language each address's last code was written in.
	locales map[string]string
}

func newCenter(t *testing.T) *center {
	t.Helper()
	db := pgtest.Pool(t)
	key, err := sealedbox.GenerateKey()
	if err != nil {
		t.Fatal(err)
	}
	c := &center{Store: nativefixture.New(t, db), codes: map[string]string{}, locales: map[string]string{}}
	c.Exec(`UPDATE commerce.store_settings SET checkout_settings='{"checkout":{"registration_account":"yes"}}'`)
	c.Markets(nativefixture.USMarket)
	c.FlatShipping("us", "Standard", "5")
	c.Gateways("cod", "bacs")
	c.native = &Native{DB: db, Key: key, Deliver: func(_ context.Context, _ CustomerScope, locale, email, code string) error {
		c.codes[email], c.locales[email] = code, locale
		return nil
	}}
	directory := func(ctx context.Context, id uuid.UUID) (*data.MarketDirectory, error) {
		row, err := sqlc.New(db).CatalogStock().NativeMarkets(ctx)
		if err != nil {
			return nil, err
		}
		return markets.BuildDirectory(row.Markets)
	}
	c.svc = New(Deps{Native: c.native, CatalogReader: commerceread.Reader{DB: db},
		Resolve: func(ctx context.Context, _, market, locale string) (uuid.UUID, markets.Selection, error) {
			dir, err := directory(ctx, c.ID)
			if err != nil {
				return uuid.Nil, markets.Selection{}, err
			}
			sel, ok := markets.Find(dir, market, locale)
			if !ok {
				return uuid.Nil, markets.Selection{}, ErrMarket
			}
			return c.ID, sel, nil
		}})
	c.cart = cart.New(cart.Deps{DB: db, Host: func(context.Context, string) (uuid.UUID, error) { return c.ID, nil }, Markets: directory,
		Customer: func(ctx context.Context, store uuid.UUID, session string) (cart.Customer, error) {
			who, err := c.native.Customer(ctx, store, session)
			if err != nil || who == nil {
				return cart.Customer{}, err
			}
			return cart.Customer{ID: who.ID, Email: who.Email}, nil
		}})
	return c
}

func (c *center) visit(session string) Visit {
	return Visit{Host: "shop.test", Market: "us", Locale: "en_US", Session: session, Shopper: storeapi.Shopper{IP: "203.0.113.7"}}
}

// signIn asks for a code and signs in with it, as a first visit of the address does.
func (c *center) signIn(t *testing.T, email string) *storeapi.SignIn {
	t.Helper()
	ctx := t.Context()
	if _, err := c.svc.SendCode(ctx, c.visit(""), email); err != nil {
		t.Fatalf("send code: %v", err)
	}
	in, err := c.svc.SignIn(ctx, c.visit(""), email, c.codes[email])
	if err != nil {
		t.Fatalf("sign in %s: %v", email, err)
	}
	return in
}

// buy places an offline order of quantity units as the session's customer.
func (c *center) buy(t *testing.T, session, email string, product int64, quantity int) *storeapi.Result {
	t.Helper()
	return c.buyLines(t, session, email, cart.Change{Add: product, Quantity: quantity})
}

func (c *center) buyLines(t *testing.T, session, email string, lines ...cart.Change) *storeapi.Result {
	t.Helper()
	ctx := t.Context()
	v := cart.Visit{Host: "shop.test", Market: "us", Locale: "en_US", Customer: session}
	for _, line := range lines {
		_, token, err := c.cart.Cart(ctx, v, line)
		if err != nil {
			t.Fatalf("add: %v", err)
		}
		v.Token = token
	}
	home := map[string]any{"email": email, "first_name": "Ada", "last_name": "Lovelace", "address_1": "1 Main St", "city": "Austin", "state": "TX", "postcode": "73301", "country": "US"}
	checkout, _, err := c.cart.UpdateCustomer(ctx, v, storeapi.CustomerInput{BillingAddress: home, ShippingAddress: home})
	if err != nil {
		t.Fatalf("address: %v", err)
	}
	method := "cod"
	if checkout.DigitalOnly {
		method = "bacs"
	}
	out, _, err := c.cart.Submit(ctx, v, storeapi.SubmitInput{BillingAddress: home, ShippingAddress: home, PaymentMethod: method, ExpectedTotal: checkout.Cart.Total})
	if err != nil {
		t.Fatalf("submit: %v", err)
	}
	return out
}

func TestSignInCreatesOneCustomerPerAddress(t *testing.T) {
	ctx := t.Context()
	c := newCenter(t)

	state, err := c.svc.State(ctx, c.visit(""))
	if err != nil || state.Customer != nil || !state.CreatesAccounts {
		t.Fatalf("guest state: %+v %v", state, err)
	}
	first := c.signIn(t, "ada@example.test")
	if first.Customer.ID == 0 || first.Customer.Email != "ada@example.test" || first.Customer.DisplayName != "ada" || !PlatformSession(first.Session) {
		t.Fatalf("first sign-in: %+v", first)
	}
	// The same address signs in to the same customer, however it is written.
	c.native.Now = func() time.Time { return time.Now().Add(2 * time.Minute) }
	again := c.signIn(t, "ada@example.test")
	if again.Customer.ID != first.Customer.ID || c.Count(`SELECT count(*) FROM commerce.customers`) != 1 {
		t.Fatalf("second sign-in made another customer: %+v", again)
	}
	state, err = c.svc.State(ctx, c.visit(first.Session))
	if err != nil || state.Customer == nil || state.Customer.ID != first.Customer.ID {
		t.Fatalf("signed-in state: %+v %v", state, err)
	}
	if _, err := c.svc.SignIn(ctx, c.visit(""), "ada@example.test", "000000x"); !errors.Is(err, ErrInvalidCode) {
		t.Fatalf("wrong code: %v", err)
	}

	saved, err := c.svc.SaveProfile(ctx, c.visit(first.Session), storeapi.ProfileRequest{FirstName: "Ada", LastName: "Lovelace"})
	if err != nil || saved.DisplayName != "Ada Lovelace" {
		t.Fatalf("profile: %+v %v", saved, err)
	}
	if err := c.svc.Logout(ctx, c.visit(first.Session)); err != nil {
		t.Fatal(err)
	}
	if state, err = c.svc.State(ctx, c.visit(first.Session)); err != nil || !state.Ended || state.Customer != nil {
		t.Fatalf("state after logout: %+v %v", state, err)
	}
	if _, err := c.svc.Orders(ctx, c.visit(first.Session), 1); !errors.Is(err, ErrSignedOut) {
		t.Fatalf("orders after logout: %v", err)
	}
}

func TestOrderHistoryCountsLinesBeyondPreview(t *testing.T) {
	c := newCenter(t)
	const email = "ada@example.test"
	ada := c.signIn(t, email)
	var lines []cart.Change
	for _, name := range []string{"tee", "jacket", "hat", "bag", "shirt", "scarf"} {
		lines = append(lines, cart.Change{Add: c.Product(name, name, "10"), Quantity: 1})
	}
	lines[0].Quantity = 3
	c.buyLines(t, ada.Session, email, lines...)
	c.buy(t, ada.Session, email, lines[0].Add, 6)
	history, err := c.svc.Orders(t.Context(), c.visit(ada.Session), 1)
	if err != nil {
		t.Fatal(err)
	}
	data, err := json.Marshal(history.Orders)
	if err != nil {
		t.Fatal(err)
	}
	var rows []struct {
		Lines int                     `json:"line_count"`
		Units int                     `json:"item_count"`
		Items []storeapi.OrderPreview `json:"items"`
	}
	if err := json.Unmarshal(data, &rows); err != nil {
		t.Fatal(err)
	}
	if len(rows) != 2 || rows[0].Lines != 1 || rows[0].Units != 6 || len(rows[0].Items) != 1 ||
		rows[1].Lines != 6 || rows[1].Units != 8 || len(rows[1].Items) != 4 {
		t.Fatalf("line count, unit count and preview must be independent: %+v", rows)
	}
}

func TestOrderHistoryShowsOnlyTheCustomersOwnOrders(t *testing.T) {
	ctx := t.Context()
	c := newCenter(t)
	tee := c.Product("Tee", "tee", "10")
	c.TrackProduct(tee, 5)
	ada, bob := c.signIn(t, "ada@example.test"), c.signIn(t, "bob@example.test")
	placed := c.buy(t, ada.Session, "ada@example.test", tee, 2)

	// Older manual orders have no stored number. The public fallback matches Admin.
	c.Exec(`UPDATE commerce.orders SET source='admin', number=NULL`)
	history, err := c.svc.Orders(ctx, c.visit(ada.Session), 1)
	if err != nil {
		t.Fatal(err)
	}
	if history.Total != 1 || history.Pages != 1 || len(history.Orders) != 1 {
		t.Fatalf("history: %+v", history)
	}
	row := history.Orders[0]
	if row.Number != placed.Order.Number || row.Total != 2500 || row.TotalFormatted != "$25.00" || row.Currency != "USD" || row.ItemCount != 2 || row.Status != "processing" ||
		row.NeedsPayment || row.PayURL != "" || row.ShipmentState != "none" || len(row.Items) != 1 || row.Items[0].Name != "Tee" || row.Items[0].Quantity != 2 {
		t.Fatalf("row: %+v", row)
	}
	if other, err := c.svc.Orders(ctx, c.visit(bob.Session), 1); err != nil || other.Total != 0 || len(other.Orders) != 0 {
		t.Fatalf("another customer's history: %+v %v", other, err)
	}

	order, err := c.svc.Order(ctx, c.visit(ada.Session), row.ID)
	if err != nil {
		t.Fatal(err)
	}
	if order.ID != "" || order.Number != row.Number || order.Email != "ada@example.test" || order.Totals.Total != 2500 || order.Totals.Shipping != 500 ||
		len(order.LineItems) != 1 || order.LineItems[0].ID == 0 || order.LineItems[0].Quantity != 2 || order.LineItems[0].Total != 2000 || order.LineItems[0].Review != "none" ||
		order.BillingAddress.Country != "United States" || !order.ServiceRequests.CanCancel || order.ServiceRequests.CanReturn ||
		len(order.Updates) != 1 || order.Updates[0].Text != "Order placed." || order.PayURL != "" {
		t.Fatalf("order: %+v", order)
	}
	// N-6: a refund of the whole order shows in the history and on the order, as keys the theme translates.
	// Admin's refund leaves the order's own state alone and moves the money's.
	if history.Orders[0].PaymentState != "none" || order.PaymentState != "none" {
		t.Fatalf("unpaid order: %s %s", history.Orders[0].PaymentState, order.PaymentState)
	}
	for _, c2 := range []struct{ funds, refunded, status, name, payment string }{
		{"paid", "0", "processing", "Processing", "paid"},
		{"partially_refunded", "10", "processing", "Processing", "partially_refunded"},
		{"refunded", "25", "refunded", "Refunded", "refunded"},
	} {
		c.Exec(`UPDATE commerce.orders SET funds_state=$1, refunded_total=$2::numeric`, c2.funds, c2.refunded)
		history, err = c.svc.Orders(ctx, c.visit(ada.Session), 1)
		if err != nil {
			t.Fatal(err)
		}
		order, err = c.svc.Order(ctx, c.visit(ada.Session), row.ID)
		if err != nil {
			t.Fatal(err)
		}
		if got := history.Orders[0]; got.Status != c2.status || got.StatusName != c2.name || got.PaymentState != c2.payment || got.NeedsPayment ||
			order.Status != c2.status || order.StatusName != c2.name || order.PaymentState != c2.payment || order.ServiceRequests.CanCancel {
			t.Fatalf("%s: row %s/%s/%s, order %s/%s/%s", c2.funds, got.Status, got.StatusName, got.PaymentState, order.Status, order.StatusName, order.PaymentState)
		}
	}
	c.Exec(`UPDATE commerce.orders SET funds_state='unpaid', refunded_total=0`)
	for _, id := range []string{row.ID + "0", "x", "0"} {
		if _, err := c.svc.Order(ctx, c.visit(ada.Session), id); !errors.Is(err, ErrNoOrder) {
			t.Fatalf("order %q: %v", id, err)
		}
	}
	if _, err := c.svc.Order(ctx, c.visit(bob.Session), row.ID); !errors.Is(err, ErrNoOrder) {
		t.Fatalf("another customer's order: %v", err)
	}
	if _, err := c.svc.RequestService(ctx, c.visit(bob.Session), row.ID, "cancel", "", ""); !errors.Is(err, ErrNoOrder) {
		t.Fatalf("another customer's cancel: %v", err)
	}

	// A return is not something the store takes here; a cancellation gives the stock back.
	var refused *storeapi.Error
	if _, err := c.svc.RequestService(ctx, c.visit(ada.Session), row.ID, "return", "too small", ""); !errors.As(err, &refused) || refused.Code != "request_unavailable" {
		t.Fatalf("return: %v", err)
	}
	if left := c.Count(`SELECT sum(quantity) FROM commerce.stock_balances`); left != 3 {
		t.Fatalf("stock after the order: %d", left)
	}
	cancelled, err := c.svc.RequestService(ctx, c.visit(ada.Session), row.ID, "cancel", "changed my mind", "")
	if err != nil {
		t.Fatal(err)
	}
	if cancelled.Status != "cancelled" || cancelled.ServiceRequests.CanCancel || len(cancelled.Updates) != 2 {
		t.Fatalf("cancelled order: %+v", cancelled)
	}
	if left := c.Count(`SELECT sum(quantity) FROM commerce.stock_balances`); left != 5 {
		t.Fatalf("stock after the cancellation: %d", left)
	}
	if _, err := c.svc.RequestService(ctx, c.visit(ada.Session), row.ID, "cancel", "", ""); !errors.As(err, &refused) || refused.Code != "order_not_cancellable" {
		t.Fatalf("second cancel: %v", err)
	}
}

func TestAddressesFieldsAndWishlistBelongToTheSession(t *testing.T) {
	ctx := t.Context()
	c := newCenter(t)
	tee, mug := c.Product("Tee", "tee", "10"), c.Product("Mug", "mug", "4")
	ada := c.signIn(t, "ada@example.test")
	v := c.visit(ada.Session)

	empty, err := c.svc.Addresses(ctx, v)
	if err != nil {
		t.Fatal(err)
	}
	if empty.Billing.Email != "ada@example.test" || empty.Billing.Address1 != "" || len(empty.Countries.Billing) != 1 || empty.Countries.Billing[0].Code != "US" {
		t.Fatalf("no addresses yet: %+v", empty)
	}
	home := storeapi.CustomerAddress{FirstName: "Ada", LastName: "Lovelace", Address1: "1 Main St", City: "Austin", State: "TX", Postcode: "73301", Country: "us", Email: "mallory@example.test"}
	if _, err := c.svc.SaveAddress(ctx, v, "billing", home); err != nil {
		t.Fatal(err)
	}
	work := home
	work.Address1 = "2 Side St"
	if _, err := c.svc.SaveAddress(ctx, v, "shipping", work); err != nil {
		t.Fatal(err)
	}
	home.City = "Dallas"
	both, err := c.svc.SaveAddress(ctx, v, "billing", home)
	if err != nil {
		t.Fatal(err)
	}
	// An address never changes the account's email, and each kind keeps its own row.
	if both.Billing.City != "Dallas" || both.Billing.Country != "US" || both.Billing.Email != "ada@example.test" || both.Shipping.Address1 != "2 Side St" || both.Shipping.City != "Austin" ||
		c.Count(`SELECT count(*) FROM commerce.customer_addresses`) != 2 {
		t.Fatalf("addresses: %+v", both)
	}
	var refused *storeapi.Error
	home.Country = "FR"
	if _, err := c.svc.SaveAddress(ctx, v, "billing", home); !errors.As(err, &refused) || refused.Code != "invalid_address" {
		t.Fatalf("a country the market does not sell to: %v", err)
	}
	if _, err := c.svc.SaveAddress(ctx, v, "office", home); !errors.As(err, &refused) {
		t.Fatalf("unknown address kind: %v", err)
	}

	if fields, err := c.svc.Fields(ctx, v); err != nil || len(fields) != 0 {
		t.Fatalf("fields: %+v %v", fields, err)
	}

	if _, err := c.native.Wishlist(ctx, c.ID, ada.Session, []int64{tee, mug, 999999}, 0); err != nil {
		t.Fatal(err)
	}
	if _, err := c.native.Wishlist(ctx, c.ID, ada.Session, nil, mug); err != nil {
		t.Fatal(err)
	}
	wishlist, err := c.svc.Wishlist(ctx, v)
	if err != nil {
		t.Fatal(err)
	}
	// A saved id that is not a product of the store is left out.
	if len(wishlist.Items) != 1 || wishlist.Items[0].ProductID != tee || wishlist.Items[0].Title != "Tee" || wishlist.Items[0].Price != 1000 || wishlist.Currency != "USD" {
		t.Fatalf("wishlist: %+v", wishlist)
	}
	if _, err := c.svc.Wishlist(ctx, c.visit("pg1.nobody")); !errors.Is(err, ErrSignedOut) {
		t.Fatalf("wishlist without a session: %v", err)
	}
}

func TestFirstLoginClaimsGuestOrders(t *testing.T) {
	c := newCenter(t)
	book := c.Product("Book", "book", "10")
	other := c.signIn(t, "other@example.test")
	c.buy(t, other.Session, "ada@example.test", book, 1)
	c.buy(t, "", "guest@example.test", book, 1)
	c.buy(t, "", "ADA@example.test", book, 1)
	in := c.signIn(t, "ada@example.test")
	if c.Count(`SELECT count(*) FROM commerce.orders WHERE customer_id=$1`, in.Customer.ID) != 1 {
		t.Fatal("guest order missing")
	}
	if c.Count(`SELECT count(*) FROM commerce.orders WHERE customer_id=$1`, other.Customer.ID) != 1 || c.Count(`SELECT count(*) FROM commerce.orders o JOIN commerce.customers c ON o.customer_id=c.id WHERE c.email='guest@example.test' AND o.guest_checkout`) != 1 {
		t.Fatal("unrelated orders reassigned")
	}
}

func TestClosedRegistrationSendsOnlyToCustomers(t *testing.T) {
	c := newCenter(t)
	c.Exec(`UPDATE commerce.store_settings SET checkout_settings='{"checkout":{"registration_account":"no"}}'`)
	c.Customer("existing@example.test")
	for _, email := range []string{"new@example.test", "existing@example.test"} {
		sent, err := c.svc.SendCode(t.Context(), c.visit(""), email)
		if err != nil || sent.ResendAfter != 60 {
			t.Fatal(sent, err)
		}
	}
	if len(c.codes) != 1 || c.codes["existing@example.test"] == "" {
		t.Fatal("wrong recipients")
	}
}

// The code email is written in the language the shopper browses in, not the primary market's.
func TestSignInCodeCarriesTheShoppersLanguage(t *testing.T) {
	c := newCenter(t)
	for _, v := range []Visit{c.visit(""), {Host: "shop.test", Market: "fr", Locale: "fr_FR", Shopper: storeapi.Shopper{IP: "203.0.113.8"}}} {
		email := "lang-" + v.Market + "@example.invalid"
		if _, err := c.svc.SendCode(t.Context(), v, email); err != nil || c.codes[email] == "" || c.locales[email] != v.Locale {
			t.Fatalf("%s: code %q in %q, %v", v.Market, c.codes[email], c.locales[email], err)
		}
	}
}

func TestRegistrationClosedAfterCodeIssuance(t *testing.T) {
	c := newCenter(t)
	email := "new@example.test"
	if _, err := c.svc.SendCode(t.Context(), c.visit(""), email); err != nil || c.codes[email] == "" {
		t.Fatal(err)
	}
	c.Exec(`UPDATE commerce.store_settings SET checkout_settings='{"checkout":{"registration_account":"no"}}'`)
	if _, err := c.svc.SignIn(t.Context(), c.visit(""), email, c.codes[email]); !errors.Is(err, ErrInvalidCode) {
		t.Fatal(err)
	}
	if c.Count(`SELECT count(*) FROM commerce.customers`) != 0 {
		t.Fatal("created a customer after registration closed")
	}
}

// The history and the order name their goods in the page's language; the stored order keeps the merchant's words.
func TestOrderHistoryNamesGoodsInThePagesLanguage(t *testing.T) {
	ctx := t.Context()
	c := newCenter(t)
	c.Exec(`UPDATE store_markets SET markets=jsonb_set(markets,'{0,languages}','["en_US","de_DE"]')`)
	product := c.Variable("Shirt", "shirt", "Size", "Large")
	variant := c.Variant(product, "Large", "20", "publish")
	c.Exec(`INSERT INTO commerce.translation_fields(source_id,object_type,object_id,market_id,locale,field,value,source_digest,revision)
 SELECT $1,k,i,'','de_DE',f,v,repeat('a',64),gen_random_uuid() FROM (
 SELECT 'product' k,$2::bigint i,'title' f,'Hemd' v
 UNION ALL SELECT 'product_option_value',id,'name','Groß' FROM commerce.product_option_values WHERE name='Large') t`, c.ID, product)
	ada := c.signIn(t, "ada@example.test")
	c.buy(t, ada.Session, "ada@example.test", variant, 1)

	read := func(locale string) (string, string) {
		t.Helper()
		v := c.visit(ada.Session)
		v.Locale = locale
		history, err := c.svc.Orders(ctx, v, 1)
		if err != nil {
			t.Fatal(err)
		}
		order, err := c.svc.Order(ctx, v, history.Orders[0].ID)
		if err != nil {
			t.Fatal(err)
		}
		line := order.LineItems[0]
		return history.Orders[0].Items[0].Name, line.Name + " " + line.Attributes[0].Value
	}
	if row, line := read("de_DE"); row != "Hemd" || line != "Hemd Groß" {
		t.Errorf("German: %q %q", row, line)
	}
	if row, line := read("en_US"); row != "Shirt" || line != "Shirt Large" {
		t.Errorf("English: %q %q", row, line)
	}
	if n := c.Count(`SELECT count(*) FROM commerce.order_lines WHERE title='Shirt' AND variant_title='Large'`); n != 1 {
		t.Error("the order's own words changed")
	}
}

func TestSampleSession(t *testing.T) {
	ctx := t.Context()
	c := newCenter(t)
	if _, err := c.svc.SampleSession(ctx, c.visit("")); !errors.Is(err, ErrSignedOut) {
		t.Fatal("ordinary store", err)
	}
	c.Exec("UPDATE stores SET samples_installed=true, password_enabled=true,sample_payment=true")
	first, err := c.svc.SampleSession(ctx, c.visit(""))
	if err != nil {
		t.Fatal(err)
	}
	second, err := c.svc.SampleSession(ctx, c.visit(""))
	if err != nil || first.Customer.ID == second.Customer.ID || first.Customer.Email == second.Customer.Email || len(c.codes) != 0 {
		t.Fatal("sample isolation", err)
	}
	again, err := c.svc.SampleSession(ctx, c.visit(first.Session))
	if err != nil || again.Customer.ID != first.Customer.ID {
		t.Fatal("lost existing account", err)
	}
	c.Exec("UPDATE stores SET password_enabled=false")
	if _, err = c.native.Customer(ctx, c.ID, first.Session); !errors.Is(err, ErrSignedOut) {
		t.Fatal("sample session outlived sample mode", err)
	}
}

func TestBuyerCheckout(t *testing.T) {
	for _, review := range []bool{false, true} {
		t.Run(map[bool]string{true: "review", false: "terms"}[review], func(t *testing.T) {
			c := newCenter(t)
			ctx := t.Context()
			item := c.Product("Book", "book", "10")
			buyer := c.signIn(t, "buyer@example.test")
			c.Exec(`INSERT INTO commerce.company_records(id,parent_id,name,purchasing) VALUES(90,NULL,'Business','{}'),(91,90,'Branch',jsonb_build_object('buyers',jsonb_build_object($1::bigint::text,'ordering'),'terms',30,'review',$2::bool,'flexible',true,'address','{}'::jsonb))`, buyer.Customer.ID, review)
			v := cart.Visit{Host: "shop.test", Market: "us", Locale: "en_US"}
			_, token, err := c.cart.Cart(ctx, v, cart.Change{Add: item, Quantity: 1})
			if err != nil {
				t.Fatal(err)
			}
			v.Token = token
			id := "91"
			home := map[string]any{"email": "buyer@example.test", "first_name": "Ada", "last_name": "Lovelace", "address_1": "1 Main St", "city": "Austin", "state": "TX", "postcode": "73301", "country": "US"}
			change := storeapi.CustomerInput{BillingAddress: home, ShippingAddress: home, LocationID: &id}
			if _, _, err = c.cart.UpdateCustomer(ctx, v, change); err == nil {
				t.Fatal("guest used business location")
			}
			v.Customer = buyer.Session
			ch, _, err := c.cart.UpdateCustomer(ctx, v, change)
			if err != nil || len(ch.Locations) != 1 || ch.LocationID != id || ch.NeedsPayment {
				t.Fatal("location quote", err)
			}
			in := storeapi.SubmitInput{BillingAddress: home, ShippingAddress: home, PaymentMethod: "company_terms", ExpectedTotal: ch.Cart.Total, LocationID: id, PO: "PO-42"}
			if _, _, err = c.cart.Submit(ctx, v, in); err == nil {
				t.Fatal("stale terms accepted")
			}
			in.LocationRevision = ch.Locations[0].Revision
			c.Exec(`UPDATE commerce.company_records SET purchasing=jsonb_set(purchasing,'{buyers}','{}'),revision=revision+1 WHERE id=91`)
			if _, _, err = c.cart.Submit(ctx, v, in); err == nil {
				t.Fatal("revoked buyer submitted")
			}
			manager := c.signIn(t, "manager@example.test")
			c.Exec(`UPDATE commerce.company_records SET purchasing=jsonb_set(purchasing,'{buyers}',jsonb_build_object($1::bigint::text,'ordering',$2::bigint::text,'admin')),revision=revision+1 WHERE id=91`, buyer.Customer.ID, manager.Customer.ID)
			ch, _, err = c.cart.UpdateCustomer(ctx, v, change)
			if err != nil {
				t.Fatal(err)
			}
			in.LocationRevision = ch.Locations[0].Revision
			out, _, err := c.cart.Submit(ctx, v, in)
			if err != nil {
				t.Fatal(err)
			}
			want := "pending"
			if review {
				want = "checkout-draft"
			}
			if out.Order.Status != want || c.Count(`SELECT count(*) FROM commerce.orders WHERE funds_state='unpaid' AND business_purchase->>'po'='PO-42' AND business_purchase->>'location_id'='91' AND (order_state<>'checkout-draft' OR stock_state='none')`) != 1 {
				t.Fatal("wrong order", out)
			}
			history, err := c.svc.Orders(ctx, c.visit(manager.Session), 1)
			if err != nil || len(history.Orders) != 1 || history.Orders[0].PayURL != "" {
				t.Fatal("location history", history, err)
			}
			detail, err := c.svc.Order(ctx, c.visit(manager.Session), history.Orders[0].ID)
			if err != nil || detail.PayURL != "" || detail.ServiceRequests.CanCancel {
				t.Fatal("location permissions", err)
			}
			c.Exec(`UPDATE commerce.company_records SET purchasing=jsonb_set(purchasing,'{buyers}','{}'),revision=revision+1 WHERE id=91`)
			if _, err = c.svc.Order(ctx, c.visit(manager.Session), history.Orders[0].ID); !errors.Is(err, ErrNoOrder) {
				t.Fatal("revoked location access", err)
			}
		})
	}
}
