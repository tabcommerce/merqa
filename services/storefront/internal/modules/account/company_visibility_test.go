package account

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"tabcommerce.io/storefront/internal/storeapi"
)

func TestAccountCompanyVisibility(t *testing.T) {
	ctx := t.Context()
	c := newCenter(t)
	buyer := c.signIn(t, "buyer@example.test")
	manager := c.signIn(t, "manager@example.test")
	peer := c.signIn(t, "peer@example.test")
	personal := c.visit(buyer.Session)
	admin := c.visit(manager.Session)
	ordering := c.visit(peer.Session)
	locations := func(v Visit, want int) []CompanyLocation {
		t.Helper()
		state, err := c.svc.State(ctx, v)
		if err != nil || len(state.CompanyLocations) != want {
			t.Fatalf("locations: %+v, want %d, err %v", state.CompanyLocations, want, err)
		}
		return state.CompanyLocations
	}
	history := func(v Visit, want int) []OrderRow {
		t.Helper()
		list, err := c.svc.Orders(ctx, v, 1)
		if err != nil || list.Total != want || len(list.Orders) != want {
			t.Fatalf("history: %+v, want %d, err %v", list, want, err)
		}
		return list.Orders
	}
	hidden := func(v Visit, id string) {
		t.Helper()
		if _, err := c.svc.Order(ctx, v, id); !errors.Is(err, ErrNoOrder) {
			t.Fatalf("order %s should not be visible: %v", id, err)
		}
	}
	checkJSON := func(value any, forbidden ...string) {
		t.Helper()
		b, err := json.Marshal(value)
		if err != nil {
			t.Fatal(err)
		}
		for _, key := range forbidden {
			if strings.Contains(string(b), key) {
				t.Fatalf("unexpected %s in %s", key, b)
			}
		}
	}

	item := c.Product("Book", "book", "10")
	c.buy(t, buyer.Session, buyer.Customer.Email, item, 1)
	row := history(personal, 1)[0]
	detail, err := c.svc.Order(ctx, personal, row.ID)
	if err != nil {
		t.Fatal(err)
	}
	checkJSON(row, "company_purchase", "company_deposit")
	checkJSON(detail, "company_purchase", "company_deposit")
	locations(personal, 0)

	c.Exec(`INSERT INTO commerce.company_records(id,parent_id,name,purchasing,billing_address,note,tax_id) VALUES
		(90,NULL,'Business','{}','{}','private',''),
		(91,90,'North',jsonb_build_object('buyers',jsonb_build_object($1::bigint::text,'ordering',$2::bigint::text,'admin',$3::bigint::text,'ordering'),
			'terms',30,'deposit_percent',25,'address','{}'::jsonb,'vat_status','private'),
			'{"country":"US","city":"Austin","address_1":"1 Main St"}','private','private'),
		(92,90,'South',jsonb_build_object('buyers',jsonb_build_object($1::bigint::text,'admin',$2::bigint::text,'inactive',$3::bigint::text,'admin'),
			'address','{"country":"US","city":"Dallas","address_1":"2 Main St"}'::jsonb),'{}','','')`,
		buyer.Customer.ID, manager.Customer.ID, peer.Customer.ID)
	locations(c.visit(""), 0)
	north := locations(admin, 1)[0]
	if north.ID != "91" || north.Company != "Business" || north.Name != "North" || north.Role != "admin" ||
		north.Terms != 30 || north.DepositPercent != 25 || !north.Review || north.Flexible || north.Address == nil ||
		north.BillingAddress["city"] != "Austin" {
		t.Fatalf("admin location: %+v", north)
	}
	checkJSON(north, "buyers", "private", "vat_status", "tax_id", "note", "revision")
	peerLocations := locations(ordering, 2)
	if peerLocations[0].Role != "ordering" || peerLocations[1].Role != "admin" || peerLocations[1].Address["city"] != "Dallas" {
		t.Fatal("wrong role or shipping address")
	}
	history(admin, 0)
	hidden(admin, row.ID)

	// Keep the historical company and location names even after a rename.
	c.Exec(`UPDATE commerce.orders SET business_purchase='{"location_id":"91","company":"Original","location":"Old North",
		"catalog":"private","revision":"1","po":"PO-1","terms":30,"review":true,"tax_exempt":true,
		"deposit_percent":25,"deposit_amount":"3.75","balance_amount":"11.25","deposit_received":true}' WHERE id::text=$1`, row.ID)
	want := storeapi.CompanyPurchase{LocationID: "91", Company: "Original", Location: "Old North", PO: "PO-1", Terms: 30, Review: true, TaxExempt: true}
	placed, err := time.Parse(time.RFC3339, row.CreatedAt)
	if err != nil {
		t.Fatal(err)
	}
	deposit := storeapi.CompanyDeposit{Percent: 25, Amount: 375, Balance: 1125, Terms: 30, Received: true,
		BalanceDueAt: placed.AddDate(0, 0, 30).Format(time.RFC3339)}
	checkOrder := func(v Visit) {
		t.Helper()
		r := history(v, 1)[0]
		o, err := c.svc.Order(ctx, v, row.ID)
		if err != nil {
			t.Fatal(err)
		}
		if r.ID != row.ID || r.CompanyPurchase == nil || *r.CompanyPurchase != want || o.CompanyPurchase == nil || *o.CompanyPurchase != want ||
			r.CompanyDeposit == nil || *r.CompanyDeposit != deposit || o.CompanyDeposit == nil || *o.CompanyDeposit != deposit ||
			r.PayURL != "" || o.PayURL != "" {
			t.Fatalf("order: %+v / %+v, deposit %+v / %+v", r.CompanyPurchase, o.CompanyPurchase, r.CompanyDeposit, o.CompanyDeposit)
		}
		checkJSON(r, "catalog", "private", "revision")
		checkJSON(o.CompanyPurchase, "catalog", "private", "revision")
		for _, payment := range []*CompanyPayment{r.CompanyPayment, o.CompanyPayment} {
			if deposit.Settled {
				if payment != nil {
					t.Fatalf("settled order still requests payment: %+v", payment)
				}
			} else if payment == nil || *payment != (CompanyPayment{Part: "balance", Amount: 1125, DueAt: deposit.BalanceDueAt}) {
				t.Fatalf("expected a balance without a payment link: %+v", payment)
			}
		}
	}
	checkOrder(admin)
	// An administrator of South with ordering access in North cannot see a colleague's North order.
	history(ordering, 0)
	hidden(ordering, row.ID)

	c.Exec(`UPDATE commerce.company_records SET purchasing=jsonb_set(purchasing,'{buyers}','{}'),revision=revision+1 WHERE id=91`)
	locations(admin, 0)
	history(admin, 0)
	hidden(admin, row.ID)
	checkOrder(personal)
	c.Exec(`UPDATE commerce.orders SET paid_at=now(),funds_state='paid' WHERE id::text=$1`, row.ID)
	deposit.Settled = true
	deposit.BalanceDueAt = ""
	checkOrder(personal)
}
