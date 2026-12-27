package products

import (
	"context"
	"errors"
	"tabcommerce.io/api/internal/adminerr"
	"testing"

	"github.com/google/uuid"

	"tabcommerce.io/api/internal/modules/audit"
	platformdb "tabcommerce.io/platform/db"
	"tabcommerce.io/platform/pgtest"
)

type recordedAudit struct {
	writes   []audit.Write
	outcomes []error
}

func (a *recordedAudit) Record(_ context.Context, _ audit.Actor, w audit.Write, outcome error) {
	a.writes = append(a.writes, w)
	a.outcomes = append(a.outcomes, outcome)
}

func TestSetInventoryUpdatesOnlyUnassignedAndAuditsConflict(t *testing.T) {
	ctx := t.Context()
	db := pgtest.DB(t)
	store := pgtest.Store(t, db)
	var id, variant int64
	if err := db.QueryRow(ctx, `INSERT INTO commerce.products(title,slug,product_kind,status) VALUES ('Item','item','variable','active') RETURNING id`).Scan(&id); err != nil {
		t.Fatal(err)
	}
	if err := db.QueryRow(ctx, `INSERT INTO commerce.product_variants(product_id,manage_stock) VALUES ($1,true) RETURNING id`, id).Scan(&variant); err != nil {
		t.Fatal(err)
	}
	log := &recordedAudit{}
	svc := New(Deps{DB: db, Audit: log})
	actor := audit.Actor{StoreID: store}
	got, err := svc.SetInventory(ctx, actor, id, variant, 0, -2)
	if err != nil || got != (InventoryLevel{ProductID: variant, Quantity: -2, StockStatus: "outofstock"}) {
		t.Fatalf("adjust %+v: %v", got, err)
	}
	if _, err = svc.SetInventory(ctx, actor, id, variant, 0, 3); err == nil {
		t.Fatal("stale adjustment succeeded")
	}
	if _, err = svc.SetInventory(ctx, actor, id+100, variant, -2, 5); err == nil {
		t.Fatal("wrong parent succeeded")
	}
	var movements int
	if err = db.QueryRow(ctx, `SELECT count(*) FROM commerce.stock_movements WHERE owner_id=$1 AND location_id=0 AND before_balance=0 AND after_balance=-2 AND delta=-2 AND owner_total=-2`, variant).Scan(&movements); err != nil || movements != 1 {
		t.Fatalf("movements %d: %v", movements, err)
	}
	if len(log.writes) != 3 || log.outcomes[0] != nil || log.outcomes[1] == nil {
		t.Fatalf("audits: %+v", log)
	}
}

func TestNativeStockStateAndOpeningQuantity(t *testing.T) {
	s, a := catalogFixture(t)
	ctx := t.Context()
	name := "Mug"
	qty := 5
	p, err := s.Create(ctx, a, ProductInput{Name: &name, StockQuantity: &qty})
	if err != nil || p.StockQuantity == nil || *p.StockQuantity != qty {
		t.Fatal(p, err)
	}
	var located int64
	if err := s.deps.DB.QueryRow(ctx, `SELECT coalesce(sum(quantity),0)::bigint FROM commerce.stock_balances WHERE owner_id=$1 AND location_id>0`, p.ID).Scan(&located); err != nil || located != int64(qty) {
		t.Fatalf("located %d: %v", located, err)
	}
	if _, err = s.Update(ctx, a, p.ID, ProductInput{StockQuantity: &qty}); !errors.Is(err, ErrStockOnUpdate) {
		t.Fatal(err)
	}
	old := StockState{ManageStock: true, StockStatus: "instock", Quantity: &qty}
	next := StockState{StockStatus: "outofstock"}
	got, err := s.SetStockState(ctx, a, p.ID, 0, old, next)
	if err != nil || got != next {
		t.Fatal(got, err)
	}
	if _, err = s.SetStockState(ctx, a, p.ID, 0, old, next); err == nil {
		t.Fatal("stale full state accepted")
	}
	zero := 0
	next = StockState{ManageStock: true, StockStatus: "outofstock", Quantity: &zero}
	if _, err = s.SetStockState(ctx, a, p.ID, 0, got, next); err != nil {
		t.Fatal(err)
	}
}
func TestCreateVariantsAtomicallyAndReplayOriginalIntent(t *testing.T) {
	s, a := catalogFixture(t)
	ctx := t.Context()
	name := "Shirt"
	qty := 0
	opts := []ProductOptionInput{{Name: "Color", Values: []ProductOptionValueInput{{Name: "Red"}, {Name: "Blue"}}}}
	rows := []NewVariation{{SelectedOptions: []SelectedOptionInput{{Name: "Color", Value: "Red"}}, SKU: "red", RegularPrice: "12", SalePrice: "10", StockQuantity: &qty}}
	in := ProductInput{Name: &name, Options: &opts}
	key := uuid.NewString()
	p, e := s.CreateWithVariations(ctx, a, in, rows, key)
	if e != nil || len(p.VariationIDs) != 1 || p.Type != "variable" {
		t.Fatal(p, e)
	}
	replay, e := s.CreateWithVariations(ctx, a, in, rows, key)
	if e != nil || replay.ID != p.ID || replay.VariationIDs[0] != p.VariationIDs[0] {
		t.Fatal(replay, e)
	}
	variants, e := s.Variations(ctx, a.StoreID, p.ID)
	if e != nil || variants[0].SKU != "red" || variants[0].StockQuantity == nil || *variants[0].StockQuantity != 0 || variants[0].SalePrice != "10" {
		t.Fatal(variants, e)
	}
	n, e := s.GenerateVariations(ctx, a, p.ID, "12")
	if e != nil || n != 1 {
		t.Fatal(n, e)
	}
	n, e = s.GenerateVariations(ctx, a, p.ID, "12")
	if e != nil || n != 0 {
		t.Fatal(n, e)
	}
}

