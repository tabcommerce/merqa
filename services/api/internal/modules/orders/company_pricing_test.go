package orders

import (
	"testing"

	"github.com/google/uuid"
)

func TestCompanyDraftTaxAndDeposit(t *testing.T) {
	for _, tc := range []struct{ name, origin, flags, tax, total, balance string }{
		{"exempt", "DE", `"tax_exempt":true`, "0.00", "25.00", "20.00"},
		{"intra EU", "FR", `"reverse_charge":true,"vat_status":"valid","vat_country":"DE"`, "0.00", "25.00", "20.00"},
		{"domestic", "DE", `"reverse_charge":true,"vat_status":"valid","vat_country":"DE"`, "4.75", "29.75", "24.75"},
		{"unverified", "FR", `"reverse_charge":true,"vat_status":"unavailable","vat_country":"DE"`, "4.75", "29.75", "24.75"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := newShop(t)
			s.exec("UPDATE commerce.stock_locations SET country_code=$1", tc.origin)
			s.exec(`INSERT INTO commerce.customers(id,email) VALUES(20,'buyer@example.test');
 INSERT INTO commerce.company_records(id,parent_id,name,purchasing,billing_address) VALUES (88,NULL,'Acme','{}','{}'),(89,88,'HQ','{"buyers":{"20":"ordering"},"terms":30,"review":true,"flexible":false,"address":{"city":"Berlin","address_1":"Company St","country":"DE"},"deposit_percent":25,` + tc.flags + `}','{"country":"DE","city":"Bonn","address_1":"Accounts St"}')`)
			lines := []ManualLine{{ProductID: s.shirt, Quantity: 1}}
			quote, err := s.svc.QuoteManualShipping(t.Context(), s.actor.StoreID, ManualShippingQuote{CustomerID: "20", LocationID: "89", Amount: "5", LineItems: lines})
			if err != nil || (quote.Tax == "0.00") != (tc.tax == "0.00") {
				t.Fatal(quote, err)
			}
			in := ManualInput{Key: uuid.NewString(), Order: ManualOrder{Status: "checkout-draft", CustomerID: 20, LocationID: "89", Billing: german, Shipping: german, LineItems: lines, ShippingLines: &[]ManualShippingLine{{MethodTitle: "Courier", Amount: "5", Tax: "0.95"}}}}
			saved, err := s.svc.SaveManual(t.Context(), s.actor, in)
			if err != nil || saved.Status != "saved" {
				t.Fatal(saved, err)
			}
			draft, err := s.svc.ManualDraft(t.Context(), s.actor.StoreID, saved.ID)
			if err != nil {
				t.Fatal(err)
			}
			draft.Order.Status = "pending"
			out, err := s.svc.SaveManual(t.Context(), s.actor, ManualInput{ID: saved.ID, Key: uuid.NewString(), ExpectedVersion: draft.Version, Order: draft.Order})
			if err != nil || out.Status != "saved" {
				t.Fatal(out, err)
			}
			o := s.order(out.ID)
			if o.Business == nil || o.Business.DepositAmount != "5.00" || o.Business.BalanceAmount != tc.balance || o.Total != tc.total || o.TotalTax != tc.tax || o.Billing.Address1 != "Accounts St" || o.Billing.Email != german.Email || o.Shipping.Address1 != "Company St" || o.Shipping.LastName != german.LastName {
				t.Fatalf("agreement %+v tax %s total %s addresses %+v / %+v", o.Business, o.TotalTax, o.Total, o.Billing, o.Shipping)
			}
		})
	}
}

