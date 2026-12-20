package commerce

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/google/uuid"

	"tabcommerce.io/api/internal/modules/audit"
	"tabcommerce.io/platform/pgtest"
)

func TestBrandNameRenamesTheStore(t *testing.T) {
	db := pgtest.Pool(t)
	store := pgtest.Store(t, db)
	var renamed []string
	s := New(Deps{DB: db, Record: func(context.Context, audit.Actor, audit.Write, error) {}, Rename: func(_ context.Context, id uuid.UUID, name string) error {
		if id != store {
			t.Fatal(id)
		}
		renamed = append(renamed, name)
		return nil
	}})
	ctx := t.Context()
	actor := audit.Actor{StoreID: store}
	first, err := s.Get(ctx, store, "brand")
	if err != nil {
		t.Fatal(err)
	}
	second, err := s.Save(ctx, actor, "brand", Mutation{Key: uuid.NewString(), Version: first.Version, Values: map[string]string{"slogan": "Made well"}})
	if err != nil || len(renamed) != 0 {
		t.Fatal(renamed, err)
	}
	if _, err = s.Save(ctx, actor, "brand", Mutation{Key: uuid.NewString(), Version: second.Version, Values: map[string]string{"name": " Northwind Goods "}}); err != nil || len(renamed) != 1 || renamed[0] != "Northwind Goods" {
		t.Fatal(renamed, err)
	}
	if _, err = s.Save(ctx, actor, "brand", Mutation{Key: uuid.NewString(), Version: second.Version, Values: map[string]string{"name": "Stale"}}); err == nil || len(renamed) != 1 {
		t.Fatalf("stale brand save %v %+v", err, renamed)
	}
}
func TestTaxRatesScopedAtomicAndReplay(t *testing.T) {
	db := pgtest.Pool(t)
	store := pgtest.Store(t, db)
	peerDB := pgtest.IsolatedPool(t)
	other := pgtest.Store(t, peerDB)
	s := New(Deps{DB: db, Record: func(context.Context, audit.Actor, audit.Write, error) {}})
	a := audit.Actor{StoreID: store}
	ctx := t.Context()
	first, err := s.Get(ctx, store, "taxes")
	if err != nil {
		t.Fatal(err)
	}
	rates := `[{"id":0,"country":"US","state":"CA","class":"","rate":"8.125","name":"Sales tax","priority":1,"shipping":true,"compound":false,"cities":["Oakland"],"postcodes":["94*"]}]`
	in := Mutation{Version: first.Version, Key: uuid.NewString(), Values: map[string]string{"prices_include_tax": "yes", "based_on": "billing", "rates": rates}}
	saved, err := s.Save(ctx, a, "taxes", in)
	if err != nil {
		t.Fatal(err)
	}
	if again, err := s.Save(ctx, a, "taxes", in); err != nil || again.Version != saved.Version {
		t.Fatalf("replay %+v: %v", again, err)
	}
	var raw string
	for _, f := range saved.Fields {
		if f.ID == "rates" {
			raw = f.Value
		}
	}
	var rows []map[string]any
	if err = json.Unmarshal([]byte(raw), &rows); err != nil || len(rows) != 1 || rows[0]["id"].(float64) < 1 || rows[0]["rate"] != "8.125" {
		t.Fatalf("rates %s: %v", raw, err)
	}
	checkCount := func(n int) {
		t.Helper()
		var count int
		if err := db.QueryRow(ctx, `SELECT count(*) FROM commerce.tax_rates WHERE true`).Scan(&count); err != nil || count != n {
			t.Fatalf("rates=%d %v", count, err)
		}
	}
	peerDeps := s.deps
	peerDeps.DB = peerDB
	peer := New(peerDeps)
	otherView, err := peer.Get(ctx, other, "taxes")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = peer.Save(ctx, audit.Actor{StoreID: other}, "taxes", Mutation{Key: uuid.NewString(), Version: otherView.Version, Values: map[string]string{"rates": raw}}); err == nil {
		t.Fatal("cross-store edit accepted")
	}
	checkCount(1)
	support := audit.Actor{StoreID: store, SupportName: "Kim"}
	two := raw[:len(raw)-1] + "," + rates[1:]
	saved, err = s.Save(ctx, support, "taxes", Mutation{Key: uuid.NewString(), Version: saved.Version, Values: map[string]string{"rates": two}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = s.Save(ctx, support, "taxes", Mutation{Key: uuid.NewString(), Version: saved.Version, Values: map[string]string{"rates": "[]"}}); err == nil {
		t.Fatal("support removed multiple tax rates")
	}
	checkCount(2)
	if _, err = s.Save(ctx, a, "taxes", Mutation{Key: uuid.NewString(), Version: saved.Version, Values: map[string]string{"rates": "[]"}}); err != nil {
		t.Fatal(err)
	}
	checkCount(0)
	var incl bool
	var based string
	if err = db.QueryRow(ctx, `SELECT prices_include_tax,tax_based_on FROM commerce.store_settings WHERE true`).Scan(&incl, &based); err != nil || !incl || based != "billing" {
		t.Fatal(incl, based, err)
	}
}

func TestCommerceOptionCodes(t *testing.T) {
	for _, f := range fieldDefinitions("general") {
		if f.ID == "weight_unit" {
			if len(f.Choices) != 4 || f.Choices[0] != (Choice{Value: "kg", Label: "kg"}) {
				t.Fatal(f.Choices)
			}
			return
		}
	}
	t.Fatal("weight unit missing")
}

func TestWrittenPolicyAssignments(t *testing.T) {
	db := pgtest.Pool(t)
	store := pgtest.Store(t, db)
	s := New(Deps{DB: db, Record: func(context.Context, audit.Actor, audit.Write, error) {}})
	ctx := t.Context()
	var id string
	if err := db.QueryRow(ctx, `INSERT INTO commerce.content_entries(kind,title,slug,status,body_html) VALUES ('page','Cancellations','cancellations','publish','<p>Cancel online.</p>') RETURNING id::text`).Scan(&id); err != nil {
		t.Fatal(err)
	}
	snapshot, err := s.Get(ctx, store, "policies")
	if err != nil {
		t.Fatal(err)
	}
	values := map[string]string{"contact_page": id, "legal_page": id, "cancellation_page": id}
	saved, err := s.Save(ctx, audit.Actor{StoreID: store}, "policies", Mutation{Key: uuid.NewString(), Version: snapshot.Version, Values: values})
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range saved.Fields {
		if value, ok := values[f.ID]; ok && f.Value == value {
			delete(values, f.ID)
		}
	}
	if len(values) != 0 {
		t.Fatalf("missing assignments: %v", values)
	}
}
