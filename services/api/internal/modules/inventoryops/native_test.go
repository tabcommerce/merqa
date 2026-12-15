package inventoryops

import (
	"errors"
	"maps"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"tabcommerce.io/api/internal/adminerr"
	"tabcommerce.io/api/internal/modules/audit"

	"tabcommerce.io/platform/pgtest"
	"tabcommerce.io/platform/pgtest/roletest"
)

// nativeStock is a store with no Woo connection. The service and the commands run as the API role; the
// fixtures and assertions use the owner's pool.
type nativeStock struct {
	t     *testing.T
	root  *pgxpool.Pool
	store uuid.UUID

	NamedCommands
	svc *Service
}

func newNativeStock(t *testing.T) *nativeStock {
	t.Helper()
	db := pgtest.Pool(t)
	f := &nativeStock{t: t, root: db, store: pgtest.Store(t, db)}

	f.NamedCommands = NamedCommands{DB: roletest.Committed(t, db, "../../../../../db/roles/api.sql", "inventoryops_")}
	f.svc = New(Deps{DB: f.NamedCommands.DB})
	return f
}

func (f *nativeStock) exec(query string, args ...any) {
	f.t.Helper()
	if _, err := f.root.Exec(f.t.Context(), query, args...); err != nil {
		f.t.Fatal(err)
	}
}

// product adds a simple product that tracks its stock, with the rows the products module writes when a
// merchant sets its quantity (queries/native_products.sql: InitializeUnassignedLocation,
// TouchNativeStockOwner, AdjustUnassignedBalance, RecordUnassignedAdjustment).
func (f *nativeStock) product(title, sku string, quantity int64) int64 {
	f.t.Helper()
	var id int64
	if err := f.root.QueryRow(f.t.Context(), `INSERT INTO commerce.products(title,slug,status,product_kind,sku,manage_stock,stock_status)
		VALUES($1,$2,'active','simple',$2,true,'instock') RETURNING id`, title, sku).Scan(&id); err != nil {
		f.t.Fatal(err)
	}
	f.exec(`INSERT INTO commerce.stock_locations(location_id,rank,active,pickup_enabled)
		VALUES (0,0,true,false) ON CONFLICT (location_id) DO NOTHING`)
	f.exec(`INSERT INTO commerce.stock_owners(owner_id)
		VALUES($1) ON CONFLICT (owner_id) DO UPDATE SET version=gen_random_uuid()`, id)
	f.exec(`INSERT INTO commerce.stock_balances AS b(owner_id,location_id,quantity)
		VALUES ($1,0,$2) ON CONFLICT (owner_id,location_id) DO UPDATE SET quantity=b.quantity + excluded.quantity`, id, quantity)
	f.exec(`INSERT INTO commerce.stock_movements(owner_id,location_id,before_balance,after_balance,owner_total,delta,reason,reference_kind)
		VALUES($1,0,0,$2,$2,$2,'adjustment','admin')`, id, quantity)
	return id
}

// location adds an active named location that fulfils online orders.
func (f *nativeStock) location(id int64) {
	f.t.Helper()
	f.exec(`INSERT INTO commerce.stock_locations(location_id,rank,active,fulfills_online,country_code)
		VALUES ($1::bigint,$1::int,true,true,'US')`, id)
}

// sellable reads an owner's balances with the predicate of Storefront's StockBalances query
// (services/storefront/internal/persistence/postgres/queries/cart.sql), which names no origin.
func (f *nativeStock) sellable(owner int64) map[int64]int64 {
	f.t.Helper()
	rows, err := f.root.Query(f.t.Context(), `SELECT b.location_id, b.quantity
		FROM commerce.stock_balances b
		JOIN commerce.stock_locations l ON l.location_id = b.location_id
		WHERE b.owner_id = ANY($1::bigint[]) AND l.active AND l.fulfills_online
		ORDER BY b.owner_id, b.location_id`, []int64{owner})
	if err != nil {
		f.t.Fatal(err)
	}
	defer rows.Close()
	out := map[int64]int64{}
	for rows.Next() {
		var location, quantity int64
		if err := rows.Scan(&location, &quantity); err != nil {
			f.t.Fatal(err)
		}
		out[location] = quantity
	}
	if err := rows.Err(); err != nil {
		f.t.Fatal(err)
	}
	return out
}

func (f *nativeStock) count(query string, args ...any) int {
	f.t.Helper()
	var n int
	if err := f.root.QueryRow(f.t.Context(), query, args...).Scan(&n); err != nil {
		f.t.Fatal(err)
	}
	return n
}

