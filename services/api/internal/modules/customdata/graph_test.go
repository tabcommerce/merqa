package customdata

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"tabcommerce.io/platform/pgtest"
)

func TestMetaobjectGraphAndDeclaredIndex(t *testing.T) {
	db := pgtest.Pool(t)
	ctx := t.Context()
	peerDB := pgtest.IsolatedPool(t)
	store, peer := pgtest.Store(t, db), pgtest.Store(t, peerDB)
	if _, err := peerDB.Exec(ctx, `SELECT setval('commerce.metaobject_definitions_id_seq',1000),setval('commerce.metaobject_entries_id_seq',1000)`); err != nil {
		t.Fatal(err)
	}
	w := Metaobjects{DB: db, Usage: func(context.Context, pgx.Tx, int64, int64) error { return nil }}
	writer := func(s uuid.UUID) Metaobjects {
		v := w
		if s == peer {
			v.DB = peerDB
		}
		return v
	}
	def := func(s uuid.UUID, typ string, fields []Field) Version {
		t.Helper()
		w := writer(s)
		d, err := w.CreateDefinition(ctx, s, typ, DefinitionInput{Type: typ, Name: typ, StorefrontAccess: "public_read", Fields: fields})
		if err != nil {
			t.Fatal(err)
		}
		return d
	}
	d := def(store, "part", []Field{{Key: "name", Name: "Name", Filterable: true}, {Key: "sku", Name: "SKU", Type: "id"}, {Key: "memo", Name: "Memo"}})
	other := def(peer, "part", nil)
	wrong := def(store, "article", nil)
	for _, f := range []Field{
		{Key: "peer", Name: "Peer", Type: "metaobject_reference", Targets: []int64{other.ID}},
		{Key: "product", Name: "Product", Type: "product_reference"},
	} {
		if _, err := w.AddField(ctx, store, f.Key, d, f); !errors.Is(err, ErrInvalidEntry) {
			t.Fatalf("accepted unavailable target declaration %s: %v", f.Key, err)
		}
	}
	d, err := w.AddField(ctx, store, "links", d, Field{Key: "links", Name: "Parts", Type: "metaobject_reference", List: true, Public: true, Targets: []int64{d.ID}})
	if err != nil {
		t.Fatal(err)
	}
	d, err = w.AddField(ctx, store, "featured", d, Field{Key: "featured", Name: "Featured", Type: "metaobject_reference", Public: true, Targets: []int64{d.ID}})
	if err != nil {
		t.Fatal(err)
	}
	create := func(s uuid.UUID, d Version, handle string, values map[string]string) Version {
		t.Helper()
		w := writer(s)
		e, err := w.SaveEntry(ctx, s, handle, EntryInput{DefinitionID: d.ID, DefinitionRevision: d.Revision, Status: "active", Handle: handle, Set: values})
		if err != nil {
			t.Fatal(err)
		}
		return e
	}
	a := create(store, d, "a", map[string]string{"name": "Tag", "sku": "Case", "memo": "private"})
	b := create(store, d, "b", map[string]string{"name": "Tag", "sku": "case"})
	peerOnly := create(peer, other, "p", nil)
	wrongType := create(store, wrong, "w", nil)
	patch := EntryInput{ID: a.ID, ExpectedRevision: 1, DefinitionID: d.ID, DefinitionRevision: d.Revision, References: map[string][]int64{"links": {b.ID, a.ID}, "featured": {b.ID}}}
	av, err := w.SaveEntry(ctx, store, "refs", patch)
	if err != nil {
		t.Fatal(err)
	}
	stamp := func() string {
		t.Helper()
		var revision string
		if err := db.QueryRow(ctx, `SELECT stamp FROM commerce.public_metaobject_reference_stamps('part',ARRAY['featured'])`).Scan(&revision); err != nil {
			t.Fatal(err)
		}
		return revision
	}
	before := stamp()
	private := EntryInput{ID: a.ID, ExpectedRevision: av.Revision, DefinitionID: d.ID, DefinitionRevision: d.Revision,
		Set: map[string]string{"memo": "changed privately"}, References: map[string][]int64{"featured": {b.ID}}}
	next, err := w.SaveEntry(ctx, store, "private-edit", private)
	if err != nil || next.Revision != av.Revision+1 || stamp() != before {
		t.Fatalf("private edit with identical public reference invalidated its projection: %+v, %v", next, err)
	}
	av = next
	patch.ExpectedRevision = av.Revision
	for i, ids := range [][]int64{{peerOnly.ID}, {wrongType.ID}, {a.ID, a.ID}} {
		patch.References["links"] = ids
		if _, err := w.SaveEntry(ctx, store, fmt.Sprint("invalid", i), patch); !errors.Is(err, ErrInvalidEntry) {
			t.Fatalf("bad targets %v: %v", ids, err)
		}
	}
	if _, err := w.DeleteEntry(ctx, store, "remove", d, b); !errors.Is(err, ErrReferenceInUse) {
		t.Fatalf("deleted referenced target: %v", err)
	}
	patch.References = nil
	patch.Set = map[string]string{"sku": "case"}
	if _, err := w.SaveEntry(ctx, store, "collide", patch); !errors.Is(err, ErrEditConflict) {
		t.Fatalf("id not unique: %v", err)
	}
	var visible []int64
	if err := db.QueryRow(ctx, `SELECT targets FROM commerce.public_metaobject_edges WHERE entry_id=$1 AND key='links'`, a.ID).Scan(&visible); err != nil || !slices.Equal(visible, []int64{b.ID, a.ID}) {
		t.Fatalf("public targets after rejected writes: %v %v", visible, err)
	}
	page := func(key string, after int64, want ...int64) {
		t.Helper()
		ids, err := w.FilterIDs(ctx, store, d.ID, key, "Tag", after, 1)
		if err != nil || !slices.Equal(ids, want) {
			t.Fatalf("%s after %d: %v %v", key, after, ids, err)
		}
	}
	page("name", 0, a.ID)
	page("name", a.ID, b.ID)
	if _, err := w.FilterIDs(ctx, store, d.ID, "memo", "private", 0, 1); !errors.Is(err, ErrInvalidEntry) {
		t.Fatalf("undeclared filter: %v", err)
	}
	if _, err := w.DeleteEntry(ctx, store, "self", d, av); err != nil {
		t.Fatal(err)
	}
	toDeleted := EntryInput{ID: b.ID, ExpectedRevision: b.Revision, DefinitionID: d.ID, DefinitionRevision: d.Revision, References: map[string][]int64{"links": {a.ID}}}
	if _, err := w.SaveEntry(ctx, store, "old-target", toDeleted); !errors.Is(err, ErrInvalidEntry) {
		t.Fatalf("linked tombstone: %v", err)
	}
	page("name", 0, b.ID)
	if _, err := w.DeleteEntry(ctx, store, "remove", d, b); err != nil {
		t.Fatal(err)
	}
	page("name", 0)

	// Inserting an edge and deleting its target may race; exactly one can commit.
	src, dst := create(store, d, "src", nil), create(store, d, "dst", nil)
	start := make(chan struct{})
	saved, deleted := make(chan error, 1), make(chan error, 1)
	go func() {
		<-start
		_, err := w.SaveEntry(ctx, store, "link", EntryInput{ID: src.ID, ExpectedRevision: src.Revision, DefinitionID: d.ID, DefinitionRevision: d.Revision, References: map[string][]int64{"links": {dst.ID}}})
		saved <- err
	}()
	go func() { <-start; _, err := w.DeleteEntry(ctx, store, "delete", d, dst); deleted <- err }()
	close(start)
	linkErr, delErr := <-saved, <-deleted
	if !(linkErr == nil && errors.Is(delErr, ErrReferenceInUse) || delErr == nil && errors.Is(linkErr, ErrInvalidEntry)) {
		t.Fatalf("concurrent link/delete: %v / %v", linkErr, delErr)
	}
}
