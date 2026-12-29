package cart

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"os"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/google/uuid"

	paytest "tabcommerce.io/api/testdata/checkout"
	jobtest "tabcommerce.io/jobs/testdata/checkout"
	provider "tabcommerce.io/platform/payments"
	"tabcommerce.io/platform/pgtest/roletest"
	"tabcommerce.io/storefront/internal/modules/markets"
	"tabcommerce.io/storefront/internal/storeapi"
)

type companyGateway struct {
	shopperProvider
	createsByRevision map[int64]int64
}

func (p *companyGateway) Create(_ context.Context, a provider.Attempt, id string) (string, error) {
	if _, exists := p.createsByRevision[a.Revision]; exists || id == "" {
		return "", provider.ErrMismatch
	}
	p.createsByRevision[a.Revision] = a.Amount.Minor
	p.creates++
	return fmt.Sprintf("pi_company%d", a.Revision), nil
}
func (p *companyGateway) Confirm(_ context.Context, a provider.Attempt, ref, id, method string) error {
	if ref != fmt.Sprintf("pi_company%d", a.Revision) || id == "" || method != fmt.Sprintf("pm_company%d", a.Revision) {
		return provider.ErrMismatch
	}
	p.confirms++
	return nil
}
func (p *companyGateway) Lookup(_ context.Context, a provider.Attempt, ref string) (provider.Observation, error) {
	if ref != fmt.Sprintf("pi_company%d", a.Revision) || p.createsByRevision[a.Revision] != a.Amount.Minor {
		return provider.Observation{}, provider.ErrMismatch
	}
	return provider.Observation{Reference: ref, State: provider.Captured, Amount: a.Amount}, nil
}

func companyTender(rev, amount int64, part string) []storeapi.KeyValue {
	return append(card(16800, fmt.Sprintf("pm_company%d", rev)).PaymentData, storeapi.KeyValue{Key: "amount_due", Value: strconv.FormatInt(amount, 10)}, storeapi.KeyValue{Key: "payment_part", Value: part})
}

