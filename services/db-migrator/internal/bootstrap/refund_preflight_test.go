package bootstrap

import (
	"fmt"
	"os"
	"strings"
	"testing"
)

func TestRefundAuditSQL(t *testing.T) {
	data, err := os.ReadFile("../../../../db/commerce-audit.sql")
	if err != nil {
		t.Fatal(err)
	}
	for tag, fragment := range map[string]string{"legacy": legacyRefunds, "current": currentRefunds, "checks": refundChecks} {
		marker := "$" + tag + "$"
		if !strings.Contains(string(data), marker+fragment+marker) {
			t.Fatalf("standalone audit and migrator differ in %s", tag)
		}
	}
}

func TestRefundReconciliation(t *testing.T) {
	db, dir, _ := upgradeDB(t)
	audit, err := os.ReadFile("../../../../db/commerce-audit.sql")
	if err != nil {
		t.Fatal(err)
	}
	for _, version := range []int{59, 71, 75, 76, 83, 84, 85} {
		t.Setenv("MIGRATIONS_DIR", through(t, dir, version))
		up(t)
		for _, sample := range []struct {
			name                       string
			quantity                   int
			net, tax, shipping, amount string
			bad                        bool
		}{
			{"original audit example", 2, "10", "0", "0", "5", true},
			{"quantity alone", 2, "5", "0", "0", "5", true},
			{"amount alone", 1, "10", "0", "0", "5", true},
			{"product net cap", 1, "11", "0", "0", "11", true},
			{"product tax cap", 1, "5", "2", "0", "7", true},
			{"shipping cap", 0, "0", "0", "6", "6", true},
			{"shipping and product share header", 1, "5", "1", "5", "10", true},
			{"goodwill not assigned to units", 1, "5", "1", "5", "14", false},
			{"zero price quantity", 1, "0", "0", "0", "0", false},
			{"ambiguous partial tax", 1, "5", "0.5", "0", "5.5", true},
		} {
			t.Run(fmt.Sprintf("%d/%s", version, sample.name), func(t *testing.T) {
				tx, err := db.Begin(t.Context())
				if err != nil {
					t.Fatal(err)
				}
				defer tx.Rollback(t.Context())
				sql := fmt.Sprintf(`INSERT INTO commerce.orders(id,currency,price_decimals,total_amount,refunded_total)
VALUES(1,'EUR',2,16,%[1]s);
INSERT INTO commerce.order_lines(id,order_id,quantity,total_net,total_tax,taxes_by_rate)
VALUES(20,1,1,10,1,'[{"rate_id":4,"total":"0.20"},{"rate_id":5,"total":"0.80"}]');
INSERT INTO commerce.order_shipping_lines(id,order_id,amount,tax) VALUES(20,1,5,0);`, sample.amount)
				if version < 76 {
					sql += fmt.Sprintf(`
UPDATE commerce.order_lines SET refunded_qty=%[1]d,refunded_net=%[2]s,refunded_tax=%[3]s;
UPDATE commerce.order_shipping_lines SET refunded_total=%[4]s;
INSERT INTO commerce.order_refunds(id,order_id,lines,shipping_lines,amount,tax_amount)
VALUES(10,1,'[{"line_id":20,"quantity":%[1]d,"net":"%[2]s","tax":"%[3]s"}]',
 '[{"line_id":20,"net":"%[4]s","tax":"0"}]',%[5]s,%[3]s);`, sample.quantity, sample.net, sample.tax, sample.shipping, sample.amount)
				} else {
					sql += fmt.Sprintf(`
INSERT INTO commerce.order_refunds(id,order_id,amount,tax_amount) VALUES(10,1,%[5]s,%[3]s);
INSERT INTO commerce.order_refund_allocations(order_id,refund_id,line_id,shipping_id,quantity,net,tax)
VALUES(1,10,20,NULL,%[1]d,%[2]s,%[3]s),(1,10,NULL,20,0,%[4]s,0);`, sample.quantity, sample.net, sample.tax, sample.shipping, sample.amount)
				}
				if _, err := tx.Exec(t.Context(), sql); err != nil {
					t.Fatal(err)
				}
				var invalid int
				if err := tx.QueryRow(t.Context(), refundPreflight(version)).Scan(&invalid); err != nil {
					t.Fatal(err)
				}
				var report struct {
					Recognized bool
					Review     struct {
						Refunds int `json:"refund_mismatches"`
					}
				}
				if err := tx.QueryRow(t.Context(), string(audit)).Scan(&report); err != nil {
					t.Fatal(err)
				}
				if got := report.Review.Refunds; !report.Recognized || invalid != got || got > 1 || (got != 0) != sample.bad {
					t.Errorf("bad orders = %d, preflight = %d, recognized = %v, want invalid = %t", got, invalid, report.Recognized, sample.bad)
				}
			})
		}
	}
}

