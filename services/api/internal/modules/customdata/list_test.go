package customdata

import (
	"errors"
	"testing"

	"github.com/google/uuid"
	"tabcommerce.io/api/internal/persistence/postgres/sqlc"
	"tabcommerce.io/platform/pgtest"
)

func TestReferenceCursorBindsTargetAndSnapshot(t *testing.T) {
	scope := listScope{Store: uuid.New(), Schema: 7, Op: "references", TargetKind: "metaobject", TargetID: 42}
	const key = "9223372036854775807:9007199254740993:0"
	const root = "reference-test-key"
	token := *scope.seekCursor(root, key)
	if got, err := scope.seekKey(root, token); got != key || err != nil {
		t.Fatalf("seek key = %q, err = %v", got, err)
	}

	for name, change := range map[string]func(*listScope){
		"store":       func(s *listScope) { s.Store = uuid.New() },
		"schema":      func(s *listScope) { s.Schema++ },
		"operation":   func(s *listScope) { s.Op = "entries/list" },
		"target kind": func(s *listScope) { s.TargetKind = "product" },
		"target ID":   func(s *listScope) { s.TargetID++ },
	} {
		t.Run(name, func(t *testing.T) {
			changed := scope
			change(&changed)
			if _, err := changed.seekKey(root, token); !errors.Is(err, ErrInvalidEntry) {
				t.Fatalf("cursor accepted for a different %s: %v", name, err)
			}
		})
	}
	if _, err := scope.seekKey(root, "1"+token); !errors.Is(err, ErrInvalidEntry) {
		t.Fatalf("modified cursor returned %v", err)
	}
}

func TestProductOptionReferences(t *testing.T) {
	db := pgtest.Pool(t)
	ctx := t.Context()
	scope := listScope{Store: pgtest.Store(t, db), Schema: 1, Op: "references", TargetKind: "metaobject", TargetID: 42}
	if _, err := db.Exec(ctx, `INSERT INTO commerce.metaobject_definitions(id,type,name,cursor_revision) VALUES (33,'color','Color',gen_random_uuid());
 INSERT INTO commerce.metaobject_entries(id,definition_id,handle,status) VALUES (42,33,'blue','active');
 INSERT INTO commerce.products(id,title,slug,product_kind,status) VALUES(1,'A','a','variable','active'),(2,'B','b','variable','draft');
 INSERT INTO commerce.product_options(id,product_id,name,position) VALUES(8,1,'Color',0),(9,2,'Color',0);
 INSERT INTO commerce.product_option_values(option_id,name,position,metaobject_id) VALUES(8,'Blue',0,42),(9,'Blue',0,42)`); err != nil {
		t.Fatal(err)
	}
	w := Metaobjects{DB: db, CursorRoot: "reference-test-key"}
	page := func(after string) CDReferencesResult {
		t.Helper()
		var out CDReferencesResult
		if err := w.listReferences(ctx, sqlc.New(db), scope, listInput{First: 1, After: after}, &out); err != nil {
			t.Fatal(err)
		}
		return out
	}
	a := page("")
	if len(a.Nodes) != 1 || a.Nodes[0].SourceKind != "product" || a.Nodes[0].SourceID != "1" || !a.PageInfo.HasNextPage {
		t.Fatal(a)
	}
	b := page(*a.PageInfo.EndCursor)
	if len(b.Nodes) != 1 || b.Nodes[0].SourceID != "2" || b.PageInfo.HasNextPage {
		t.Fatal(b)
	}
	if _, err := db.Exec(ctx, "UPDATE commerce.product_option_values SET metaobject_id=null WHERE option_id=8"); err != nil {
		t.Fatal(err)
	}
	if p := page(""); len(p.Nodes) != 1 || p.Nodes[0].SourceID != "2" {
		t.Fatal(p)
	}
}