func TestCompanyCardInstalments(t *testing.T) {
	for _, pct := range []int64{25, 50, 30} {
		t.Run(strconv.FormatInt(pct, 10), func(t *testing.T) {
			ctx := t.Context()
			gw := &companyGateway{createsByRevision: map[int64]int64{}}
			s, svc, _, _, selectGrant := cardShop(t, gw)
			selectGrant()
			product := s.Product("Cables", "cables", "163")
			s.TrackProduct(product, 5)
			s.Exec(`INSERT INTO commerce.company_records(id,parent_id,name,purchasing) VALUES
            (90,NULL,'Business','{}'),
            (91,90,'Branch',jsonb_build_object('buyers',jsonb_build_object($1::bigint::text,'ordering'),'terms',7,'deposit_percent',$2::int,'flexible',true,'address','{}'::jsonb))`, s.customer, pct)
			_, token := s.add(t, "", product, 1)
			v := s.visit(token)
			v.Customer = "ada"
			v.Shopper = storeapi.Shopper{IP: "198.51.100.33"}
			location := "91"
			ch, _, err := svc.UpdateCustomer(ctx, v, storeapi.CustomerInput{BillingAddress: home, ShippingAddress: home, LocationID: &location})
			if err != nil || ch.Cart.Total != 16800 || ch.CompanyDeposit == nil || ch.CompanyDeposit.Amount != 168*pct {
				t.Fatalf("company quote %+v %v", ch, err)
			}
			if !slices.Contains(ch.PaymentMethods, "merqa_stripe") {
				t.Fatalf("no company card %v", ch.PaymentMethods)
			}
			in := card(16800, "pm_company1")
			in.LocationID, in.LocationRevision = location, ch.Locations[0].Revision
			in.PaymentData = companyTender(1, 168*pct, "deposit")
			stale := in
			for _, bad := range [][]storeapi.KeyValue{companyTender(1, 16800, "deposit"), companyTender(1, 168*pct, "balance"), append(companyTender(1, 168*pct, "deposit"), storeapi.KeyValue{Key: "payment_part", Value: "deposit"})} {
				stale.PaymentData = bad
				if _, _, err := svc.Submit(ctx, v, stale); err == nil || gw.creates != 0 || s.Count(`SELECT count(*) FROM commerce.orders`) != 0 {
					t.Fatal("placed stale payment")
				}
			}
			out, _, err := svc.Submit(ctx, v, in)
			if err != nil || out.Payment.Status != "awaiting_payment" || gw.createsByRevision[1] != 168*pct {
				t.Fatalf("deposit %+v %v %+v", out, err, gw)
			}
			if s.Count(`SELECT count(*) FROM commerce.orders WHERE funds_state='unpaid' AND paid_at IS NULL AND business_purchase->>'deposit_received'='true' AND total_amount=168`) != 1 || s.Count(`SELECT count(*) FROM commerce.payment_outbox WHERE topic='order.paid'`) != 0 {
				t.Fatal("deposit incorrectly settled the order")
			}
			key := out.Order.Key
			if got, _, err := svc.CompletePayment(ctx, v); err != nil || got.Payment.Status != "awaiting_payment" {
				t.Fatalf("cart completion %+v %v", got, err)
			}
			if got, err := svc.CompleteOrderPayment(ctx, v, 0, key); err != nil || got.Payment.Status != "awaiting_payment" {
				t.Fatalf("completion %+v %v", got, err)
			}
			if got, err := svc.ResumePayment(ctx, v, key, ""); err != nil || got.Payment.Status != "awaiting_payment" {
				t.Fatalf("resume %+v %v", got, err)
			}
			if status, err := svc.PayStatus(ctx, v, 0, key, ""); err != nil || status.PaymentPart != "balance" || status.State != "pay" {
				t.Fatalf("poll %+v %v", status, err)
			}
			if _, _, err := svc.Submit(ctx, v, in); err != nil || gw.creates != 1 {
				t.Fatalf("deposit retry %v", err)
			}
			v.Token = ""
			page, err := svc.OrderPay(ctx, s.ID, Customer{ID: s.customer}, markets.Selection{}, 0, key, "")
			due := 16800 - 168*pct
			if err != nil || page.State != "pay" || page.PaymentPart != "balance" || page.AmountDue != due || len(page.PaymentMethods) != 1 || page.PaymentMethods[0].ID != "merqa_stripe" {
				t.Fatalf("balance page %+v %v", page, err)
			}
			pay := func(data []storeapi.KeyValue) error {
				_, _, err := svc.PayOrder(ctx, v, 0, key, "", "merqa_stripe", data)
				return err
			}
			for _, stale := range [][]storeapi.KeyValue{in.PaymentData, companyTender(1, due, "balance"), companyTender(2, 16800, "balance"), companyTender(2, due, "deposit")} {
				if pay(stale) == nil || gw.creates != 1 {
					t.Fatal("stale instalment charged")
				}
			}
			data := companyTender(2, due, "balance")
			if pct == 30 {
				checkCompanyReceipts(t, s, true)
				if pay(data) == nil || gw.creates != 1 {
					t.Fatal("balance collected after deposit refund")
				}
				return
			}
			if pct == 50 {
				s.Exec(`UPDATE commerce.orders SET order_state='processing',version=version+1; INSERT INTO commerce.order_fulfillments(order_id,status) SELECT id,'shipped' FROM commerce.orders`)
			}
			if err := pay(data); err != nil || gw.createsByRevision[2] != due {
				t.Fatalf("balance %v %+v", err, gw)
			}
			if pay(data) == nil || gw.creates != 2 || gw.confirms != 2 {
				t.Fatal("balance charged twice")
			}
			if s.Count(`SELECT count(*) FROM commerce.orders`) != 1 || s.Count(`SELECT count(*) FROM commerce.orders WHERE funds_state='paid' AND paid_at IS NOT NULL AND total_amount=168`) != 1 || s.Count(`SELECT count(*) FROM commerce.payment_captures`) != 2 || s.Count(`SELECT count(*) FROM commerce.payment_outbox WHERE topic='order.paid'`) != 1 || s.Count(`SELECT sum(quantity) FROM commerce.stock_balances WHERE owner_id=$1`, product) != 4 {
				t.Fatal("wrong order, receipts, events or inventory")
			}
			if pct == 25 {
				checkCompanyReceipts(t, s, false)
			}
		})
	}
}

