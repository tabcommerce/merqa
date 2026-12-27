package orders

import (
	"testing"

	"github.com/google/uuid"
)

func TestDigitalOrderManagement(t *testing.T) {
	s := newShop(t)
	ctx := t.Context()
	s.exec("INSERT INTO commerce.digital_files(id,name,bytes,digest) VALUES ('aaaaaaaa-aaaa-4aaa-aaaa-aaaaaaaaaaaa','guide.pdf',9,repeat('0',64))")
	s.exec("INSERT INTO commerce.digital_product_offers(product_id,max_downloads,lifetime_days) VALUES($1,2,1)", s.ebook)
	s.exec("INSERT INTO commerce.digital_product_files(product_id,position,file_id) VALUES($1,1,'aaaaaaaa-aaaa-4aaa-aaaa-aaaaaaaaaaaa')", s.ebook)
	id := s.place(ManualLine{ProductID: s.ebook, Quantity: 1}, ManualLine{ProductID: s.shirt, Quantity: 1})
	s.paid(id)
	report, err := s.svc.Downloads(ctx, id, "")
	if err != nil || len(report.Files) != 1 || report.Files[0].Status != "ready" {
		t.Fatalf("%+v %v", report, err)
	}
	g := report.Files[0]
	for _, action := range []string{"resend", "reset", "extend", "revoke"} {
		cmd := DownloadAction{Key: uuid.NewString(), Grant: g.ID, Revision: g.Revision, Action: action}
		for range 2 {
			if err := s.svc.ChangeDownload(ctx, s.actor, id, cmd); err != nil {
				t.Fatalf("%s: %v", action, err)
			}
		}
		report, err = s.svc.Downloads(ctx, id, "")
		if err != nil {
			t.Fatal(err)
		}
		g = report.Files[0]
	}
	if g.Status != "revoked" || len(report.Events) != 3 {
		t.Fatalf("unexpected report %+v", report)
	}
	// Events can share a timestamp. A newer transfer must not shift earlier pages.
	s.exec(`INSERT INTO commerce.download_events(grant_id,file_id,kind,agent)
 SELECT g.id,g.file_id,'sent',n::text FROM commerce.download_grants g CROSS JOIN generate_series(1,150) n`)
	first, err := s.svc.Downloads(ctx, id, "")
	if err != nil || len(first.Events) != 100 || first.Next == "" {
		t.Fatalf("first page %v", err)
	}
	s.exec("INSERT INTO commerce.download_events(grant_id,file_id,kind,agent) SELECT id,file_id,'sent','new' FROM commerce.download_grants")
	second, err := s.svc.Downloads(ctx, id, first.Next)
	if err != nil || len(second.Events) != 53 || second.Next != "" {
		t.Fatalf("last page %v", err)
	}
	seen := map[string]bool{}
	for _, e := range append(first.Events, second.Events...) {
		if e.Kind == "sent" {
			seen[e.Agent] = true
		}
	}
	if len(seen) != 150 || seen["new"] {
		t.Fatalf("missing or overlapping events: %d", len(seen))
	}
}

func TestSingleDigitalManualQuantity(t *testing.T) {
	s := newShop(t)
	s.exec("INSERT INTO commerce.digital_files(id,name,bytes,digest) VALUES ('aaaaaaaa-aaaa-4aaa-aaaa-aaaaaaaaaaaa','guide.pdf',9,repeat('0',64))")
	s.exec("INSERT INTO commerce.digital_product_offers(product_id) VALUES($1)", s.ebook)
	s.exec("INSERT INTO commerce.digital_product_files(product_id,position,file_id) VALUES($1,1,'aaaaaaaa-aaaa-4aaa-aaaa-aaaaaaaaaaaa')", s.ebook)
	save := func(status string, lines ...ManualLine) ManualOutcome {
		t.Helper()
		out, err := s.svc.SaveManual(t.Context(), s.actor, ManualInput{Key: uuid.NewString(), Order: ManualOrder{Status: status, Billing: german, Shipping: german, LineItems: lines}})
		if err != nil {
			t.Fatal(err)
		}
		return out
	}
	one := ManualLine{ProductID: s.ebook, Quantity: 1}
	two := ManualLine{ProductID: s.ebook, Quantity: 2}
	for _, status := range []string{"checkout-draft", "pending"} {
		for _, lines := range [][]ManualLine{{two}, {one, one}} {
			if out := save(status, lines...); out.Status != "failed" || out.Message == "" {
				t.Fatalf("expected quantity refusal: %+v", out)
			}
		}
	}
	if s.count("SELECT count(*) FROM commerce.orders") != 0 {
		t.Fatal("invalid order persisted")
	}
	if out := save("checkout-draft", one); out.Status != "saved" {
		t.Fatal(out)
	}
	s.exec("UPDATE commerce.digital_product_offers SET multiple=true")
	if out := save("pending", two); out.Status != "saved" {
		t.Fatal(out)
	}
}

func TestMixedFulfillment(t *testing.T) {
	s := newShop(t)
	id := s.place(ManualLine{ProductID: s.shirt, Quantity: 3}, ManualLine{ProductID: s.ebook, Quantity: 1})
	s.paid(id)
	o := s.order(id)
	shirt, book := o.LineItems[0].ID, o.LineItems[1].ID
	if s.count("SELECT count(*) FROM commerce.order_fulfillment_plans WHERE line_id=$1", book) != 0 {
		t.Fatal("virtual line has a shipping plan")
	}
	// Older checkouts saved a location-less plan even for a virtual line.
	s.exec("INSERT INTO commerce.order_fulfillment_plans(order_id,position,line_id,quantity,backorder) VALUES ($1,99,$2,1,false)", id, book)
	check := func(want int) {
		t.Helper()
		o = s.order(id)
		state := "unfulfilled"
		if want == 0 {
			state = "fulfilled"
		} else if want < 3 {
			state = "partially_fulfilled"
		}
		// A manual refund already updated the line, so counting its allocation
		// a second time would mark the order fulfilled one shipment too soon.
		page, err := s.svc.Workspace(t.Context(), s.actor.StoreID, WorkspaceQuery{Page: 1, PerPage: 1, Fulfillment: state})
		if err != nil || len(page.Items) != 1 || page.Items[0].Fulfillment != state {
			t.Fatalf("expected %s: %+v %v", state, page, err)
		}
		if len(o.FulfillmentPlan) != 1 || len(o.FulfillmentLocations) != 1 || o.FulfillmentPlan[0].ItemID != shirt || o.FulfillmentLocations[0].Lines[0].Unfulfilled != want || o.LineItems[0].PendingQuantity != want || o.LineItems[1].PendingQuantity != 0 {
			t.Fatalf("expected %d pending physical units: %+v", want, o.FulfillmentLocations)
		}
	}
	check(3)
	for i := 0; i < 2; i++ {
		if _, err := s.svc.CreateShipment(t.Context(), s.actor, id, ShipmentInput{Items: []ShipmentItem{{LineItemID: shirt, Quantity: 1}}, MarkCompleted: i == 1}); err != nil {
			t.Fatal(err)
		}
		if i == 0 {
			check(2)
			if _, err := s.svc.Refund(t.Context(), s.actor, id, RefundInput{Amount: "23.80", Items: []RefundLine{{ID: shirt, Quantity: 1}}, IdempotencyKey: uuid.NewString()}); err != nil {
				t.Fatal(err)
			}
			check(1)
		}
	}
	check(0)
	if o.FulfillmentStatus != "fulfilled" {
		t.Fatal(o.FulfillmentStatus)
	}
}
