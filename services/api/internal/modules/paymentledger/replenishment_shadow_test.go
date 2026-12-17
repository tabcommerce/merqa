package paymentledger

import (
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/json"
	"testing"
	"time"

	"github.com/google/uuid"
	"tabcommerce.io/domain/payments"
	"tabcommerce.io/platform/pgtest"
)

// A disposable schema experiment, separate from checkout_attempts. A signature
// authenticates a projection but does not settle a race with cancellation.
// Model the final admission as a conditional write on the same row.
func TestShadowAdmissionFence(t *testing.T) {
	ctx := t.Context()
	db := pgtest.IsolatedPool(t)
	_, err := db.Exec(ctx, `CREATE TABLE shadow_cycles (
 contract uuid NOT NULL, cycle int NOT NULL, order_id bigint UNIQUE NOT NULL,
 facts jsonb NOT NULL, stopped boolean NOT NULL DEFAULT false, admitted_at timestamptz,
 PRIMARY KEY (contract, cycle))`)
	if err != nil {
		t.Fatal(err)
	}
	var now time.Time
	if err := db.QueryRow(ctx, "SELECT clock_timestamp()").Scan(&now); err != nil {
		t.Fatal(err)
	}
	pub, priv, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	for i, name := range []string{"cancel first", "admit first", "two workers", "rotated binding", "race"} {
		t.Run(name, func(t *testing.T) {
			ticket := payments.ShadowTicket{Store: pgtest.Store(t, db), Contract: uuid.New(), Cycle: 2, Version: 1, Authorization: 1, MerchantGeneration: 1, Order: int64(i + 1), Inventory: uuid.New(), Quote: sha256.Sum256([]byte("synthetic quote")), Expires: now.Add(time.Hour).Unix()}
			signed, err := ticket.Sign(priv)
			if err != nil {
				t.Fatal(err)
			}
			facts, err := json.Marshal(ticket)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := db.Exec(ctx, "INSERT INTO shadow_cycles(contract,cycle,order_id,facts) VALUES($1,$2,$3,$4)", ticket.Contract, ticket.Cycle, ticket.Order, facts); err != nil {
				t.Fatal(err)
			}
			admit := func() bool {
				if !signed.Matches(pub, ticket, now) {
					t.Error("invalid signature")
					return false
				}
				result, err := db.Exec(ctx, `UPDATE shadow_cycles SET admitted_at=clock_timestamp()
 WHERE contract=$1 AND cycle=$2 AND order_id=$3 AND facts=$4 AND NOT stopped
 AND admitted_at IS NULL AND clock_timestamp()<to_timestamp($5)`, ticket.Contract, ticket.Cycle, ticket.Order, facts, ticket.Expires)
				if err != nil {
					t.Error(err)
				}
				return result.RowsAffected() == 1
			}
			cancel := func() bool {
				var inFlight bool
				if err := db.QueryRow(ctx, "UPDATE shadow_cycles SET stopped=true WHERE contract=$1 RETURNING admitted_at IS NOT NULL", ticket.Contract).Scan(&inFlight); err != nil {
					t.Error(err)
				}
				return inFlight
			}
			switch name {
			case "cancel first":
				if cancel() || admit() {
					t.Fatal("cancelled cycle admitted")
				}
			case "admit first":
				if !admit() || !cancel() {
					t.Fatal("in-flight payment lost")
				}
			case "two workers":
				done := make(chan bool, 2)
				for range 2 {
					go func() { done <- admit() }()
				}
				if <-done == <-done {
					t.Fatal("expected exactly one admission")
				}
			case "rotated binding":
				if _, err := db.Exec(ctx, `UPDATE shadow_cycles SET facts=jsonb_set(facts,'{Authorization}','2') WHERE contract=$1`, ticket.Contract); err != nil {
					t.Fatal(err)
				}
				if admit() {
					t.Fatal("old authorization admitted")
				}
			case "race":
				done := make(chan bool, 1)
				go func() { done <- admit() }()
				if cancel() != <-done {
					t.Fatal("cancellation and admission disagree")
				}
			}
			if admit() {
				t.Fatal("replayed admission")
			}
		})
	}
}