func (f *nativeStock) read(owner int64) Stock {
	f.t.Helper()
	var out Stock
	if err := f.svc.Read(f.t.Context(), f.store, "stock", struct {
		ID int64 `json:"id"`
	}{owner}, &out); err != nil {
		f.t.Fatal(err)
	}
	return out
}

// request prepares and applies one stock request, as the Admin does.
func (f *nativeStock) request(action string, owner int64, key string, body Mutation) (Receipt, error) {
	f.t.Helper()
	actor := audit.Actor{StoreID: f.store}
	if _, err := f.svc.Request(f.t.Context(), actor, "prepare", action, owner, key, nil); err != nil {
		return Receipt{}, err
	}
	return f.svc.Request(f.t.Context(), actor, "apply", action, owner, key, &body)
}

func units(n int) *int { return &n }

// The Admin's inventory operations read and change the stock the products module wrote and Storefront
// sells: the store has no Woo connection, and every balance stays under the native origin.
func TestInventoryOperationsWriteNativeStock(t *testing.T) {
	f := newNativeStock(t)
	ctx := t.Context()
	tee := f.product("Tee", "TEE-1", 10)
	f.location(1)
	f.location(2)
	want := func(step string, balances map[int64]int64) {
		t.Helper()
		if got := f.sellable(tee); !maps.Equal(got, balances) {
			t.Fatalf("%s: Storefront would read %v, want %v", step, got, balances)
		}

	}

	var locations Locations
	if err := f.svc.Read(ctx, f.store, "locations", struct{}{}, &locations); err != nil || len(locations.Items) != 2 || locations.Items[0].ID != 1 || locations.Items[1].ID != 2 || !locations.Items[0].Active {
		t.Fatalf("locations %+v, %v", locations, err)
	}
	stock := f.read(tee)
	if stock.Name != "Tee" || stock.SKU != "TEE-1" || stock.Quantity != 10 || stock.ReadOnly || len(stock.Balances) != 1 || stock.Balances[0] != (StockLocationBalance{Name: "Unassigned", Quantity: 10}) {
		t.Fatalf("the stock the products module wrote is not what the Admin reads: %+v", stock)
	}

	// A transfer: 4 units leave Unassigned for location 1. The total stays.
	transfer := Mutation{ExpectedVersion: stock.Version, LocationID: 1, Quantity: units(4), Direction: "assign", Reason: "shelved"}
	if got, err := f.request(actionAllocate, tee, uuid.NewString(), transfer); err != nil || got.State != "applied" || got.ResourceID != tee {
		t.Fatalf("transfer: %+v, %v", got, err)
	}
	want("transfer", map[int64]int64{0: 6, 1: 4})

	// An adjustment: a count of 7 at location 1 raises the total by 3.
	stock = f.read(tee)
	if stock.Quantity != 10 || len(stock.Balances) != 2 || stock.Balances[1] != (StockLocationBalance{LocationID: 1, Name: locations.Items[0].Name, Quantity: 4}) {
		t.Fatalf("after the transfer: %+v", stock)
	}
	key, adjustment := uuid.NewString(), Mutation{ExpectedVersion: stock.Version, LocationID: 1, Quantity: units(7), Reason: "cycle count"}
	if got, err := f.request(actionCount, tee, key, adjustment); err != nil || got.State != "applied" {
		t.Fatalf("adjustment: %+v, %v", got, err)
	}
	want("adjustment", map[int64]int64{0: 6, 1: 7})
	stock = f.read(tee)
	if last := stock.Movements[0]; stock.Quantity != 13 || len(stock.Movements) != 4 || last.Kind != "count" || last.LocationID != 1 || last.Delta != 3 || last.After != 7 || last.NativeTotal != 13 || last.RequestID != key {
		t.Fatalf("history after the adjustment: %+v", stock)
	}

	// The same request again applies nothing more and answers the same receipt.
	if got, err := f.request(actionCount, tee, key, adjustment); err != nil || got.State != "applied" || got.ResourceID != tee {
		t.Fatalf("replay: %+v, %v", got, err)
	}
	want("replay", map[int64]int64{0: 6, 1: 7})
	if commands, lines := f.count(`SELECT count(*) FROM commerce.stock_commands WHERE state='applied'`), f.count(`SELECT count(*) FROM commerce.stock_movements WHERE owner_id=$1`, tee); commands != 2 || lines != 4 {
		t.Fatalf("replay wrote again: %d commands, %d ledger lines", commands, lines)
	}

	// The same request id with another intent is refused.
	changed := adjustment
	changed.Quantity = units(9)
	var conflict *adminerr.ConflictError
	if _, err := f.request(actionCount, tee, key, changed); !errors.As(err, &conflict) {
		t.Fatalf("changed intent: %v", err)
	}
	want("changed intent", map[int64]int64{0: 6, 1: 7})

	// A sale, written as Storefront's DecrementStock writes it, makes what the merchant read stale.
	seen, err := f.Observe(ctx, f.store, tee)
	if err != nil || seen.Quantity != 13 {
		t.Fatalf("review %+v, %v", seen, err)
	}
	f.exec(`UPDATE commerce.stock_balances b SET quantity = b.quantity - 2 WHERE b.owner_id=$1 AND b.location_id=1 AND b.quantity >= 2`, tee)
	if _, err := f.request(actionCount, tee, uuid.NewString(), Mutation{ExpectedVersion: stock.Version, LocationID: 1, Quantity: units(8), Reason: "late"}); !errors.As(err, &conflict) {
		t.Fatalf("stale review: %v", err)
	}
	var moved *adminerr.InventoryChangedError
	late := NamedCommand{ID: uuid.New(), Version: seen.Version, Owner: tee, Location: 1, Expected: seen.Quantity, Delta: 1}
	if err := f.Execute(ctx, f.store, late); !errors.As(err, &moved) || moved.Current != 11 {
		t.Fatalf("stale expected quantity: %v", err)
	}
	want("stale", map[int64]int64{0: 6, 1: 5})

	// A command applies once; its id with another intent is refused.
	late.Expected = 11
	for range 2 {
		if err := f.Execute(ctx, f.store, late); err != nil {
			t.Fatal(err)
		}
	}
	late.Delta = 2
	if err := f.Execute(ctx, f.store, late); !errors.Is(err, errChanged) {
		t.Fatalf("command with a changed intent: %v", err)
	}
	want("command", map[int64]int64{0: 6, 1: 6})

	if n := f.count(`SELECT (to_regclass('woo_connections') IS NOT NULL)::int`); n != 0 {
		t.Fatal("the store has a Woo connection")
	}
}

