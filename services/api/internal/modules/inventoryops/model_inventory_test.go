package inventoryops

import (
	"testing"

	"github.com/google/uuid"
)

func TestRetireInventoryWithTransit(t *testing.T) {
	f := newNativeStock(t)
	id := f.product("Mug", "mug", 5)
	f.exec("INSERT INTO commerce.stock_documents(id,kind,status) VALUES(1,'transfer','in_transit')")
	f.exec("INSERT INTO commerce.stock_document_lines(document_id,owner_id,ordered_qty,dispatched_qty,received_qty,returned_qty) VALUES(1,$1,2,2,0,0)", id)
	for _, sql := range []string{"DELETE FROM commerce.products WHERE id=$1", "DELETE FROM commerce.stock_owners WHERE owner_id=$1", "UPDATE commerce.products SET manage_stock=false WHERE id=$1"} {
		if _, err := f.root.Exec(t.Context(), sql, id); err == nil {
			t.Errorf("retired inventory in transit: %s", sql)
		}
	}
	f.exec("UPDATE commerce.stock_documents SET status='received' WHERE id=1")
	f.exec("UPDATE commerce.stock_document_lines SET received_qty=2 WHERE document_id=1")
	f.exec("DELETE FROM commerce.products WHERE id=$1", id)
}

func TestReusedCatalogNumberGetsNewInventoryIdentity(t *testing.T) {
	f := newNativeStock(t)
	id := f.product("Old hat", "hat", 4)
	f.location(1)
	key := uuid.NewString()
	review, err := f.Observe(t.Context(), f.store, id)
	if err != nil {
		t.Fatal(err)
	}
	count := Mutation{ExpectedVersion: f.read(id).Version, LocationID: 1, Quantity: units(2), Reason: "Opening count"}
	command := count.command(actionCount, uuid.MustParse(key), review)
	if _, err := f.request(actionCount, id, key, count); err != nil {
		t.Fatal(err)
	}
	f.exec("DELETE FROM commerce.products WHERE id=$1", id)
	f.exec("INSERT INTO commerce.products(id,title,slug,product_kind,status,manage_stock) VALUES($1,'New hat','hat','simple','active',true)", id)
	f.exec("INSERT INTO commerce.stock_owners(owner_id) VALUES($1)", id)
	if got := f.read(id); got.Quantity != 0 || len(got.Movements) != 0 {
		t.Fatalf("old balance or ledger reused: %+v", got)
	}
	if _, err := f.request(actionCount, id, key, count); err == nil {
		t.Fatal("accepted receipt from retired inventory")
	}
	if err := f.Execute(t.Context(), f.store, command); err != errChanged {
		t.Fatalf("accepted retired stock command: %v", err)
	}
	if f.count(`SELECT count(*) FROM commerce.stock_commands c JOIN commerce.stock_identities i USING(owner_id,inventory_id)
     WHERE c.command_id=$1 AND i.retired_at IS NOT NULL`, key) != 1 ||
		f.count(`SELECT count(*) FROM commerce.stock_movements m JOIN commerce.stock_identities i USING(owner_id,inventory_id)
     WHERE i.retired_at IS NOT NULL AND m.owner_title='Old hat'`) != 2 ||
		f.count("SELECT count(*) FROM commerce.stock_identities WHERE owner_id=$1", id) != 2 {
		t.Fatal("lost previous inventory identity, title or command")
	}
	if _, err := f.root.Exec(t.Context(), "UPDATE commerce.stock_owners SET inventory_id=gen_random_uuid() WHERE owner_id=$1", id); err == nil {
		t.Fatal("replaced live inventory identity")
	}
}

func TestSaleInventoryTracksSharedAndIndependentVariants(t *testing.T) {
	f := newNativeStock(t)
	f.exec(`INSERT INTO commerce.products(id,title,slug,product_kind,status,manage_stock) VALUES
 (400,'Shirt','shirt','variable','active',true),(500,'Book','book','simple','active',false),(501,'Pen','pen','simple','active',true)`)
	f.exec(`INSERT INTO commerce.product_variants(id,product_id,status,manage_stock) VALUES
 (410,400,'publish',false),(411,400,'publish',false),(412,400,'publish',true)`)
	f.exec("INSERT INTO commerce.stock_owners(owner_id) VALUES(400),(412)")
	if f.count("SELECT count(DISTINCT inventory_id) FROM commerce.sale_inventory WHERE product_id=400") != 2 ||
		f.count("SELECT count(*) FROM commerce.sale_inventory WHERE variant_id IN (410,411) AND owner_id=400 AND inventory_id IS NOT NULL") != 2 ||
		f.count("SELECT count(*) FROM commerce.sale_inventory WHERE product_id=500 AND owner_id IS NULL AND inventory_id IS NULL") != 1 ||
		f.count("SELECT count(*) FROM commerce.sale_inventory WHERE product_id=501 AND owner_id=501 AND inventory_id IS NULL") != 1 {
		t.Fatal("wrong inherited, independent or unprovisioned mapping")
	}
	f.exec("UPDATE commerce.product_variants SET manage_stock=false WHERE id=412")
	if f.count("SELECT count(*) FROM commerce.sale_inventory WHERE product_id=400 AND owner_id=400") != 3 {
		t.Fatal("tracking switch left stale mapping")
	}
}
