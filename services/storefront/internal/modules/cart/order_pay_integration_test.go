package cart

import (
	"testing"

	"tabcommerce.io/storefront/internal/modules/markets"
	"tabcommerce.io/storefront/internal/storeapi"
)

func TestManualOrderCardPayment(t *testing.T) {
	for _, digital := range []bool{false, true} {
		name := "pre-deducted stock"
		if digital {
			name = "digital only"
		}
		t.Run(name, func(t *testing.T) {
			ctx := t.Context()
			gateway := &shopperProvider{amount: 1000}
			s, svc, product, _, selectGrant := cardShop(t, gateway)
			selectGrant()
			v := s.visit("")
			v.Customer = "ada"
			v.Shopper = storeapi.Shopper{IP: "198.51.100.21"}
			const key = "manual-order-46"
			s.Exec(`INSERT INTO commerce.orders(id,source,order_key,customer_id,currency,price_decimals,order_state,funds_state,payment_method,stock_state,billing_address,total_amount,subtotal_amount)
    VALUES(46,'admin',$1,$2,'USD',2,'pending','unpaid','',$3,'{"email":"ada@example.test","country":"US","postcode":"94105"}',10,10)`, key, s.customer, map[bool]string{false: "reduced", true: "none"}[digital])
			s.Exec(`INSERT INTO commerce.order_lines(id,order_id,title,product_id,quantity,virtual,total_net,deducted_qty)
     VALUES(46,46,'Guide',$1,1,$2,10,CASE WHEN $2 THEN 0 ELSE 1 END)`, product, digital)
			if digital {
				s.Exec(`INSERT INTO commerce.digital_files(id,name,bytes,digest) VALUES(gen_random_uuid(),'guide.pdf',9,repeat('0',64));
     INSERT INTO commerce.download_grants(line_id,file_id) SELECT 46,id FROM commerce.digital_files`)
				s.Exec(`INSERT INTO commerce.digital_product_offers(product_id,acknowledgement) VALUES($1,'Accept delivery')`, product)
			} else {
				s.Exec(`UPDATE commerce.stock_balances SET quantity=4 WHERE owner_id=$1`, product)
				s.Exec(`INSERT INTO commerce.order_fulfillment_plans(order_id,position,line_id,owner_id,location_id,quantity,backorder)
     SELECT 46,1,46,owner_id,location_id,1,false FROM commerce.stock_balances WHERE owner_id=$1`, product)
			}
			page, err := svc.OrderPay(ctx, s.ID, Customer{ID: s.customer}, markets.Selection{}, 0, key, "")
			if err != nil || page.State != "pay" || page.AmountDue != 1000 || len(page.PaymentMethods) == 0 || page.PaymentMethods[0].ID != "merqa_stripe" {
				t.Fatalf("no card: %+v %v", page, err)
			}
			data := card(1000, "pm_test").PaymentData
			if _, _, err := svc.PayOrder(ctx, v, 0, key, "", "merqa_stripe", append(data, storeapi.KeyValue{Key: "amount_due", Value: "1"})); err == nil {
				t.Fatal("accepted stale amount")
			}
			data = append(data, storeapi.KeyValue{Key: "amount_due", Value: "1000"})
			if digital {
				for _, m := range page.PaymentMethods {
					if m.ID == "cod" {
						t.Fatal("cash on delivery offered")
					}
				}
				if _, _, err := svc.PayOrder(ctx, v, 0, key, "", "cod", data); err == nil {
					t.Fatal("accepted cash on delivery")
				}
				if _, _, err := svc.PayOrder(ctx, v, 0, key, "", "merqa_stripe", data); refused(err) != "acknowledgement_required" {
					t.Fatalf("missing consent: %v", err)
				}
				if len(page.Acknowledgements) != 1 || page.Acknowledgements[0].Proof == "" {
					t.Fatalf("missing delivery notice: %+v", page.Acknowledgements)
				}
				data = append(data, storeapi.KeyValue{Key: "digital_delivery", Value: page.Acknowledgements[0].Proof})
			}
			out, _, err := svc.PayOrder(ctx, v, 0, key, "", "merqa_stripe", data)
			if err != nil || out.Payment.Status != "success" || out.Order.Number != "46" {
				t.Fatalf("pay: %+v %v", out, err)
			}
			if resumed, err := svc.FinancialResume(ctx, v, key); err != nil || resumed.Payment.Status != "success" {
				t.Fatalf("resume without cart: %+v %v", resumed, err)
			}
			if _, err := svc.FinancialResume(ctx, s.visit(""), key); refused(err) != "no_payment" {
				t.Fatalf("nonowner resume: %v", err)
			}
			if _, _, err = svc.PayOrder(ctx, v, 0, key, "", "merqa_stripe", data); err == nil || gateway.creates != 1 || gateway.confirms != 1 {
				t.Fatal("order was charged twice")
			}
			if s.Count(`SELECT count(*) FROM commerce.orders WHERE id=46 AND funds_state='paid' AND paid_at IS NOT NULL`) != 1 || s.Count(`SELECT count(*) FROM commerce.orders`) != 1 {
				t.Fatal("did not settle original order")
			}
			if !digital && s.Count(`SELECT sum(quantity) FROM commerce.stock_balances WHERE owner_id=$1`, product) != 4 {
				t.Fatal("stock deducted twice")
			}
		})
	}
}

