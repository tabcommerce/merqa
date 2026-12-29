package account

import (
	"encoding/hex"
	"encoding/json"
	"errors"
	"maps"
	"testing"
	"time"

	"tabcommerce.io/domain/commerce/nativesource"
	"tabcommerce.io/storefront/internal/modules/cart"
	"tabcommerce.io/storefront/internal/storeapi"
)

func TestCompanyCheckoutDepositAndExemption(t *testing.T) {
	// After a 10% discount, merchandise costs $9 and shipping costs $5.
	// Automatic orders collect 25% of $14. Drafts propose 25% of $9.
	for _, tc := range []struct {
		name             string
		flexible, review bool
		status           string
		amount           int64
		deposit, balance string
	}{
		{"automatic", true, false, "pending", 350, "3.50", "10.50"},
		{"review", true, true, "checkout-draft", 225, "2.25", "11.75"},
		{"missing fixed address forces review", false, false, "checkout-draft", 225, "2.25", "11.75"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := t.Context()
			c := newCenter(t)
			item := c.Product("Book", "book", "10")
			c.TaxRate("US", "", "", "20", 1, false, true)
			c.DiscountRule("SAVE10", "Save 10%", `{"version":1,"action":{"kind":"percent","basis_points":1000}}`)
			const email = "buyer@example.test"
			buyer := c.signIn(t, email)
			c.Exec(`INSERT INTO commerce.company_records(id,parent_id,name,purchasing,billing_address) VALUES
    (90,NULL,'Business','{}','{}'),
    (91,90,'Branch',jsonb_build_object('buyers',jsonb_build_object($1::bigint::text,'ordering'),
     'terms',30,'deposit_percent',25,'tax_exempt',true,'review',$2::bool,'flexible',$3::bool,'address','{}'::jsonb),
     '{"address_1":"2 Office St","city":"Dallas","state":"TX","postcode":"75201","country":"US"}')`, buyer.Customer.ID, tc.review, tc.flexible)
			v := cart.Visit{Host: "shop.test", Market: "us", Locale: "en_US", Customer: buyer.Session}
			_, token, err := c.cart.Cart(ctx, v, cart.Change{Add: item, Quantity: 1})
			if err != nil {
				t.Fatal(err)
			}
			v.Token = token
			if _, _, err := c.cart.Cart(ctx, v, cart.Change{ApplyCode: "SAVE10"}); err != nil {
				t.Fatal(err)
			}

			home := map[string]any{"email": email, "first_name": "Ada", "last_name": "Lovelace", "address_1": "1 Main St", "city": "Austin", "state": "TX", "postcode": "73301", "country": "US"}
			selectLocation := func(id string) *storeapi.Checkout {
				t.Helper()
				ch, _, err := c.cart.UpdateCustomer(ctx, v, storeapi.CustomerInput{BillingAddress: maps.Clone(home), ShippingAddress: maps.Clone(home), LocationID: &id})
				if err != nil {
					t.Fatal(err)
				}
				return ch
			}
			checkDeposit := func(d *storeapi.CompanyDeposit) {
				t.Helper()
				if d == nil || d.Percent != 25 || d.Amount != tc.amount || d.Balance != 1400-tc.amount {
					t.Fatalf("deposit: %+v, expected %d of 1400", d, tc.amount)
				}
			}
			draft := tc.status == "checkout-draft"
			ch := selectLocation("91")
			if len(ch.Locations) != 1 || ch.Locations[0].Review != draft || ch.LocationID != "91" || ch.NeedsPayment {
				t.Fatalf("company checkout: locations %+v, selected %q, needs payment %t", ch.Locations, ch.LocationID, ch.NeedsPayment)
			}
			if ch.BillingAddress["address_1"] != "2 Office St" || ch.BillingAddress["email"] != email || ch.ShippingAddress["address_1"] != "1 Main St" {
				t.Fatalf("company billing and one-time shipping: %v / %v", ch.BillingAddress, ch.ShippingAddress)
			}
			if ch.Cart.TaxTotal != 0 || ch.Cart.DiscountTotal != 100 || ch.Cart.ShippingTotal != 500 || ch.Cart.Total != 1400 {
				t.Fatalf("exempt quote: %+v", ch.Cart)
			}
			checkDeposit(ch.CompanyDeposit)
			personal := selectLocation("")
			if personal.CompanyDeposit != nil || personal.Cart.TaxTotal != 280 || personal.Cart.Total != 1680 || !personal.NeedsPayment {
				t.Fatalf("personal checkout retained company terms: deposit %+v, tax %d, total %d", personal.CompanyDeposit, personal.Cart.TaxTotal, personal.Cart.Total)
			}
			ch = selectLocation("91")
			out, _, err := c.cart.Submit(ctx, v, storeapi.SubmitInput{BillingAddress: maps.Clone(home), ShippingAddress: maps.Clone(home), PaymentMethod: "company_terms", ExpectedTotal: ch.Cart.Total, LocationID: "91", LocationRevision: ch.Locations[0].Revision})
			if err != nil {
				t.Fatal(err)
			}
			if out.Order.Status != tc.status || c.Count(`SELECT count(*) FROM commerce.orders WHERE
     order_state=$1 AND funds_state='unpaid' AND paid_at IS NULL AND total_amount=14 AND tax_total=0
     AND billing_address->>'address_1'='2 Office St' AND billing_address->>'email'=$2 AND shipping_address->>'address_1'='1 Main St'
     AND business_purchase->>'location_id'='91' AND business_purchase->>'deposit_percent'='25'
     AND business_purchase->>'deposit_amount'=$3 AND business_purchase->>'balance_amount'=$4
     AND business_purchase->>'tax_exempt'='true' AND (business_purchase->>'review')::boolean=$5
     AND coalesce(business_purchase->>'deposit_received','false')='false'`, tc.status, email, tc.deposit, tc.balance, draft) != 1 {
				t.Fatalf("order did not preserve the quoted terms: %s", out.Order.Status)
			}

			// Editing the location must not change the agreement or open a full-payment link.
			c.Exec(`UPDATE commerce.company_records SET purchasing=purchasing-'deposit_percent'-'tax_exempt',revision=revision+1 WHERE id=91`)
			visit := c.visit(buyer.Session)
			history, err := c.svc.Orders(ctx, visit, 1)
			if err != nil || len(history.Orders) != 1 || history.Orders[0].NeedsPayment || history.Orders[0].PayURL != "" {
				t.Fatalf("company order history: %+v %v", history, err)
			}
			id := history.Orders[0].ID
			read := func() *Order {
				t.Helper()
				order, err := c.svc.Order(ctx, visit, id)
				if err != nil {
					t.Fatal(err)
				}
				if order.NeedsPayment || order.PayURL != "" || order.Totals.Total != 1400 {
					t.Fatalf("order payment: needed=%t, link=%q, total=%d", order.NeedsPayment, order.PayURL, order.Totals.Total)
				}
				checkDeposit(order.CompanyDeposit)
				return order
			}
			order := read()
			checkDue := func(data any, part string, amount int64) {
				t.Helper()
				raw, _ := json.Marshal(data)
				var r struct {
					Deposit *struct {
						Due time.Time `json:"balance_due_at"`
					} `json:"company_deposit"`
					Payment *struct {
						Part   string
						Amount int64
						Due    time.Time `json:"due_at"`
						URL    string    `json:"pay_url"`
					} `json:"company_payment"`
				}
				if err := json.Unmarshal(raw, &r); err != nil {
					t.Fatal(err)
				}
				if draft {
					if r.Payment != nil {
						t.Fatal("draft requested payment")
					}
					return
				}
				if r.Payment == nil || r.Payment.Part != part || r.Payment.Amount != amount || r.Payment.URL != "" {
					t.Fatalf("wrong offline payment: %+v", r.Payment)
				}
				created, _ := time.Parse(time.RFC3339, order.CreatedAt)
				if r.Deposit == nil || !r.Deposit.Due.Equal(created.AddDate(0, 0, 30)) {
					t.Fatalf("wrong agreed balance date: %+v", r.Deposit)
				}
				if part == "balance" {
					if !r.Payment.Due.Equal(created.AddDate(0, 0, 30)) {
						t.Fatalf("wrong balance due date: %v", r.Payment.Due)
					}
				}
			}
			checkDue(history.Orders[0], "deposit", tc.amount)
			checkDue(order, "deposit", tc.amount)
			if !draft {
				// Mirror the merchant's recorded offline receipt without settling the balance.
				c.Exec(`UPDATE commerce.orders SET business_purchase=jsonb_set(business_purchase,'{deposit_received}','true'),version=version+1 WHERE id::text=$1`, id)
				order = read()
				checkDue(order, "balance", 1400-tc.amount)
				c.Exec(`INSERT INTO commerce.payment_grants(provider, mode, generation, source, merchant, sealed, checkout_publishable_key, checkout_selection)
                VALUES ('stripe','test',2,$1,'acct_example','fixture','pk_test_shop','selected')`, hex.EncodeToString(nativesource.OriginKey(c.ID)))
				linked := read()
				online, err := c.svc.Orders(ctx, visit, 1)
				if err != nil || len(online.Orders) != 1 {
					t.Fatalf("card history: %+v %v", online, err)
				}
				for _, payment := range []*CompanyPayment{linked.CompanyPayment, online.Orders[0].CompanyPayment} {
					if payment == nil || payment.Part != "balance" || payment.Amount != 1400-tc.amount || payment.PayURL == "" || payment.DueAt == "" {
						t.Fatalf("balance should be payable on the original order: %+v", payment)
					}
				}
				manager := c.signIn(t, "manager@example.test")
				c.Exec(`UPDATE commerce.company_records SET purchasing=jsonb_set(purchasing,'{buyers}',jsonb_build_object($1::bigint::text,'ordering',$2::bigint::text,'admin')),revision=revision+1 WHERE id=91`, buyer.Customer.ID, manager.Customer.ID)
				other := c.visit(manager.Session)
				list, err := c.svc.Orders(ctx, other, 1)
				if err != nil || len(list.Orders) != 1 || list.Orders[0].CompanyPayment == nil || list.Orders[0].CompanyPayment.PayURL != "" || list.Orders[0].PayURL != "" {
					t.Fatalf("manager payment link: %+v %v", list, err)
				}
				detail, err := c.svc.Order(ctx, other, id)
				if err != nil || detail.CompanyPayment == nil || detail.CompanyPayment.PayURL != "" || detail.PayURL != "" {
					t.Fatalf("manager order: %+v %v", detail, err)
				}
				c.Exec(`UPDATE commerce.payment_grants SET checkout_selection='disabled' WHERE provider='stripe'`)
				checkDue(read(), "balance", 1400-tc.amount)
			}
			if order.ServiceRequests.CanCancel {
				t.Fatal("draft or held deposit offers cancellation")
			}
			var refusal *storeapi.Error
			if _, err := c.svc.RequestService(ctx, visit, id, "cancel", "", ""); !errors.As(err, &refusal) || refusal.Code != "order_not_cancellable" {
				t.Fatalf("cancel: %v", err)
			}
			if c.Count(`SELECT count(*) FROM commerce.orders WHERE id::text=$1 AND order_state=$2 AND funds_state='unpaid'`, id, tc.status) != 1 {
				t.Fatal("refused cancellation mutated the order")
			}
		})
	}
}