// A capture can sum differently rounded taxes. Never substitute the raw
// merchandise tax when the provider recorded the actual cents by rate.
func TestRefundReconciliationCapture(t *testing.T) {
	db, dir, _ := upgradeDB(t)
	t.Setenv("MIGRATIONS_DIR", through(t, dir, 59))
	up(t)
	run(t, db, `
INSERT INTO commerce.orders(id,checkout_id,provider_reference,currency,price_decimals,total_amount,refunded_total)
VALUES(1,'734fb620-42b0-42e9-8ceb-13138ec1cc24','paid','USD',2,2.28,2.28);
INSERT INTO commerce.order_lines(id,order_id,quantity,total_net,total_tax) VALUES(20,1,1,1.06,0.212);
INSERT INTO commerce.order_shipping_lines(id,order_id,amount,tax,refunded_total) VALUES(20,1,1,0,1);
INSERT INTO commerce.payment_captures(id,source,checkout_id,quote_revision,attempt_id,provider,mode,merchant,
 connection_generation,payment_reference,currency,captured_minor,woo_order_id,order_version,currency_scale,original_lines)
VALUES(gen_random_uuid(),'native','734fb620-42b0-42e9-8ceb-13138ec1cc24',1,1,'test','test','store',1,'paid','USD',228,1,1,2,
 '{"20":{"quantity":1,"net":106,"taxes":{"1":11,"2":11}},"-20":{"quantity":0,"net":100,"taxes":{}}}');
INSERT INTO commerce.payment_refunds(receipt_id,command_id,actor_id,intent_digest,amount_minor,prior_refunded,
 lines,kind,state,refund_reference,woo_refund_id)
SELECT id,gen_random_uuid(),gen_random_uuid(),sha256('intent'),228,0,original_lines,'online','projected','refunded',10
FROM commerce.payment_captures;
INSERT INTO commerce.order_refunds(id,order_id,ledger_refund_id,amount,lines)
SELECT 10,1,command_id,2.28,lines FROM commerce.payment_refunds;`)
	for _, v := range []int{59, 76, 85} {
		if v != 59 {
			t.Setenv("MIGRATIONS_DIR", through(t, dir, v))
			up(t)
		}
		commerceAudit(t, db, true)
		holds(t, db, "captured net and rate cents", `SELECT count=0 FROM (`+refundPreflight(v)+`) x(count)`)
		run(t, db, `UPDATE commerce.payment_captures SET original_lines=jsonb_set(original_lines,'{20,net}','105')`)
		holds(t, db, "one extra cent on the product", `SELECT count=1 FROM (`+refundPreflight(v)+`) x(count)`)
		run(t, db, `UPDATE commerce.payment_captures SET original_lines=jsonb_set(original_lines,'{20,net}','106')`)
	}
}

func TestRefundReconciliationCumulativeAndUnallocated(t *testing.T) {
	db, _, _ := upgradeDB(t)
	up(t)
	run(t, db, `
INSERT INTO commerce.orders(id,currency,price_decimals,total_amount,refunded_total) VALUES(1,'EUR',2,45,25);
INSERT INTO commerce.order_lines(id,order_id,quantity,total_net,total_tax) VALUES(20,1,2,20,0),(21,1,1,25,0);
INSERT INTO commerce.order_refunds(id,order_id,amount) VALUES(1,1,10),(2,1,10),(3,1,5);
INSERT INTO commerce.order_refund_allocations(order_id,refund_id,line_id,quantity,net,tax)
VALUES(1,1,20,1,10,0),(1,2,20,1,10,0);`)
	commerceAudit(t, db, true)
	for _, tc := range []struct {
		name          string
		quantity, net int
	}{{"quantity", 1, 0}, {"net", 0, 1}} {
		t.Run(tc.name, func(t *testing.T) {
			tx, err := db.Begin(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			defer tx.Rollback(t.Context())
			_, err = tx.Exec(t.Context(), `INSERT INTO commerce.order_refund_allocations(order_id,refund_id,line_id,quantity,net,tax)
VALUES(1,3,20,$1,$2,0)`, tc.quantity, tc.net)
			if err != nil {
				t.Fatal(err)
			}
			var count int
			if err = tx.QueryRow(t.Context(), refundPreflight(85)).Scan(&count); err != nil || count != 1 {
				t.Fatalf("invalid orders=%d, err=%v", count, err)
			}
		})
	}
}