func TestCompanyApprovalKeepsDiscountedDeposit(t *testing.T) {
	s := newShop(t)
	capID := s.product("Cap", "6", true, false)
	s.stock(capID, 12, 5)
	s.exec(`INSERT INTO commerce.customers(id,email) VALUES(20,'buyer@example.test');
 INSERT INTO commerce.company_records(id,parent_id,name,purchasing) VALUES (88,NULL,'Acme','{}'),(89,88,'HQ','{"buyers":{"20":"ordering"},"terms":30,"review":true,"flexible":true,"address":{},"tax_exempt":true,"deposit_percent":25}')`)
	in := ManualInput{Key: uuid.NewString(), Order: ManualOrder{Status: "checkout-draft", CustomerID: 20, LocationID: "89", Billing: german, Shipping: german, LineItems: []ManualLine{{ProductID: s.shirt, Quantity: 1}, {ProductID: capID, Quantity: 2}}}}
	saved, err := s.svc.SaveManual(t.Context(), s.actor, in)
	if err != nil || saved.Status != "saved" {
		t.Fatal(saved, err)
	}
	s.exec(`UPDATE commerce.orders SET source='storefront',payment_method='company_terms',discount_total=2,total_amount=30,shop_total_minor=3000,business_purchase=business_purchase || '{"deposit_amount":"7.50","balance_amount":"22.50"}'::jsonb WHERE id=$1`, saved.ID)
	s.exec(`UPDATE commerce.order_lines SET total_net=18 WHERE order_id=$1 AND product_id=$2`, saved.ID, s.shirt)
	draft, err := s.svc.ManualDraft(t.Context(), s.actor.StoreID, saved.ID)
	if err != nil {
		t.Fatal(err)
	}
	draft.Order.Status = "pending"
	out, err := s.svc.SaveManual(t.Context(), s.actor, ManualInput{ID: saved.ID, Key: uuid.NewString(), ExpectedVersion: draft.Version, Order: draft.Order})
	if err != nil || out.Status != "saved" {
		t.Fatal(out, err)
	}
	o := s.order(out.ID)
	if o.Business == nil || o.Business.DepositAmount != "7.50" || o.Business.BalanceAmount != "22.50" || o.Total != "30.00" || o.DiscountTotal != "2.00" || o.LineItems[0].Total != "18.00" || s.balance(s.shirt, 12) != 7 {
		t.Fatalf("approval changed the offer %+v %s %s", o.Business, o.Total, o.DiscountTotal)
	}
	if s.balance(capID, 12) != 3 || s.count(`SELECT count(*) FROM commerce.order_lines WHERE order_id=$1
 AND ((product_id=$2 AND deducted_qty=1) OR (product_id=$3 AND deducted_qty=2))`, out.ID, s.shirt, capID) != 2 {
		t.Fatal("approval did not reserve the quoted quantities for both items")
	}
}

func TestCompanyApprovalGuardsQuote(t *testing.T) {
	s := newShop(t)
	s.exec(`INSERT INTO commerce.customers(id,email) VALUES(20,'buyer@example.test');
 INSERT INTO commerce.company_records(id,parent_id,name,purchasing) VALUES (88,NULL,'Acme','{}'),(89,88,'HQ','{"buyers":{"20":"ordering"},"terms":30,"review":true,"flexible":true,"address":{},"tax_exempt":true,"deposit_percent":25}')`)
	saved, err := s.svc.SaveManual(t.Context(), s.actor, ManualInput{Key: uuid.NewString(), Order: ManualOrder{Status: "checkout-draft", CustomerID: 20, LocationID: "89", Billing: german, Shipping: german, LineItems: []ManualLine{{ProductID: s.shirt, Quantity: 1}}}})
	if err != nil || saved.Status != "saved" {
		t.Fatal(saved, err)
	}
	s.exec(`UPDATE commerce.orders SET source='storefront', payment_method='company_terms' WHERE id=$1`, saved.ID)
	draft, err := s.svc.ManualDraft(t.Context(), s.actor.StoreID, saved.ID)
	if err != nil {
		t.Fatal(err)
	}
	s.exec(`UPDATE commerce.products SET regular_price=40 WHERE id=$1`, s.shirt)
	s.exec(`UPDATE commerce.company_records SET revision=revision+1,note='internal' WHERE id=89`)
	reject := func(edit ManualOrder) {
		t.Helper()
		out, err := s.svc.SaveManual(t.Context(), s.actor, ManualInput{ID: saved.ID, Key: uuid.NewString(), ExpectedVersion: draft.Version, Order: edit})
		if err != nil || out.Status != "failed" || out.Message == "" {
			t.Fatalf("unsafe edit: %+v %v", out, err)
		}
		if reopened, err := s.svc.ManualDraft(t.Context(), s.actor.StoreID, saved.ID); err != nil || reopened.Version != draft.Version || s.balance(s.shirt, 12) != 8 {
			t.Fatal("declined edit changed draft or inventory", err)
		}
	}
	personal := draft.Order
	personal.LocationID = ""
	reject(personal)
	draft.Order.Status = "pending"
	moved := draft.Order
	moved.Shipping.Postcode = "80331"
	reject(moved)
	s.exec(`UPDATE commerce.company_records SET purchasing=purchasing||'{"terms":60}',revision=revision+1 WHERE id=89`)
	reject(draft.Order)
	s.exec(`UPDATE commerce.company_records SET purchasing=purchasing||'{"terms":30}',revision=revision+1 WHERE id=89`)
	draft.Order.Shipping.Address1 = "Street 2"
	in := ManualInput{ID: saved.ID, Key: uuid.NewString(), ExpectedVersion: draft.Version, Order: draft.Order}
	for range 2 {
		out, err := s.svc.SaveManual(t.Context(), s.actor, in)
		if err != nil || out.Status != "saved" {
			t.Fatal(out, err)
		}
		o := s.order(saved.ID)
		if o.Total != "20.00" || o.Business.DepositAmount != "5.00" || o.Shipping.Address1 != "Street 2" || s.balance(s.shirt, 12) != 7 {
			t.Fatalf("unexpected approval: %s %+v %+v", o.Total, o.Business, o.Shipping)
		}
	}
}
