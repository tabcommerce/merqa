package inventoryops

import (
	"errors"
	"maps"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

// A refused command leaves no balance, no opened location and no command row behind.
func TestRefusedStockCommandWritesNothing(t *testing.T) {
	f := newNativeStock(t)
	ctx := t.Context()
	tee := f.product("Tee", "TEE-2", 5)
	f.location(1)
	f.exec(`INSERT INTO commerce.stock_locations(location_id,rank,active) VALUES (3,3,false)`)
	seen, err := f.Observe(ctx, f.store, tee)
	if err != nil {
		t.Fatal(err)
	}
	command := func(location, delta int64, allocate bool) NamedCommand {
		return NamedCommand{ID: uuid.New(), Version: seen.Version, Owner: tee, Location: location, Expected: seen.Quantity, Delta: delta, Allocate: allocate}
	}
	stale := command(1, 1, false)
	stale.Version = uuid.New()
	stranger := command(1, 1, false)
	stranger.Owner = tee + 1000
	for _, c := range []struct {
		name string
		cmd  NamedCommand
		want error
	}{
		{"another owner version", stale, errChanged},
		{"an owner that tracks no stock", stranger, pgx.ErrNoRows},
		{"no units", command(1, 0, false), errChanged},
		{"more than Unassigned has", command(1, 6, true), errShort},
		{"more than the location has", command(1, -1, true), errShort},
		{"a count below zero", command(1, -1, false), errShort},
		{"no such location", command(9, 1, false), errLocation},
		{"an inactive location", command(3, 1, false), errLocation},
		{"Unassigned as the named location", command(0, 1, false), errChanged},
	} {
		if err := f.Execute(ctx, f.store, c.cmd); !errors.Is(err, c.want) {
			t.Fatalf("%s: %v", c.name, err)
		}
	}
	if got := f.sellable(tee); !maps.Equal(got, map[int64]int64{0: 5}) {
		t.Fatalf("a refused command wrote %v", got)
	}
	if n := f.count(`SELECT count(*) FROM commerce.stock_commands WHERE true`); n != 0 {
		t.Fatalf("%d refused commands recorded", n)
	}
	// The first stock at a location opens its balance; moving it back empties it.
	in := command(1, 5, true)
	if err := f.Execute(ctx, f.store, in); err != nil {
		t.Fatal(err)
	}
	if seen, err = f.Observe(ctx, f.store, tee); err != nil || seen.Version == in.Version || seen.Quantity != 5 {
		t.Fatalf("after the allocation: %+v, %v", seen, err)
	}
	if err := f.Execute(ctx, f.store, command(1, -5, true)); err != nil {
		t.Fatal(err)
	}
	if got := f.sellable(tee); !maps.Equal(got, map[int64]int64{0: 5, 1: 0}) {
		t.Fatalf("moved back: %v", got)
	}
}

// Units open orders hold at a location stay there: a count or a move may not take them.
func TestStockCommandKeepsHeldUnits(t *testing.T) {
	f := newNativeStock(t)
	ctx := t.Context()
	tee := f.product("Tee", "TEE-3", 2)
	f.location(1)
	f.exec(`INSERT INTO commerce.stock_balances(owner_id,location_id,quantity) VALUES($1,1,8)`, tee)
	f.exec(`INSERT INTO commerce.stock_holds(owner_id,location_id,quantity,expires_at)
		VALUES($1,1,5,now()+interval '10 minutes'), ($1,1,8,now()-interval '1 minute')`, tee)
	seen, err := f.Observe(ctx, f.store, tee)
	if err != nil {
		t.Fatal(err)
	}
	for _, allocate := range []bool{false, true} {
		if err := f.Execute(ctx, f.store, NamedCommand{ID: uuid.New(), Version: seen.Version, Owner: tee, Location: 1, Expected: 10, Delta: -4, Allocate: allocate}); !errors.Is(err, errHeld) {
			t.Fatalf("took held units (allocation %v): %v", allocate, err)
		}
	}
	if err := f.Execute(ctx, f.store, NamedCommand{ID: uuid.New(), Version: seen.Version, Owner: tee, Location: 1, Expected: 10, Delta: -3}); err != nil {
		t.Fatal(err)
	}
	if got := f.sellable(tee); !maps.Equal(got, map[int64]int64{0: 2, 1: 5}) {
		t.Fatalf("balances %v", got)
	}
}

// The trigger on stock balances keeps the units a checkout attempt of the payment ledger holds at a
// location. It finds the attempt's balances by the hash of its site, here the native origin's.
func TestStockCommandKeepsCheckoutAttemptHold(t *testing.T) {
	f := newNativeStock(t)
	ctx := t.Context()
	tee := f.product("Tee", "TEE-4", 7)
	f.location(1)
	f.exec(`INSERT INTO commerce.stock_balances(owner_id,location_id,quantity) VALUES($1,1,8)`, tee)
	f.exec(`INSERT INTO commerce.checkout_attempts(checkout_id,attempt_id,quote_revision,source,generation,woo_site,woo_signer,frozen_quote,inventory_identity,cart_change_id,abandon_at,provider,mode,merchant,connection_generation,location_phase)
		VALUES('held-count',1,1,'test',1,'native:'||$1::uuid::text,sha256('signer'),'{}',
		jsonb_build_object('Shipments',jsonb_build_array(jsonb_build_object('LocationID',1,'Lines',jsonb_build_array(jsonb_build_object('OwnerID',$2::bigint,'Quantity',7))))),
		gen_random_uuid(),now(),'test','test','merchant',1,'held')`, f.store, tee)
	seen, err := f.Observe(ctx, f.store, tee)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.Execute(ctx, f.store, NamedCommand{ID: uuid.New(), Version: seen.Version, Owner: tee, Location: 1, Expected: 15, Delta: -2}); !errors.Is(err, errHeld) {
		t.Fatalf("count took units of a checkout attempt: %v", err)
	}
	if got := f.sellable(tee); !maps.Equal(got, map[int64]int64{0: 7, 1: 8}) {
		t.Fatalf("balances %v", got)
	}
}
