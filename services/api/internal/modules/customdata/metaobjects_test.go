package customdata

import (
	"context"
	"errors"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"tabcommerce.io/platform/pgtest"
)

func TestMetaobjectWritesReachPublicProjection(t *testing.T) {
	db := pgtest.Pool(t)
	store := pgtest.Store(t, db)
	ctx := t.Context()
	w := Metaobjects{DB: db, Usage: func(_ context.Context, _ pgx.Tx, rows, bytes int64) error {
		if !(rows == 1 && bytes == int64(len(`{"label":"One","memo":"secret"}`)) || rows == 0 && bytes == 0) {
			return errors.New("incorrect charge")
		}
		return nil
	}}
	d, err := w.CreateDefinition(ctx, store, "guide", DefinitionInput{
		Type: "guide", Name: "Guide", StorefrontAccess: "public_read",
		Fields: []Field{{Key: "label", Name: "Label", Public: true, Required: true}, {Key: "memo", Name: "Notes"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	in := EntryInput{DefinitionID: d.ID, DefinitionRevision: d.Revision, Handle: "summer", Status: "active", Set: map[string]string{"label": "One", "memo": "secret"}}
	e, err := w.SaveEntry(ctx, store, "create", in)
	if err != nil || e.ID < 1 || e.Revision != 1 {
		t.Fatalf("create: %+v %v", e, err)
	}
	patch := EntryInput{DefinitionID: d.ID, DefinitionRevision: d.Revision, ID: e.ID, ExpectedRevision: 1, Set: map[string]string{"label": "Two"}}
	// Distinct commands with the same expected version must not both win.
	errs := make(chan error, 2)
	for _, key := range []string{"change-a", "change-b"} {
		go func() { _, err := w.SaveEntry(ctx, store, key, patch); errs <- err }()
	}
	a, b := <-errs, <-errs
	if !(a == nil && errors.Is(b, ErrEditConflict) || b == nil && errors.Is(a, ErrEditConflict)) {
		t.Fatalf("competing edits: %v; %v", a, b)
	}
	replay, err := w.SaveEntry(ctx, store, "create", in)
	if err != nil || replay != e {
		t.Fatalf("lost-response replay: %+v %v", replay, err)
	}
	in.Handle = "different"
	if _, err := w.SaveEntry(ctx, store, "create", in); !errors.Is(err, ErrEditConflict) {
		t.Fatalf("same key, different command: %v", err)
	}
	patch.ExpectedRevision = 2
	patch.Set = nil
	patch.Unset = []string{"label"}
	if _, err := w.SaveEntry(ctx, store, "remove-required", patch); !errors.Is(err, ErrInvalidEntry) {
		t.Fatalf("remove required field: %v", err)
	}
	var fields map[string]string
	if err := db.QueryRow(ctx, `SELECT fields FROM commerce.public_metaobjects WHERE type='guide' AND handle='summer'`).Scan(&fields); err != nil || len(fields) != 1 || fields["label"] != "Two" {
		t.Fatalf("public: %#v %v", fields, err)
	}
	var memo string
	if err := db.QueryRow(ctx, `SELECT values_json->>'memo' FROM commerce.metaobject_entries WHERE id=$1 AND revision=2`, e.ID).Scan(&memo); err != nil || memo != "secret" {
		t.Fatalf("private sibling not preserved: %q %v", memo, err)
	}
	if _, err := db.Exec(ctx, `UPDATE commerce.metaobject_definitions SET revision=revision+1 WHERE id=$1`, d.ID); err != nil {
		t.Fatal(err)
	}
	patch.Unset = nil
	if _, err := w.SaveEntry(ctx, store, "stale-schema", patch); !errors.Is(err, ErrEditConflict) {
		t.Fatalf("stale definition: %v", err)
	}
	_, err = db.Exec(ctx, `DELETE FROM commerce.metaobject_definitions WHERE id=$1`, d.ID)
	var fk *pgconn.PgError
	if !errors.As(err, &fk) || fk.Code != "23503" {
		t.Fatalf("delete nonempty definition: %v", err)
	}
}