func checkCompanyReceipts(t *testing.T, s shop, depositOnly bool) {
	t.Helper()
	ctx := t.Context()
	role := func(n string) string { return "../../../../../db/roles/" + n + ".sql" }
	pay := roletest.Committed(t, s.DB, role("payments"), "company_pay_")
	jobs := roletest.Committed(t, s.DB, role("jobs"), "company_jobs_")
	api := roletest.Committed(t, s.DB, role("api"), "company_api_")
	server := httptest.NewServer(paytest.RecheckHandler(pay))
	defer server.Close()
	wake := func(business string) {
		t.Helper()
		var event uuid.UUID
		var digest string
		nonce := uuid.NewString()
		if err := s.DB.QueryRow(ctx, `UPDATE commerce.payment_outbox SET state='working',due_at=now()+interval '1 minute',job_id=1,wake_hash=sha256(convert_to($2,'UTF8')) WHERE business_key=$1 RETURNING event_id,digest`, business, nonce).Scan(&event, &digest); err != nil {
			t.Fatal(err)
		}
		err := jobtest.RecheckRefund(ctx, jobs, strings.TrimPrefix(server.URL, "http://"), s.ID, event, digest, nonce)
		if err != nil {
			t.Fatalf("project %s: %v", business, err)
		}
		s.Exec(`UPDATE commerce.payment_outbox SET state='done' WHERE event_id=$1 AND recheck_resolved`, event)
	}
	revisions := []int64{1, 2}
	if depositOnly {
		revisions = []int64{1}
	}
	for i, rev := range revisions {
		var id uuid.UUID
		var raw []byte
		if err := s.DB.QueryRow(ctx, `SELECT id,original_lines FROM commerce.payment_captures WHERE quote_revision=$1`, rev).Scan(&id, &raw); err != nil {
			t.Fatal(err)
		}
		check := func() {
			t.Helper()
			if result, err := paytest.ReceiptComparison(ctx, api, s.ID, id); err != nil || result != "matches" {
				t.Fatalf("receipt %d: %s, %v", rev, result, err)
			}
		}
		check()
		if i == 0 {
			type hold struct {
				rev      int
				decision string
				held     int64
			}
			holds := []hold{{1, "open", 1}, {2, "open", 1}, {1, "cleared", 1}, {2, "cleared", 0}}
			if depositOnly {
				holds = []hold{{1, "open", 1}, {1, "cleared", 0}}
			}
			for _, change := range holds {
				var receipt uuid.UUID
				var revision int64
				if err := s.DB.QueryRow(ctx, `UPDATE commerce.payment_captures SET disputes=jsonb_build_object('dp_test',$2::text),dispute_revision=dispute_revision+1 WHERE quote_revision=$1 RETURNING id,dispute_revision`, change.rev, change.decision).Scan(&receipt, &revision); err != nil {
					t.Fatal(err)
				}
				s.Exec(`UPDATE commerce.payment_outbox SET hold_version=(SELECT version FROM commerce.orders) WHERE hold_receipt=$1 AND hold_version IS NULL`, receipt)
				wake(fmt.Sprintf("hold:%s:%d", receipt, revision))
				if s.Count(`SELECT count(*) FROM commerce.orders WHERE 'dispute'=ANY(fulfillment_holds)`) != change.held {
					t.Fatal("wrong company dispute")
				}
				if change.held == 1 && s.Count(`SELECT count(*) FROM commerce.orders WHERE commerce.company_card_part(id) IS NOT NULL`) != 0 {
					t.Fatal("collection during dispute")
				}
			}
			if s.Count(`SELECT count(*) FROM commerce.payment_captures WHERE 'dispute'=ANY(woo_hold_reasons)`) != 0 {
				t.Fatal("stale hold after both disputes cleared")
			}
		}
		var lines map[string]paytest.Allocation
		if err := json.Unmarshal(raw, &lines); err != nil {
			t.Fatal(err)
		}
		cmd := uuid.New()
		if err := paytest.ReturnReceipt(ctx, pay, s.ID, id, cmd, lines); err != nil {
			t.Fatal(err)
		}
		wake("refund:" + cmd.String())
		audit, err := os.ReadFile("../../../../../db/commerce-audit.sql")
		if err != nil {
			t.Fatal(err)
		}
		var report struct {
			Recognized bool
			Review     struct {
				Refunds int `json:"refund_mismatches"`
			}
		}
		if err := s.DB.QueryRow(ctx, string(audit)).Scan(&report); err != nil || !report.Recognized || report.Review.Refunds != 0 {
			t.Fatalf("refund audit %+v %v", report, err)
		}
		check()
		if depositOnly {
			if s.Count(`SELECT count(*) FROM commerce.orders WHERE refunded_total=50.40 AND funds_state='refunded' AND paid_at IS NULL`) != 1 {
				t.Fatal("returned deposit counted as paid")
			}
			return
		}
		if s.Count(`SELECT count(*) FROM commerce.orders WHERE refunded_total=$1 AND funds_state=$2`, []int{42, 168}[i], []string{"partially_refunded", "refunded"}[i]) != 1 {
			t.Fatal("wrong aggregate refund")
		}
	}
}

