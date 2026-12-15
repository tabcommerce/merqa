package storefronturls

import (
	"errors"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"tabcommerce.io/platform/pgtest"
)

func TestConversionReceiptIsImmutableScopedAndRestorable(t *testing.T) {
	ctx := t.Context()
	db := pgtest.Pool(t)
	peerDB := pgtest.IsolatedPool(t)
	destDB := pgtest.IsolatedPool(t)
	restored := pgtest.Store(t, destDB)
	a, b := pgtest.Store(t, db), pgtest.Store(t, peerDB)
	source, next := uuid.New(), uuid.New()
	want := ConversionReceipt{SourceID: source, CategoryID: 5, CollectionID: 37, OriginalPath: "/product-category/chairs"}
	write := func(store uuid.UUID, r ConversionReceipt) error {
		pool := db
		switch store {
		case b:
			pool = peerDB
		case restored:
			pool = destDB
		}
		return pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) error { return RecordConversion(ctx, tx, store, r) })
	}
	for _, path := range []string{"/checkouts/session/", "/%61pi/private/", "/%2e./", "/collections/all/"} {
		bad := want
		bad.OriginalPath = path
		if err := write(a, bad); err == nil {
			t.Fatalf("conversion claimed reserved or invalid path %q", path)
		}
	}
	if err := write(a, want); err != nil {
		t.Fatal(err)
	}
	if err := write(a, want); err != nil {
		t.Fatalf("identical replay: %v", err)
	}
	changed := want
	changed.CollectionID++
	if err := write(a, changed); !errors.Is(err, ErrConversionConflict) {
		t.Fatalf("remapping receipt: %v", err)
	}
	if err := write(b, changed); err != nil {
		t.Fatalf("other store: %v", err)
	}
	changed.SourceID = next
	if err := write(a, changed); err != nil {
		t.Fatalf("replacement source: %v", err)
	}

	rows, err := ExportConversions(ctx, db, a, uuid.Nil, 0)
	if err != nil || len(rows) != 2 {
		t.Fatalf("export: %+v, %v", rows, err)
	}
	if rows[0].SourceID.String() > rows[1].SourceID.String() || !(rows[0] == want && rows[1] == changed || rows[0] == changed && rows[1] == want) {
		t.Fatalf("export rows: %+v", rows)
	}
	tail, err := ExportConversions(ctx, db, a, rows[0].SourceID, rows[0].CategoryID)
	if err != nil || len(tail) != 1 || tail[0] != rows[1] {
		t.Fatalf("resume after first: %+v, %v", tail, err)
	}
	for _, r := range rows {
		if err := write(restored, r); err != nil {
			t.Fatal(err)
		}
	}
	again, err := ExportConversions(ctx, destDB, restored, uuid.Nil, 0)
	if err != nil || len(again) != 2 || again[0] != rows[0] || again[1] != rows[1] {
		t.Fatalf("restored rows: %+v, %v", again, err)
	}
}
