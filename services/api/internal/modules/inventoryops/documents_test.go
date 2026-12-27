package inventoryops

import (
	"errors"
	"testing"

	"github.com/google/uuid"
	"tabcommerce.io/api/internal/adminerr"
	"tabcommerce.io/api/internal/modules/audit"
)

func (f *nativeStock) document(id int64) StockDocument {
	f.t.Helper()
	var d StockDocument
	err := f.svc.Read(f.t.Context(), f.store, "document", struct {
		ID int64 `json:"id"`
	}{id}, &d)
	if err != nil || d.ID != id || d.Version == "" {
		f.t.Fatalf("read %d: %+v %v", id, d, err)
	}
	return d
}

func (f *nativeStock) documents(kind string, before int64) Documents {
	f.t.Helper()
	var list Documents
	err := f.svc.Read(f.t.Context(), f.store, "documents", struct {
		Kind   string `json:"kind"`
		Before int64  `json:"before"`
	}{kind, before}, &list)
	if err != nil || list.Items == nil {
		f.t.Fatalf("list %s: %+v %v", kind, list, err)
	}
	return list
}

func (f *nativeStock) draft(m Mutation) StockDocument {
	f.t.Helper()
	r, err := f.request("document.create", 0, uuid.NewString(), m)
	if err != nil || r.State != "applied" || r.ResourceID <= 0 {
		f.t.Fatalf("draft: %+v %v", r, err)
	}
	return f.document(r.ResourceID)
}

func (f *nativeStock) advance(d StockDocument, action, want string, lines ...StockMutationLine) StockDocument {
	f.t.Helper()
	body := Mutation{ExpectedVersion: d.Version, Transition: action, Lines: lines, ConfirmReturn: action == "return"}
	key := uuid.NewString()
	r, err := f.request("document.transition", d.ID, key, body)
	if err != nil || r.ResourceID != d.ID || r.State != "applied" {
		f.t.Fatalf("%s: %+v %v", action, r, err)
	}
	again, err := f.request("document.transition", d.ID, key, body)
	if err != nil || again != r {
		f.t.Fatalf("replay: %+v %v", again, err)
	}
	result := f.document(d.ID)
	if result.State != want || result.Version == d.Version {
		f.t.Fatalf("after %s: %+v", action, result)
	}
	return result
}

func TestPurchaseDocument(t *testing.T) {
	f := newNativeStock(t)
	f.location(1)
	item := f.product("Tea", "tea", 0)
	if p := f.documents("purchase", 0); p.ReadOnly || len(p.Items) != 0 {
		t.Fatal(p)
	}
	m := Mutation{Kind: "purchase", Supplier: "Farm", Reference: "PO-12", ExpectedDate: "2027-02-12", DestinationID: 1, Lines: []StockMutationLine{{item, 8}}}
	d := f.draft(m)
	if d.State != "draft" || d.Supplier != "Farm" || d.Reference != "PO-12" || d.ExpectedDate != m.ExpectedDate || d.Lines[0].SKU != "tea" || d.Lines[0].Name != "Tea" {
		t.Fatal(d)
	}
	if p := f.documents("purchase", 0); len(p.Items) != 1 || p.Items[0].ID != d.ID || len(p.Items[0].Lines) != 1 {
		t.Fatal(p)
	}
	if p := f.documents("transfer", 0); len(p.Items) != 0 {
		t.Fatal(p)
	}
	d = f.advance(d, "order", "ordered")
	d = f.advance(d, "receive", "partially_received", StockMutationLine{item, 3})
	if d.Lines[0].Received != 3 || f.sellable(item)[1] != 3 {
		t.Fatal(d)
	}
	if _, err := f.request("document.transition", d.ID, uuid.NewString(), Mutation{Transition: "receive", ExpectedVersion: d.Version, Lines: []StockMutationLine{{item, 6}}}); err == nil {
		t.Fatal("over-receipt")
	}
	f.advance(d, "cancel", "cancelled")
	if f.sellable(item)[1] != 3 {
		t.Fatal("cancellation changed stock")
	}
	move := f.read(item).Movements[0]
	if move.Kind != "purchase_receipt" || move.ReferenceID != d.ID || move.Delta != 3 {
		t.Fatal(move)
	}
}

