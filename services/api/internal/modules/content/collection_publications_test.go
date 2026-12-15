package content

import (
	"log/slog"
	"testing"

	"github.com/google/uuid"

	"tabcommerce.io/api/internal/modules/audit"
	"tabcommerce.io/platform/pgtest"
)

func TestCollectionPublicationAndMembershipCommitTogether(t *testing.T) {
	db := pgtest.Pool(t)
	store := pgtest.Store(t, db)
	peerDB := pgtest.IsolatedPool(t)
	other := pgtest.Store(t, peerDB)
	s := New(Deps{DB: db, Audit: audit.New(audit.Deps{DB: db, Logger: slog.New(slog.DiscardHandler)})})
	a := audit.Actor{StoreID: store}
	ctx := t.Context()
	var product int64
	if err := db.QueryRow(ctx, `INSERT INTO commerce.products(title,slug,product_kind,status) VALUES('Red mug','mug','simple','active') RETURNING id`).Scan(&product); err != nil {
		t.Fatal(err)
	}
	in := ContentInput{Title: "Mugs", Collection: &CollectionSettings{Mode: "automated", StorefrontVisible: true, Rules: &CollectionRules{Match: "all", Conditions: []CollectionCondition{{Field: "title", Operator: "contains", Value: "mug"}}}}}
	key := uuid.NewString()
	first, err := s.Save(ctx, a, "collections", 0, "", key, in)
	if err != nil || first.Count != 1 || !first.Collection.StorefrontVisible {
		t.Fatal(first, err)
	}
	if _, err = New(Deps{DB: peerDB}).Get(ctx, other, "collections", first.ID); err == nil {
		t.Fatal("cross-store collection")
	}
	hidden := in
	settings := *in.Collection
	hidden.Collection = &settings
	settings.StorefrontVisible = false
	second, err := s.Save(ctx, a, "collections", first.ID, first.Version, "", hidden)
	if err != nil || second.Version == first.Version || second.Collection.StorefrontVisible {
		t.Fatal(second, err)
	}
	if err = s.Delete(ctx, a, "collections", first.ID, first.Version); err == nil {
		t.Fatal("stale delete")
	}
	replay, err := s.Save(ctx, a, "collections", 0, "", key, in)
	if err != nil || replay.ID != first.ID || replay.Version != first.Version {
		t.Fatal(replay, err)
	}
	now, err := s.Get(ctx, store, "collections", first.ID)
	if err != nil || now.Collection.StorefrontVisible {
		t.Fatal(now, err)
	}
	if err = s.Delete(ctx, a, "collections", first.ID, second.Version); err != nil {
		t.Fatal(err)
	}
	var count int
	if err = db.QueryRow(ctx, `SELECT count(*) FROM commerce.collection_products WHERE product_id=$1`, product).Scan(&count); err != nil || count != 0 {
		t.Fatal(count, err)
	}
}