func TestDeclinedManualOrderKeepsItsStockForRetry(t *testing.T) {
	ctx := t.Context()
	gateway := &decliningProvider{methods: map[string]string{}}
	s, svc, product, _, selectGrant := cardShop(t, gateway)
	selectGrant()
	v := s.visit("")
	v.Customer = "ada"
	v.Shopper = storeapi.Shopper{IP: "198.51.100.21"}
	const key = "company-on-receipt"
	s.Exec(`INSERT INTO commerce.orders(id,source,order_key,customer_id,currency,price_decimals,order_state,funds_state,payment_method,stock_state,billing_address,total_amount,subtotal_amount,business_purchase)
 VALUES(45,'admin',$1,$2,'USD',2,'pending','unpaid','','reduced','{"email":"ada@example.test","country":"US","postcode":"94105"}',10,10,'{"location_id":"91","terms":0,"review":false}')`, key, s.customer)
	s.Exec(`INSERT INTO commerce.order_lines(id,order_id,title,product_id,owner_id,quantity,virtual,total_net,deducted_qty)
 VALUES(45,45,'Tee',$1,$1,1,false,10,1)`, product)
	s.Exec(`UPDATE commerce.stock_balances SET quantity=4 WHERE owner_id=$1`, product)
	s.Exec(`INSERT INTO commerce.order_fulfillment_plans(order_id,position,line_id,owner_id,location_id,quantity,backorder)
 SELECT 45,1,45,owner_id,location_id,1,false FROM commerce.stock_balances WHERE owner_id=$1`, product)
	data := func(method string) []storeapi.KeyValue {
		return append(card(1000, method).PaymentData, storeapi.KeyValue{Key: "amount_due", Value: "1000"})
	}
	for range 2 {
		if _, _, err := svc.PayOrder(ctx, v, 0, key, "", "merqa_stripe", data("pm_declined")); refused(err) != "payment_failed" {
			t.Fatalf("decline: %v", err)
		}
	}
	if gateway.creates != 1 || s.Count(`SELECT count(*) FROM commerce.orders WHERE id=45 AND stock_state='reduced' AND order_state='failed' AND funds_state='unpaid'`) != 1 {
		t.Fatal("declined card changed order or allocated twice")
	}
	page, err := svc.OrderPay(ctx, s.ID, Customer{ID: s.customer}, markets.Selection{}, 0, key, "")
	if err != nil || page.State != "pay" || len(page.PaymentMethods) != 1 || page.PaymentMethods[0].ID != "merqa_stripe" {
		t.Fatalf("retry: %+v %v", page, err)
	}
	paid, _, err := svc.PayOrder(ctx, v, 0, key, "", "merqa_stripe", data("pm_retry"))
	if err != nil || paid.Payment.Status != "success" || gateway.creates != 2 || s.Count(`SELECT quantity FROM commerce.stock_balances WHERE owner_id=$1`, product) != 4 || s.Count(`SELECT count(*) FROM commerce.payment_captures WHERE woo_order_id=45`) != 1 {
		t.Fatalf("retry: %+v %v", paid, err)
	}
}