func TestDisableStockDuringActiveCheckout(t *testing.T) {
	s, actor := catalogFixture(t)
	ctx := t.Context()
	name, qty := "Reserved mug", 5
	p, err := s.Create(ctx, actor, ProductInput{Name: &name, StockQuantity: &qty})
	if err != nil {
		t.Fatal(err)
	}
	checkout := uuid.New()
	db := s.deps.DB
	if _, err = db.Exec(ctx, `INSERT INTO commerce.stock_locations(location_id,rank,active,fulfills_online) VALUES(99,99,true,true)`); err != nil {
		t.Fatal(err)
	}
	if _, err = db.Exec(ctx, `UPDATE commerce.stock_balances SET quantity=0 WHERE owner_id=$1`, p.ID); err != nil {
		t.Fatal(err)
	}
	if _, err = db.Exec(ctx, `INSERT INTO commerce.stock_balances(owner_id,location_id,quantity) VALUES($1,99,5)`, p.ID); err != nil {
		t.Fatal(err)
	}
	if _, err = db.Exec(ctx, `INSERT INTO commerce.orders(checkout_id,order_state,funds_state) VALUES($1,'pending','unpaid')`, checkout); err != nil {
		t.Fatal(err)
	}
	if _, err = db.Exec(ctx, `INSERT INTO commerce.checkout_attempts(checkout_id,attempt_id,quote_revision,source,generation,frozen_quote,inventory_identity,cart_change_id,abandon_at,provider,mode,merchant,connection_generation)
 SELECT $1,1,1,'native',1,'{}',jsonb_build_object('OwnerVersions',jsonb_build_object(owner_id::text,version),'Shipments',jsonb_build_array(jsonb_build_object('LocationID',99,'Lines',jsonb_build_array(jsonb_build_object('OwnerID',owner_id,'Quantity',1))))),gen_random_uuid(),now()+interval '1 hour','stripe','test','account',1 FROM commerce.stock_owners WHERE owner_id=$2`, checkout.String(), p.ID); err != nil {
		t.Fatal(err)
	}
	off := false
	_, err = s.Update(ctx, actor, p.ID, ProductInput{ManageStock: &off})
	var refusal *adminerr.Error
	if !errors.As(err, &refusal) || refusal.Status != 409 || refusal.Code != "below_holds" {
		t.Fatal(err)
	}
}

