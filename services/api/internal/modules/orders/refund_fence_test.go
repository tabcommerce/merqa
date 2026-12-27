package orders

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
)

func TestRefundClaimSerializesShipment(t *testing.T) {
	for _, state := range []string{"pending", "confirmed"} {
		t.Run(state, func(t *testing.T) {
			s := newShop(t)
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()
			w := capturedOrder(t, s, ManualLine{ProductID: s.shirt, Quantity: 2})
			id, receipt, line := w.id, w.capture, s.order(w.id).LineItems[0].ID
			const insert = `INSERT INTO commerce.payment_refunds(receipt_id,command_id,actor_id,intent_digest,amount_minor,prior_refunded,lines,kind,state,refund_reference)
    VALUES($1,gen_random_uuid(),gen_random_uuid(),sha256('intent'),4760,0,
     jsonb_build_object($2::bigint::text,jsonb_build_object('quantity',2,'net',4000,'taxes',jsonb_build_object('1',760))),
     'online',$3,'provider-refund')`
			// A writer that has read the order under lock must commit before a
			// refund can take those same units. No timing assumptions about the provider.
			order, err := s.db.Begin(ctx)
			if err != nil {
				t.Fatal(err)
			}
			defer order.Rollback(ctx)
			if _, err = order.Exec(ctx, "SELECT id FROM commerce.orders WHERE id=$1 FOR UPDATE", id); err != nil {
				t.Fatal(err)
			}
			waiting, err := s.db.Begin(ctx)
			if err != nil {
				t.Fatal(err)
			}
			defer waiting.Rollback(ctx)
			if _, err = waiting.Exec(ctx, "SET LOCAL lock_timeout='150ms'"); err != nil {
				t.Fatal(err)
			}
			_, err = waiting.Exec(ctx, insert, receipt, line, state)
			var blocked *pgconn.PgError
			if !errors.As(err, &blocked) || blocked.Code != "55P03" {
				t.Fatalf("refund bypassed order lock: %v", err)
			}
			if err = waiting.Rollback(ctx); err != nil {
				t.Fatal(err)
			}
			if err = order.Rollback(ctx); err != nil {
				t.Fatal(err)
			}

			// In the other direction, a waiting shipment has to read the claim
			// in a new snapshot once the ledger commits.
			tx, err := s.db.Begin(ctx)
			if err != nil {
				t.Fatal(err)
			}
			defer tx.Rollback(ctx)
			if _, err = tx.Exec(ctx, insert, receipt, line, state); err != nil {
				t.Fatal(err)
			}
			result := make(chan error, 1)
			go func() {
				_, e := s.svc.CreateShipment(ctx, s.actor, id, ShipmentInput{Items: []ShipmentItem{{LineItemID: line, Quantity: 1}}})
				result <- e
			}()
			for {
				var blocked bool
				if err = tx.QueryRow(ctx, `SELECT EXISTS(SELECT FROM pg_stat_activity a WHERE a.datname=current_database() AND pg_backend_pid()=ANY(pg_blocking_pids(a.pid)))`).Scan(&blocked); err != nil {
					t.Fatal(err)
				}
				if blocked {
					break
				}
				select {
				case e := <-result:
					t.Fatalf("shipment bypassed refund lock: %v", e)
				case <-time.After(10 * time.Millisecond):
				}
			}
			if err = tx.Commit(ctx); err != nil {
				t.Fatal(err)
			}
			refused(t, <-result, 422, "quantity_unavailable")
			preview, err := s.svc.PreviewShipments(ctx, s.actor.StoreID, []int64{id})
			if err != nil || preview.Rows[0].Eligible || len(preview.Rows[0].Items) != 0 || len(s.order(id).Shipments) != 0 {
				t.Fatalf("claimed units still offered: %+v %v", preview, err)
			}
			if state == "pending" {
				s.exec("UPDATE commerce.payment_refunds SET state='failed' WHERE receipt_id=$1", receipt)
				if s.order(id).LineItems[0].PendingQuantity != 2 {
					t.Fatal("failed claim did not release shipment capacity")
				}
			}
		})
	}
}
