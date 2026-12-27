package orders

import (
	"encoding/json"
	"testing"

	"github.com/google/uuid"

	"tabcommerce.io/api/internal/modules/audit"
	"tabcommerce.io/api/internal/persistence/postgres/sqlc"
)

func TestRefundMinorUnitsAndRateTotals(t *testing.T) {
	o := record{AdminOrdersByIDRow: sqlc.AdminOrdersByIDRow{FundsState: "paid", Currency: "USD", PriceDecimals: 2, TotalAmount: "2.00"}, lines: []sqlc.AdminOrderLinesRow{
		{ID: 1, Quantity: 1, TotalNet: "0.90", TotalTax: "0.10", TaxesByRate: []byte(`[{"rate_id":1,"total":"0.03"},{"rate_id":2,"total":"0.07"}]`)},
		{ID: 2, Quantity: 1, TotalNet: "0.90", TotalTax: "0.10", TaxesByRate: []byte(`[{"rate_id":1,"total":"0.10"}]`)},
	}}
	a, err := o.allocate(RefundInput{Amount: "0.13", Items: []RefundLine{{1, 1}, {2, 1}}})
	if err != nil {
		t.Fatal(err)
	}
	var sum int64
	for _, line := range a.lines {
		n, ok := minor(line.Net, 2)
		if !ok {
			t.Fatalf("fractional minor unit %s", line.Net)
		}
		tax, ok := minor(line.Tax, 2)
		if !ok {
			t.Fatalf("fractional tax %s", line.Tax)
		}
		var byRate int64
		for _, v := range line.rates {
			byRate += roundMinor(v, 2)
		}
		if byRate != tax {
			t.Fatalf("rate breakdown %d, want %d", byRate, tax)
		}
		sum += n + tax
	}
	if sum != 13 {
		t.Fatalf("posted %d cents", sum)
	}
}

func TestRefundPartialUnitUsesRemainingNetAndRates(t *testing.T) {
	o := record{AdminOrdersByIDRow: sqlc.AdminOrdersByIDRow{FundsState: "paid", Currency: "USD", PriceDecimals: 2, TotalAmount: "0.06"}, lines: []sqlc.AdminOrderLinesRow{
		{ID: 9, Quantity: 2, TotalNet: "0.05", TotalTax: "0.01", TaxesByRate: []byte(`[{"rate_id":7,"total":"0.01"}]`)},
	}}
	in := RefundInput{Amount: "0.03", Items: []RefundLine{{9, 1}}}
	for i, wantNet := range []int64{3, 2} {
		a, err := o.allocate(in)
		if err != nil || len(a.lines) != 1 {
			t.Fatalf("refund %d: %+v %v", i, a, err)
		}
		line := a.lines[0]
		if roundMinor(rat(line.Net), 2) != wantNet || roundMinor(rat(line.Tax), 2) != 3-wantNet {
			t.Fatalf("refund %d: got net %s tax %s", i, line.Net, line.Tax)
		}
		o.RefundedTotal = "0.03"
		o.lines[0].RefundedNet, o.lines[0].RefundedTax, o.lines[0].RefundedQty = line.Net, line.Tax, 1
	}
}

func TestRefundReusesOnlyUnspentTaxRates(t *testing.T) {
	s := newShop(t)
	id, line := s.shippedOrder()
	s.paid(id)
	s.exec(`UPDATE commerce.order_lines SET total_net=0.04,total_tax=0.02,
		taxes_by_rate='[{"rate_id":8,"total":"0.01"},{"rate_id":7,"total":"0.01"}]' WHERE id=$1`, line)
	ctx := t.Context()
	for i, rate := range []int64{7, 8} {
		in := RefundInput{Amount: "0.03", Items: []RefundLine{{line, 1}}, IdempotencyKey: []string{"partial-unit-first", "partial-unit-second"}[i]}
		o, err := load(ctx, sqlc.New(s.db), s.actor.StoreID, id)
		if err != nil {
			t.Fatal(err)
		}
		request, err := o.ledgerRequest(s.actor, in, nil)
		if err != nil || len(request.Lines) != 1 || request.Lines[0].NetMinor != 2 || request.Lines[0].TaxMinor[rate] != 1 {
			t.Fatalf("prepared refund %d: %+v %v", i, request, err)
		}
		if _, err = s.svc.Refund(ctx, s.actor, id, in); err != nil {
			t.Fatal(err)
		}
		if n := s.count(`SELECT count(*) FROM commerce.order_refund_allocations WHERE line_id=$1 AND quantity=1
			AND net=0.02 AND tax=0.01 AND (taxes_by_rate->>$2::bigint::text)::numeric=0.01`, line, rate); n != 1 {
			t.Fatalf("refund %d did not match prepared rate %d", i, rate)
		}
	}
}