// Stock opened at a real location is lowered through the unassigned balance,
// which goes negative. No checkout names stock there, so every later
// adjustment must still pass the checkout guard.
func TestSetInventoryKeepsAdjustingBelowLocatedStock(t *testing.T) {
	s, actor := catalogFixture(t)
	ctx := t.Context()
	db := s.deps.DB
	name, qty := "Located mug", 5
	p, err := s.Create(ctx, actor, ProductInput{Name: &name, StockQuantity: &qty})
	if err != nil {
		t.Fatal(err)
	}
	var located, loc int64
	if err = db.QueryRow(ctx, `SELECT quantity,location_id FROM commerce.stock_balances WHERE owner_id=$1 AND location_id>0`, p.ID).Scan(&located, &loc); err != nil || located != 5 {
		t.Fatal(located, err)
	}
	for _, step := range [][2]int{{5, 3}, {3, 2}, {2, 0}, {0, 4}, {4, 1}} {
		level, e := s.SetInventory(ctx, actor, p.ID, 0, step[0], step[1])
		if e != nil || level.Quantity != step[1] {
			t.Fatalf("%d to %d: %+v %v", step[0], step[1], level, e)
		}
	}
	var unassigned, total int64
	if err = db.QueryRow(ctx, `SELECT (SELECT quantity FROM commerce.stock_balances WHERE owner_id=$1 AND location_id=0),
		(SELECT sum(quantity) FROM commerce.stock_balances WHERE owner_id=$1)`, p.ID).Scan(&unassigned, &total); err != nil || unassigned != -4 || total != 1 {
		t.Fatal(unassigned, total, err)
	}

	// The guard still protects stock a checkout named at its location.
	checkout := uuid.New()
	if _, err = db.Exec(ctx, `INSERT INTO commerce.orders(checkout_id,order_state,funds_state) VALUES($1,'pending','unpaid')`, checkout); err != nil {
		t.Fatal(err)
	}
	if _, err = db.Exec(ctx, `INSERT INTO commerce.checkout_attempts(checkout_id,attempt_id,quote_revision,source,generation,frozen_quote,inventory_identity,cart_change_id,abandon_at,provider,mode,merchant,connection_generation)
 SELECT $1,1,1,'native',1,'{}',jsonb_build_object('OwnerVersions',jsonb_build_object(owner_id::text,version),'Shipments',jsonb_build_array(jsonb_build_object('LocationID',$3::bigint,'Lines',jsonb_build_array(jsonb_build_object('OwnerID',owner_id,'Quantity',2))))),gen_random_uuid(),now()+interval '1 hour','stripe','test','account',1 FROM commerce.stock_owners WHERE owner_id=$2`, checkout.String(), p.ID, loc); err != nil {
		t.Fatal(err)
	}
	if _, err = db.Exec(ctx, `UPDATE commerce.stock_balances SET quantity=1 WHERE owner_id=$1 AND location_id=$2`, p.ID, loc); !platformdb.Raised(err, "named stock belongs to an active checkout") {
		t.Fatal(err)
	}
	if _, err = db.Exec(ctx, `UPDATE commerce.stock_balances SET quantity=2 WHERE owner_id=$1 AND location_id=$2`, p.ID, loc); err != nil {
		t.Fatal(err)
	}
	if _, err = db.Exec(ctx, `UPDATE commerce.stock_balances SET quantity=quantity-1 WHERE owner_id=$1 AND location_id=0`, p.ID); err != nil {
		t.Fatal(err)
	}
}

func TestTrackedProductWithoutBalanceRejectsManualStatus(t *testing.T) {
	s, a := catalogFixture(t)
	ctx := t.Context()
	var id int64
	if err := s.deps.DB.QueryRow(ctx, `INSERT INTO commerce.products(title,slug,product_kind,status,manage_stock,stock_status)
	VALUES('Empty','empty','simple','active',true,'outofstock') RETURNING id`).Scan(&id); err != nil {
		t.Fatal(err)
	}
	status := "instock"
	_, err := s.Update(ctx, a, id, ProductInput{StockStatus: &status})
	var conflict *adminerr.ConflictError
	if !errors.As(err, &conflict) {
		t.Fatalf("status change without a balance: %v", err)
	}
	var ok bool
	if err := s.deps.DB.QueryRow(ctx, `SELECT stock_status='outofstock' AND NOT EXISTS(SELECT FROM commerce.stock_balances WHERE owner_id=$1)
	FROM commerce.products WHERE id=$1`, id).Scan(&ok); err != nil || !ok {
		t.Fatalf("unbacked stock created: %v", err)
	}
}