func TestCompanyOfflineDepositCardBalance(t *testing.T) {
	for _, state := range []string{"pending", "processing", "completed"} {
		t.Run(state, func(t *testing.T) {
			ctx := t.Context()
			gw := &companyGateway{createsByRevision: map[int64]int64{}}
			s, svc, product, _, selectGrant := cardShop(t, gw)
			v := s.visit("")
			v.Customer = "ada"
			v.Shopper = storeapi.Shopper{IP: "198.51.100.41"}
			const key = "manual-company-order"
			s.Exec(`INSERT INTO commerce.orders(id,source,order_key,customer_id,currency,price_decimals,order_state,funds_state,payment_method,stock_state,billing_address,total_amount,subtotal_amount,business_purchase,completed_at)
    VALUES(46,'admin',$1,$2,'USD',2,$3,'unpaid','manual','reduced','{"email":"ada@example.test","country":"US","postcode":"94105"}',168,168,
    '{"location_id":"91","terms":7,"deposit_percent":25,"review":false,"deposit_amount":"42.00","balance_amount":"126.00","deposit_received":true}',CASE WHEN $3='completed' THEN now()-interval '1 day' END)`, key, s.customer, state)
			s.Exec(`INSERT INTO commerce.order_lines(id,order_id,title,product_id,quantity,virtual,total_net,deducted_qty) VALUES(46,46,'Guide',$1,1,false,168,1)`, product)
			s.Exec(`UPDATE commerce.stock_balances SET quantity=4 WHERE owner_id=$1`, product)
			s.Exec(`INSERT INTO commerce.order_fulfillment_plans(order_id,position,line_id,owner_id,location_id,quantity,backorder)
    SELECT 46,1,46,owner_id,location_id,1,false FROM commerce.stock_balances WHERE owner_id=$1`, product)
			if state != "pending" {
				s.Exec(`INSERT INTO commerce.order_fulfillments(order_id,status) VALUES(46,'shipped')`)
			}
			page := func() *storeapi.OrderPay {
				result, err := svc.OrderPay(ctx, s.ID, Customer{ID: s.customer}, markets.Selection{}, 0, key, "")
				if err != nil {
					t.Fatal(err)
				}
				return result
			}
			if page().State == "pay" {
				t.Fatal("card not selected")
			}
			selectGrant()
			s.Exec(`UPDATE commerce.orders SET business_purchase=business_purchase||'{"review":true}'`)
			if page().State == "pay" {
				t.Fatal("review draft payable")
			}
			s.Exec(`UPDATE commerce.orders SET business_purchase=business_purchase||'{"review":false}'`)
			if p := page(); p.State != "pay" || p.PaymentPart != "balance" || p.AmountDue != 12600 {
				t.Fatalf("wrong balance %+v", p)
			}
			if p, e := svc.OrderPay(ctx, s.ID, Customer{}, markets.Selection{}, 0, key, "ada@example.test"); e != nil || p.State != "login_required" {
				t.Fatalf("ownership %+v %v", p, e)
			}
			if _, _, e := svc.PayOrder(ctx, v, 0, key, "", "merqa_stripe", companyTender(1, 4200, "deposit")); e == nil {
				t.Fatal("charged an offline deposit")
			}
			if r, _, e := svc.PayOrder(ctx, v, 0, key, "", "merqa_stripe", companyTender(2, 12600, "balance")); e != nil || r.Payment.Status != "success" {
				t.Fatalf("balance %+v %v", r, e)
			}
			if state == "pending" {
				state = "processing"
			}
			if gw.creates != 1 || gw.createsByRevision[2] != 12600 || s.Count(`SELECT count(*) FROM commerce.payment_captures`) != 1 || s.Count(`SELECT count(*) FROM commerce.orders WHERE funds_state='paid' AND order_state=$1 AND paid_at IS NOT NULL AND (order_state<>'completed' OR completed_at<now()-interval '23 hours')`, state) != 1 || s.Count(`SELECT sum(quantity) FROM commerce.stock_balances WHERE owner_id=$1`, product) != 4 {
				t.Fatal("wrong settlement, fulfillment or inventory")
			}
		})
	}
}