func TestTransferDocument(t *testing.T) {
	f := newNativeStock(t)
	f.location(1)
	f.location(2)
	item := f.product("Tea", "tea", 0)
	f.exec("INSERT INTO commerce.stock_balances(owner_id,location_id,quantity) VALUES ($1,1,10)", item)
	d := f.draft(Mutation{Kind: "transfer", SourceID: 1, DestinationID: 2, Reference: "move", Lines: []StockMutationLine{{item, 8}}})
	d = f.advance(d, "dispatch", "in_transit")
	if f.sellable(item)[1] != 2 || f.sellable(item)[2] != 0 {
		t.Fatal(f.sellable(item))
	}
	d = f.advance(d, "receive", "partially_received", StockMutationLine{item, 3})
	if _, err := f.request("document.transition", d.ID, uuid.NewString(), Mutation{Transition: "return", ExpectedVersion: d.Version}); err == nil {
		t.Fatal("return without confirmation")
	}
	f.advance(d, "return", "returned")
	if f.sellable(item)[1] != 7 || f.sellable(item)[2] != 3 {
		t.Fatal(f.sellable(item))
	}
	if n := f.count("SELECT count(*) FROM commerce.stock_movements WHERE reference_kind='document' AND reference_id=$1::bigint::text", d.ID); n != 3 {
		t.Fatal(n)
	}
}

func TestDocumentAtomicDispatch(t *testing.T) {
	f := newNativeStock(t)
	f.location(1)
	f.location(2)
	a, b := f.product("Tea", "tea", 0), f.product("Milk", "milk", 0)
	f.exec("INSERT INTO commerce.stock_balances(owner_id,location_id,quantity) VALUES ($1,1,10),($2,1,10)", a, b)
	f.exec("INSERT INTO commerce.stock_holds(owner_id,location_id,quantity,expires_at) VALUES ($1,1,6,now()+interval '5 minutes')", b)
	d := f.draft(Mutation{Kind: "transfer", SourceID: 1, DestinationID: 2, Lines: []StockMutationLine{{b, 8}, {a, 2}}})
	key := uuid.NewString()
	m := Mutation{Transition: "dispatch", ExpectedVersion: d.Version}
	if _, err := f.request("document.transition", d.ID, key, m); !errors.Is(err, errHeld) {
		t.Fatalf("dispatch: %v", err)
	}
	if f.sellable(a)[1] != 10 || f.document(d.ID).State != "draft" || f.count("SELECT count(*) FROM commerce.stock_movements WHERE reason='dispatch'") != 0 {
		t.Fatal("partial write")
	}
	f.exec("DELETE FROM commerce.stock_holds WHERE owner_id=$1", b)
	if _, err := f.request("document.transition", d.ID, key, m); err != nil {
		t.Fatal(err)
	}
	m.Transition = "cancel"
	var conflict *adminerr.ConflictError
	if _, err := f.request("document.transition", d.ID, key, m); !errors.As(err, &conflict) {
		t.Fatalf("reused request: %v", err)
	}
	if _, err := f.request("document.transition", d.ID, uuid.NewString(), m); !errors.As(err, &conflict) {
		t.Fatalf("stale version: %v", err)
	}
	f.exec("INSERT INTO commerce.store_settings(inventory_locked) VALUES(true)")
	if !f.documents("transfer", 0).ReadOnly || !f.document(d.ID).ReadOnly {
		t.Fatal("lock not visible")
	}
	if _, err := f.svc.Request(t.Context(), audit.Actor{StoreID: f.store}, "prepare", "document.create", 0, uuid.NewString(), nil); err == nil {
		t.Fatal("prepared while locked")
	}
}

func TestDocumentHistoryAndRemainingLines(t *testing.T) {
	f := newNativeStock(t)
	f.location(1)
	f.location(2)
	a, b := f.product("Tea", "tea", 0), f.product("Milk", "milk", 0)
	draft := Mutation{Kind: "purchase", Supplier: "Farm", DestinationID: 2, Lines: []StockMutationLine{{b, 4}, {a, 2}}}
	d := f.draft(draft)
	locs, err := f.svc.locations(t.Context(), f.store)
	if err != nil {
		t.Fatal(err)
	}
	off := false
	if _, err := f.request("location.save", 2, uuid.NewString(), Mutation{Name: "Depot", Active: &off, ExpectedVersion: locs.Items[1].Version}); err == nil {
		t.Fatal("archived an open destination")
	}
	d = f.advance(d, "order", "ordered")
	d = f.advance(d, "receive", "partially_received", StockMutationLine{a, 2})
	f.exec("DELETE FROM commerce.products WHERE id=$1", a)
	d = f.advance(d, "receive", "received", StockMutationLine{b, 4})
	if d.Lines[0].Name != "Tea" || d.Lines[0].Received != 2 || f.sellable(b)[2] != 4 {
		t.Fatal(d)
	}
	if _, err := f.request("document.transition", d.ID, uuid.NewString(), Mutation{ExpectedVersion: d.Version, Transition: "cancel"}); err == nil {
		t.Fatal("cancelled a completed order")
	}
}