func TestRefundPreservesUnattributedShippingTax(t *testing.T) {
	o := record{AdminOrdersByIDRow: sqlc.AdminOrdersByIDRow{FundsState: "captured", Currency: "EUR", PriceDecimals: 2, TotalAmount: "5.94"},
		shipping: []sqlc.AdminOrderShippingLinesRow{{ID: 1, Amount: "4.99", Tax: "0.95", TaxesByRate: []byte("{}")}}}
	request, err := o.ledgerRequest(audit.Actor{}, RefundInput{Amount: "5.94", RefundShipping: true}, nil)
	if err != nil || len(request.Shipping) != 1 || request.Shipping[0].NetMinor != 499 || request.Shipping[0].TaxMinor[0] != 95 {
		t.Fatalf("aggregate shipping tax was lost: %+v %v", request, err)
	}
}

func TestRefundRoundsEachOriginalComponentAtOrderPrecision(t *testing.T) {
	o := record{AdminOrdersByIDRow: sqlc.AdminOrdersByIDRow{FundsState: "paid", Currency: "USD", PriceDecimals: 2, TotalAmount: "4.40"},
		lines: []sqlc.AdminOrderLinesRow{
			{ID: 83, Quantity: 1, TotalNet: "1.99", TotalTax: "0.3781", TaxesByRate: []byte(`[{"rate_id":9,"total":"0.3781"}]`)},
			{ID: 84, Quantity: 1, TotalNet: "0.995", TotalTax: "0.0049", TaxesByRate: []byte(`[{"rate_id":9,"total":"0.0049"}]`)},
		}, shipping: []sqlc.AdminOrderShippingLinesRow{{ID: 85, Amount: "1.005", Tax: "0.015", TaxesByRate: []byte(`{"9":"0.015"}`)}}}
	in := RefundInput{Amount: "4.40", Items: []RefundLine{{83, 1}, {84, 1}}, RefundShipping: true}
	a, err := o.allocate(in)
	if err != nil || len(a.lines) != 2 || len(a.shipping) != 1 || roundMinor(a.tax, 2) != 40 ||
		a.lines[0].Net != "1.990000" || a.lines[0].Tax != "0.380000" || a.lines[1].Net != "1.000000" || a.lines[1].Tax != "0.000000" ||
		a.shipping[0].Net != "1.010000" || a.shipping[0].Tax != "0.020000" {
		t.Fatalf("manual refund: %+v %v", a, err)
	}
	o.ProviderReference = "payment"
	request, err := o.ledgerRequest(audit.Actor{}, in, nil)
	if err != nil || len(request.Lines) != 2 || len(request.Shipping) != 1 || request.AmountMinor != 440 ||
		request.Lines[0].NetMinor != 199 || request.Lines[0].TaxMinor[9] != 38 || request.Lines[1].NetMinor != 100 || len(request.Lines[1].TaxMinor) != 0 ||
		request.Shipping[0].NetMinor != 101 || request.Shipping[0].TaxMinor[9] != 2 {
		t.Fatalf("ledger refund: %+v %v", request, err)
	}
}