func TestLocationLifecycle(t *testing.T) {
	f := newNativeStock(t)
	f.location(1)
	key := uuid.NewString()
	create := Mutation{Name: "Warehouse"}
	r, err := f.request("location.save", 0, key, create)
	if err != nil || r.ResourceID != 2 {
		t.Fatal(r, err)
	}
	again, err := f.request("location.save", 0, key, create)
	if err != nil || again.ResourceID != 2 {
		t.Fatal(again, err)
	}
	list, err := f.svc.locations(t.Context(), f.store)
	if err != nil || len(list.Items) != 2 || list.ReadOnly {
		t.Fatal(list, err)
	}
	ranked, err := f.svc.Rank(t.Context(), audit.Actor{StoreID: f.store}, LocationRank{IDs: []int64{2, 1}, ExpectedVersion: list.Version})
	if err != nil || ranked.Items[0].IsDefault || !ranked.Items[1].IsDefault || ranked.Items[0].ID != 2 || ranked.Items[0].Rank != 1 {
		t.Fatal(ranked, err)
	}
	defaultVersion, depotVersion := ranked.Items[1].Version, ranked.Items[0].Version
	off := false
	_, err = f.request("location.save", 2, uuid.NewString(), Mutation{Name: "Depot", ExpectedVersion: depotVersion, Active: &off})
	if err != nil {
		t.Fatal(err)
	}
	_, err = f.request("location.save", 1, uuid.NewString(), Mutation{Name: "Default", ExpectedVersion: defaultVersion, Active: &off})
	if err == nil {
		t.Fatal("default deactivation succeeded")
	}
	list, err = f.svc.locations(t.Context(), f.store)
	if err != nil || list.Items[1].Active || list.Items[1].Name != "Depot" {
		t.Fatal(list, err)
	}
	f.exec(`INSERT INTO commerce.store_settings(inventory_locked) VALUES (true) ON CONFLICT(singleton) DO UPDATE SET inventory_locked=true`)
	list, err = f.svc.locations(t.Context(), f.store)
	if err != nil || !list.ReadOnly {
		t.Fatal(list, err)
	}
	if _, err := f.request("location.save", 0, uuid.NewString(), create); err == nil {
		t.Fatal("locked location write succeeded")
	}
}
