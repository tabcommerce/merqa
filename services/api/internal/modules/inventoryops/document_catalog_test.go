package inventoryops

import (
	"errors"
	"testing"

	"github.com/google/uuid"
)

func TestDocumentCatalog(t *testing.T) {
	f := newNativeStock(t)
	f.location(1)
	f.location(2)
	tea := f.product("Tea", "tea", 0)
	milk := f.product("Milk", "milk", 1)
	f.exec("UPDATE commerce.products SET stock_status='outofstock' WHERE id=$1", tea)
	f.exec(`INSERT INTO commerce.collections(title,slug,mode,storefront_visible,sort_order,rules,sources)
        VALUES ('Available','available','automated',true,'title','{"match":"all","conditions":[{"field":"stock_status","operator":"eq","value":"instock"}]}','[]')`)
	check := func(status string, members int) {
		t.Helper()
		if f.count("SELECT count(*) FROM commerce.products WHERE id=$1 AND stock_status=$2", tea, status) != 1 {
			t.Fatalf("expected tea to be %s", status)
		}
		if n := f.count("SELECT count(*) FROM commerce.collection_products cp JOIN commerce.collections c ON c.id=cp.collection_id WHERE c.slug='available' AND cp.product_id=$1", tea); n != members {
			t.Fatalf("available collection has %d tea rows, want %d", n, members)
		}
	}
	lines := []StockMutationLine{{tea, 3}, {milk, 1}}
	d := f.draft(Mutation{Kind: "purchase", Supplier: "Farm", DestinationID: 1, Lines: lines})
	d = f.advance(d, "order", "ordered")
	check("outofstock", 0)
	f.advance(d, "receive", "received", lines...)
	check("instock", 1)
	d = f.draft(Mutation{Kind: "transfer", SourceID: 1, DestinationID: 2, Lines: lines})
	d = f.advance(d, "dispatch", "in_transit")
	check("outofstock", 0)
	if f.count("SELECT count(*) FROM commerce.products WHERE id=$1 AND stock_status='instock'", milk) != 1 {
		t.Fatal("dispatch ignored stock at another location")
	}
	f.advance(d, "return", "returned")
	check("instock", 1)
}

func TestDocumentFirstReceipt(t *testing.T) {
	f := newNativeStock(t)
	f.location(1)
	f.location(2)
	var item, parent, variant int64
	if err := f.root.QueryRow(t.Context(), `INSERT INTO commerce.products(title,slug,status,product_kind,manage_stock,stock_status)
        VALUES ('Tea','tea','active','simple',true,'outofstock') RETURNING id`).Scan(&item); err != nil {
		t.Fatal(err)
	}
	if err := f.root.QueryRow(t.Context(), `INSERT INTO commerce.products(title,slug,status,product_kind,manage_stock)
        VALUES ('Milk','milk','active','variable',false) RETURNING id`).Scan(&parent); err != nil {
		t.Fatal(err)
	}
	if err := f.root.QueryRow(t.Context(), `INSERT INTO commerce.product_variants(product_id,manage_stock,backorders,stock_status)
        VALUES ($1,true,'notify','onbackorder') RETURNING id`, parent).Scan(&variant); err != nil {
		t.Fatal(err)
	}
	purchase := Mutation{Kind: "purchase", Supplier: "Farm", DestinationID: 1, Lines: []StockMutationLine{{item, 3}, {parent, 1}}}
	if _, err := f.request("document.create", 0, uuid.NewString(), purchase); !errors.Is(err, errInvalidDocument) {
		t.Fatal("accepted an untracked item", err)
	}
	if f.count("SELECT count(*) FROM commerce.stock_owners WHERE owner_id IN ($1,$2,$3)", item, parent, variant) != 0 {
		t.Fatal("invalid draft opened stock ledgers")
	}
	purchase.Lines[1].ProductID = variant
	d := f.draft(purchase)
	d = f.advance(d, "order", "ordered")
	if f.count("SELECT count(*) FROM commerce.stock_balances WHERE owner_id IN ($1,$2)", item, variant) != 0 {
		t.Fatal("opened balances before receipt")
	}
	f.advance(d, "receive", "received", purchase.Lines...)
	if f.sellable(item)[1] != 3 || f.sellable(variant)[1] != 1 || f.count("SELECT count(*) FROM commerce.product_variants WHERE id=$1 AND stock_status='instock'", variant) != 1 {
		t.Fatal("first receipt did not replenish both owners")
	}
	d = f.draft(Mutation{Kind: "transfer", SourceID: 1, DestinationID: 2, Lines: purchase.Lines})
	d = f.advance(d, "dispatch", "in_transit")
	if f.count("SELECT count(*) FROM commerce.product_variants WHERE id=$1 AND stock_status='onbackorder'", variant) != 1 {
		t.Fatal("dispatch ignored the variant backorder policy")
	}
	f.advance(d, "receive", "partially_received", purchase.Lines[1])
	if f.count("SELECT count(*) FROM commerce.product_variants WHERE id=$1 AND stock_status='instock'", variant) != 1 {
		t.Fatal("partial transfer receipt did not restore the variant status")
	}
}