// Individually rounded rates can add up to a cent more or less than the
// rounded high-precision tax total. The actual capture decides both cases.
func TestLedgerRefundUsesCapturedRates(t *testing.T) {
	s := newShop(t)
	id, line := s.shippedOrder()
	var ship int64
	s.scan("SELECT id FROM commerce.order_shipping_lines WHERE order_id=$1", []any{id}, &ship)
	checkout := uuid.New()
	s.exec(`UPDATE commerce.orders SET funds_state='captured',order_state='processing',payment_method='card',provider_reference='pay_rates',
 checkout_id=$2,paid_at=now(),total_amount=2.52,tax_total=0.42 WHERE id=$1`, id, checkout)
	s.exec(`UPDATE commerce.order_lines SET total_net=1.06,total_tax=0.212,
 taxes_by_rate='[{"rate_id":7,"total":"0.106"},{"rate_id":8,"total":"0.106"}]' WHERE id=$1`, line)
	s.exec(`UPDATE commerce.order_shipping_lines SET amount=1.04,tax=0.208,taxes_by_rate='{"7":"0.104","8":"0.104"}' WHERE id=$1`, ship)
	s.exec(`INSERT INTO commerce.payment_captures(id,source,checkout_id,quote_revision,attempt_id,provider,mode,merchant,connection_generation,
 payment_reference,currency,captured_minor,woo_order_id,order_version,currency_scale,original_lines)
 VALUES(gen_random_uuid(),'native',$1,1,1,'test','test','account',1,'pay_rates','EUR',252,$2,1,2,
 jsonb_build_object($3::bigint::text,'{"quantity":2,"net":106,"taxes":{"7":11,"8":11}}'::jsonb,
 'shipping:'||$4::bigint::text,'{"quantity":0,"net":104,"taxes":{"7":10,"8":10}}'::jsonb))`, checkout.String(), id, line, ship)
	l := &ledger{t: t, shop: s}
	svc := New(Deps{DB: s.db, Audit: s.audit, Ledger: l})
	check := func(in RefundInput) LedgerRefund {
		t.Helper()
		in.IdempotencyKey = uuid.NewString()
		in.RefundPayment = true
		if _, err := svc.Refund(t.Context(), s.actor, id, in); err != nil {
			t.Fatal(err)
		}
		return l.calls[len(l.calls)-1]
	}
	full := check(RefundInput{Amount: "2.52", Items: []RefundLine{{line, 2}}, RefundShipping: true})
	if len(full.Lines) != 1 || full.Lines[0].NetMinor != 106 || full.Lines[0].TaxMinor[7] != 11 || full.Lines[0].TaxMinor[8] != 11 ||
		len(full.Shipping) != 1 || full.Shipping[0].NetMinor != 104 || full.Shipping[0].TaxMinor[7] != 10 || full.Shipping[0].TaxMinor[8] != 10 {
		t.Fatalf("full captured refund: %+v", full)
	}
	first := check(RefundInput{Amount: "0.64", Items: []RefundLine{{line, 1}}})
	if len(first.Lines) != 1 || first.Lines[0].NetMinor != 53 || first.Lines[0].TaxMinor[7] != 6 || first.Lines[0].TaxMinor[8] != 5 {
		t.Fatalf("first unit: %+v", first)
	}
	s.exec(`WITH r AS (INSERT INTO commerce.order_refunds(order_id,ledger_refund_id,kind,amount,tax_amount)
 VALUES($1,$2,'provider',0.64,0.11) RETURNING id)
 INSERT INTO commerce.order_refund_allocations(order_id,refund_id,line_id,quantity,net,tax,taxes_by_rate)
 SELECT $1,id,$3,1,0.53,0.11,'{"7":0.06,"8":0.05}' FROM r`, id, first.Command, line)
	s.exec("UPDATE commerce.orders SET refunded_total=0.64, funds_state='partially_refunded', version=version+1 WHERE id=$1", id)
	last := check(RefundInput{Amount: "0.64", Items: []RefundLine{{line, 1}}})
	if len(last.Lines) != 1 || last.Lines[0].NetMinor != 53 || last.Lines[0].TaxMinor[7] != 5 || last.Lines[0].TaxMinor[8] != 6 {
		t.Fatalf("remaining unit: %+v", last)
	}
}

func TestRefundCaptureOwnsRemainingComponents(t *testing.T) {
	capture := refundCapture{"9": {Net: 106, Taxes: map[int64]int64{7: 11, 8: 11}}}
	// Neither the order's unrounded tax nor a drifted net can replace
	// captured money. Applying the same projection twice must be pure.
	original := refundMoney{"1.05", "0.212", nil}
	posted := refundMoney{"0.53", "0.11", []byte(`{"7":"0.06","8":"0.05"}`)}
	for range 2 {
		b, err := capture.remaining(9, false, 2, original, posted)
		if err != nil || b.Net != 53 || b.Taxes[7] != 5 || b.Taxes[8] != 6 {
			t.Fatalf("capture remainder: %+v %v", b, err)
		}
	}
	if _, err := capture.remaining(9, true, 2, original, posted); err == nil {
		t.Fatal("product capture used for shipping")
	}
	posted.rates = []byte(`{"10":"0.11"}`)
	if _, err := capture.remaining(9, false, 2, original, posted); err == nil {
		t.Fatal("refund spent tax from another rate")
	}
}

func TestOrderDetailIncludesFrozenCurrencyScale(t *testing.T) {
	s := newShop(t)
	for _, scale := range []int{0, 3} {
		var id int64
		s.scan(`INSERT INTO commerce.orders(number,source,order_state,funds_state,currency,price_decimals,total_amount) VALUES($1,'checkout','completed','paid','EUR',$2,10) RETURNING id`, []any{uuid.NewString(), scale}, &id)
		raw, err := json.Marshal(s.order(id))
		if err != nil {
			t.Fatal(err)
		}
		var view struct {
			Scale *int `json:"currency_scale"`
		}
		if err = json.Unmarshal(raw, &view); err != nil || view.Scale == nil || *view.Scale != scale {
			t.Fatalf("missing or wrong order currency scale, want %d: %v", scale, err)
		}
	}
}