func TestDocumentGuardsAndPagination(t *testing.T) {
	f := newNativeStock(t)
	f.location(1)
	f.location(2)
	a := f.product("Tea", "tea", 0)
	line := StockMutationLine{a, 1}
	base := Mutation{Kind: "transfer", SourceID: 1, DestinationID: 2, Lines: []StockMutationLine{line}}
	for _, bad := range []Mutation{
		{Kind: "purchase", DestinationID: 1, Lines: base.Lines},
		{Kind: "transfer", DestinationID: 1, SourceID: 1, Lines: base.Lines},
		{Kind: "transfer", DestinationID: 3, SourceID: 1, Lines: base.Lines},
		{Kind: "transfer", DestinationID: 2, SourceID: 1, Lines: []StockMutationLine{line, line}},
		{Kind: "transfer", DestinationID: 2, SourceID: 1, Lines: []StockMutationLine{{a, 0}}},
		{Kind: "transfer", DestinationID: 2, SourceID: 1, Lines: base.Lines, ExpectedDate: "2027-02-29"},
	} {
		if _, err := f.request("document.create", 0, uuid.NewString(), bad); err == nil {
			t.Fatal("accepted", bad)
		}
	}
	key := uuid.NewString()
	if _, err := f.svc.Request(t.Context(), audit.Actor{StoreID: f.store}, "prepare", "document.create", 0, key, nil); err != nil {
		t.Fatal(err)
	}
	f.exec("UPDATE commerce.inventory_operation_receipts SET expires_at=now()-interval '1 second' WHERE request_id=$1", key)
	if r, err := f.request("document.create", 0, key, base); err != nil || r.State != "expired" {
		t.Fatal(r, err)
	}
	if f.count("SELECT count(*) FROM commerce.stock_documents") != 0 {
		t.Fatal("invalid write")
	}
	d := f.draft(base)
	f.advance(d, "cancel", "cancelled")
	f.exec("INSERT INTO commerce.stock_documents(kind,status) SELECT 'transfer','draft' FROM generate_series(1,$1::int)", documentPageSize)
	p := f.documents("transfer", 0)
	if len(p.Items) != documentPageSize || p.NextBefore != p.Items[documentPageSize-1].ID {
		t.Fatal(p)
	}
	last := f.documents("transfer", p.NextBefore)
	if len(last.Items) != 1 || last.Items[0].ID != d.ID || last.NextBefore != 0 {
		t.Fatal(last)
	}
}

func TestDocumentConcurrentReceipt(t *testing.T) {
	f := newNativeStock(t)
	f.location(1)
	f.location(2)
	a := f.product("Tea", "tea", 0)
	f.exec("INSERT INTO commerce.stock_balances(owner_id,location_id,quantity) VALUES ($1,1,5)", a)
	d := f.draft(Mutation{Kind: "transfer", SourceID: 1, DestinationID: 2, Lines: []StockMutationLine{{a, 5}}})
	d = f.advance(d, "dispatch", "in_transit")
	key := uuid.NewString()
	body := Mutation{Transition: "receive", ExpectedVersion: d.Version, Lines: []StockMutationLine{{a, 5}}}
	errs := make(chan error, 4)
	for range cap(errs) {
		go func() { _, err := f.request("document.transition", d.ID, key, body); errs <- err }()
	}
	for range cap(errs) {
		if err := <-errs; err != nil {
			t.Error(err)
		}
	}
	if f.sellable(a)[1] != 0 || f.sellable(a)[2] != 5 || f.document(d.ID).State != "received" {
		t.Fatal("duplicate receipt")
	}
}

func TestTransferMissingOwnerRollsBack(t *testing.T) {
	f := newNativeStock(t)
	f.location(1)
	f.location(2)
	a, b := f.product("Tea", "tea", 0), f.product("Milk", "milk", 0)
	f.exec("INSERT INTO commerce.stock_balances(owner_id,location_id,quantity) VALUES ($1,1,3),($2,1,2)", a, b)
	lines := []StockMutationLine{{a, 3}, {b, 2}}
	d := f.draft(Mutation{Kind: "transfer", SourceID: 1, DestinationID: 2, Lines: lines})
	d = f.advance(d, "dispatch", "in_transit")
	if _, err := f.root.Exec(t.Context(), "DELETE FROM commerce.products WHERE id=$1", b); err == nil {
		t.Fatal("deleted product with outstanding transfer")
	}
	// A pre-existing broken reference must still roll back a mixed receipt.
	f.exec("UPDATE commerce.stock_document_lines SET owner_id=987654 WHERE document_id=$1 AND owner_id=$2", d.ID, b)
	lines[1].ProductID = 987654
	if _, err := f.request("document.transition", d.ID, uuid.NewString(), Mutation{Transition: "receive", ExpectedVersion: d.Version, Lines: lines}); err == nil {
		t.Fatal("received deleted product")
	}
	if f.sellable(a)[2] != 0 || f.document(d.ID).State != "in_transit" {
		t.Fatal("partial receipt")
	}
	f.advance(d, "receive", "partially_received", lines[0])
	if f.sellable(a)[2] != 3 {
		t.Fatal("remaining product was not received")
	}
}
