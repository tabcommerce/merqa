package orders

import (
	"testing"
)

// The list counts a bounded distance past the page it returns, so a store
// with more orders than that gets a lower bound and is told there are more.
func TestOrderListCountsABoundedDistancePastThePage(t *testing.T) {
	s := newShop(t)
	ctx := t.Context()
	s.exec(`INSERT INTO commerce.orders(id,number,source,order_state,funds_state,currency,price_decimals,total_amount,billing_address,created_at)
		SELECT 1000+g,(1000+g)::text,'checkout',CASE WHEN g%100=0 THEN 'cancelled' ELSE 'completed' END,'paid','EUR',2,10,'{"first_name":"Ada"}',
		       timestamptz '2026-01-01'+make_interval(mins => g)
		FROM generate_series(1,10030) g`)
	s.exec(`INSERT INTO commerce.order_lines(order_id,id,product_id,title,quantity,unit_price,total_net) SELECT 1000+g,1000+g,$1,'Shirt',2,5,10 FROM generate_series(10000,10030) g`, s.shirt)

	rows, page, err := s.svc.List(ctx, s.actor.StoreID, ListQuery{Page: 1, PerPage: 25})
	if err != nil || len(rows) != 25 || rows[0].ID != 11030 || rows[24].ID != 11006 || rows[0].ItemsCount != 2 || page.Total != 10000 || !page.More {
		t.Fatalf("first page: %d rows, %+v, %v", len(rows), page, err)
	}
	work, err := s.svc.Workspace(ctx, s.actor.StoreID, WorkspaceQuery{Page: 1, PerPage: 25, Fulfillment: "unfulfilled"})
	if err != nil || len(work.Items) != 25 || work.Items[0].ID != 11030 || work.Total != 31 || work.TotalMore {
		t.Fatalf("unfulfilled: %d rows, total %d more %t, %v", len(work.Items), work.Total, work.TotalMore, err)
	}
	if work, err = s.svc.Workspace(ctx, s.actor.StoreID, WorkspaceQuery{Page: 1, PerPage: 25}); err != nil || work.Total != 10000 || !work.TotalMore {
		t.Fatalf("workspace: total %d more %t, %v", work.Total, work.TotalMore, err)
	}
	// A page near the bound counts on to the next one, which here reaches the end.
	rows, page, err = s.svc.List(ctx, s.actor.StoreID, ListQuery{Page: 400, PerPage: 25})
	if err != nil || len(rows) != 25 || rows[0].ID != 1055 || page.Total != 10030 || page.More {
		t.Fatalf("page 400: %d rows, %+v, %v", len(rows), page, err)
	}
	rows, page, err = s.svc.List(ctx, s.actor.StoreID, ListQuery{Page: 402, PerPage: 25})
	if err != nil || len(rows) != 5 || rows[4].ID != 1001 || page.Total != 10030 || page.More {
		t.Fatalf("last page: %d rows, %+v, %v", len(rows), page, err)
	}
	// A filter that matches fewer orders is counted exactly.
	if rows, page, err = s.svc.List(ctx, s.actor.StoreID, ListQuery{Page: 1, PerPage: 25, Status: "cancelled"}); err != nil || len(rows) != 25 || page.Total != 100 || page.More {
		t.Fatalf("cancelled: %d rows, %+v, %v", len(rows), page, err)
	}
}

// The payment-attention summary counts the orders a dispute holds and names the newest five.
func TestWorkspaceNamesTheNewestDisputedOrders(t *testing.T) {
	s := newShop(t)
	s.exec(`INSERT INTO commerce.orders(id,number,source,order_state,funds_state,currency,total_amount,fulfillment_holds,created_at)
		SELECT g,'N'||g,'checkout',CASE WHEN g=9 THEN 'checkout-draft' ELSE 'processing' END,'paid','EUR',10,
		       CASE WHEN g%2=1 THEN '{dispute}'::text[] WHEN g=2 THEN '{review}'::text[] END,timestamptz '2026-01-01'+make_interval(mins => g)
		FROM generate_series(1,16) g`)
	res, err := s.svc.Workspace(t.Context(), s.actor.StoreID, WorkspaceQuery{Page: 1, PerPage: 25, IncludePaymentAttention: true})
	if err != nil || res.PaymentAttention == nil || res.PaymentAttention.Count != 7 || len(res.PaymentAttention.Orders) != 5 {
		t.Fatalf("payment attention: %+v %v", res.PaymentAttention, err)
	}
	clear, err := s.svc.Workspace(t.Context(), s.actor.StoreID, WorkspaceQuery{Page: 1, PerPage: 2, Attention: "clear", IncludePaymentAttention: true})
	if err != nil || clear.Total != 7 || len(clear.Items) != 2 || clear.Items[0].ID != 16 || clear.Items[1].ID != 14 || clear.PaymentAttention.Count != 7 {
		t.Fatalf("holds must be excluded before pagination: %+v %v", clear, err)
	}
	for i, want := range []int64{15, 13, 11, 7, 5} {
		if got := res.PaymentAttention.Orders[i]; got.ID != want || got.Number != "N"+ref(want) || len(got.Codes) != 1 || got.Codes[0] != "dispute_open" {
			t.Fatalf("order %d: %+v", i, got)
		}
	}
	if res, err = s.svc.Workspace(t.Context(), s.actor.StoreID, WorkspaceQuery{Page: 1, PerPage: 25, Attention: "payment"}); err != nil || res.Total != 7 || res.Items[0].ID != 15 {
		t.Fatalf("attention filter: %+v %v", res, err)
	}
}
