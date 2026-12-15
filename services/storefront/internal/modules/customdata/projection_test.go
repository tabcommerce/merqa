package customdata

import (
	"errors"
	"slices"
	"testing"

	"github.com/jackc/pgx/v5"

	"tabcommerce.io/platform/pgtest"
	"tabcommerce.io/platform/pgtest/roletest"
)

// A storefront role can read this projection, not the documents behind it.
func TestScopedPublicCustomData(t *testing.T) {
	db := pgtest.Pool(t)
	ctx := t.Context()
	store := pgtest.Store(t, db)
	exec := func(sql string, args ...any) {
		t.Helper()
		if _, err := db.Exec(ctx, sql, args...); err != nil {
			t.Fatal(err)
		}
	}
	exec(`INSERT INTO commerce.metaobject_definitions(id,type,name,storefront_access) VALUES(1,'guide','Guide','public_read')`)
	exec(`INSERT INTO commerce.custom_field_definitions(id,definition_id,key,name,value_type,public) VALUES(1,1,'label','Label','single_line_text_field',true),(2,1,'memo','Memo','single_line_text_field',false)`)
	exec(`INSERT INTO commerce.custom_field_definitions(id,definition_id,key,name,value_type,public) VALUES(3,1,'ref','Target','metaobject_reference',true),(4,1,'bad','Malformed','single_line_text_field',true)`)
	exec(`INSERT INTO commerce.metaobject_entries(id,definition_id,handle,status,values_json) VALUES(1,1,'visible','active','{"label":"one","memo":"private","ref":"2","bad":{"private":"body"},"unknown":"secret"}'),(2,1,'draft','draft','{}')`)
	assertPublic := func(want int) {
		t.Helper()
		rows, err := db.Query(ctx, `SELECT id,fields FROM commerce.public_metaobjects WHERE type='guide'`)
		if err != nil {
			t.Fatal(err)
		}
		defer rows.Close()
		count := 0
		for rows.Next() {
			var id int64
			var fields map[string]string
			if err := rows.Scan(&id, &fields); err != nil {
				t.Fatal(err)
			}
			if id != 1 || len(fields) != 1 || fields["label"] != "one" {
				t.Fatalf("unexpected public entry: %d %#v", id, fields)
			}
			count++
		}
		if rows.Err() != nil || count != want {
			t.Fatalf("read %d public entries, want %d: %v", count, want, rows.Err())
		}
	}
	assertPublic(1)
	role := roletest.Begin(t, db, "../../../../../db/roles/storefront.sql", "p5_cd_")
	if err := role.Run(`SELECT fields FROM commerce.public_metaobjects`); err != nil {
		t.Fatal(err)
	}
	if err := role.Run(`SELECT values_json FROM commerce.metaobject_entries`); !roletest.InsufficientPrivilege(err) {
		t.Fatalf("raw document as storefront: %v", err)
	}
	p := Projection{DB: db}
	item, err := p.ByHandle(ctx, store, "guide", "visible", []string{"memo"})
	if err != nil || len(item.Fields) != 0 {
		t.Fatalf("selected private fields: %+v %v", item, err)
	}
	exec(`UPDATE commerce.metaobject_definitions SET storefront_access='none' WHERE id=1`)
	assertPublic(0)
	if _, err := p.ByHandle(ctx, store, "guide", "visible", []string{"label"}); !errors.Is(err, pgx.ErrNoRows) {
		t.Fatalf("withdrawn lookup: %v", err)
	}
}

func TestReferencePathRechecksVisibilityAtEachHop(t *testing.T) {
	db := pgtest.Pool(t)
	ctx := t.Context()
	store := pgtest.Store(t, db)
	exec := func(stmt string, args ...any) {
		t.Helper()
		if _, err := db.Exec(ctx, stmt, args...); err != nil {
			t.Fatal(err)
		}
	}
	exec(`INSERT INTO commerce.metaobject_definitions(id,type,name,storefront_access) VALUES(1,'guide','Guide','public_read'),(2,'part','Part','public_read'),(3,'alternate','Alternate','public_read')`)
	exec(`INSERT INTO commerce.custom_field_definitions(id,definition_id,key,name,value_type,is_list,public) VALUES(11,1,'parts','Parts','mixed_reference',true,true),(12,2,'guide','Guide','metaobject_reference',false,true),(13,3,'guide','Alternate','metaobject_reference',false,true)`)
	exec(`INSERT INTO commerce.custom_reference_targets VALUES(11,2),(11,3),(12,1),(13,3)`)
	exec(`INSERT INTO commerce.metaobject_entries(id,definition_id,handle,status,values_json) VALUES
		   (1,1,'root','active','{"parts":[{"kind":"metaobject","id":"3"},{"kind":"metaobject","id":"4"},{"kind":"metaobject","id":"5"},{"kind":"metaobject","id":"2"}]}'),
		   (2,2,'last','active','{"guide":{"kind":"metaobject","id":"1"}}'),
		   (3,2,'first','active','{"guide":{"kind":"metaobject","id":"1"}}'),(4,2,'hidden','draft','{}'),
		   (5,3,'alternate','active','{"guide":{"kind":"metaobject","id":"5"}}')`)
	exec(`INSERT INTO commerce.custom_reference_edges VALUES(1,1,11,0,2,3),(1,1,11,1,2,4),(1,1,11,2,3,5),(1,1,11,3,2,2),(2,2,12,0,1,1),(2,3,12,0,1,1),(3,5,13,0,3,5)`)
	parts := ReferenceHop{"guide", "parts"}
	back := ReferenceHop{"part", "guide"}
	p := Projection{DB: db}
	check := func(path []ReferenceHop, want ...int64) {
		t.Helper()
		ids, err := p.ReferencePath(ctx, store, "guide", "root", path)
		if err != nil || !slices.Equal(ids, want) {
			t.Fatalf("path %v: %v %v, want %v", path, ids, err, want)
		}
	}
	check([]ReferenceHop{parts}, 3, 5, 2)
	check([]ReferenceHop{parts, back}, 1)
	check([]ReferenceHop{parts, {"alternate", "guide"}}, 5)
	check([]ReferenceHop{parts, back, parts, back, parts}, 3, 5, 2)
	exec(`UPDATE commerce.custom_field_definitions SET public=false WHERE id=12`)
	check([]ReferenceHop{parts, back})
	exec(`UPDATE commerce.metaobject_definitions SET storefront_access='none' WHERE id=2`)
	check([]ReferenceHop{parts}, 5)
	exec(`UPDATE commerce.metaobject_entries SET values_json='{}' WHERE id=1`)
	check([]ReferenceHop{parts})
	if _, err := p.ReferencePath(ctx, store, "guide", "root", []ReferenceHop{parts, back, parts, back, parts, back}); !errors.Is(err, ErrQueryBudget) {
		t.Fatal("accepted a sixth hop")
	}
	// The page budget counts visible targets, not raw positions, and does not truncate.
	exec(`INSERT INTO commerce.metaobject_entries(id,definition_id,handle,status) SELECT g,3,'target-'||g,CASE WHEN g=150 THEN 'draft' ELSE 'active' END FROM generate_series(100,150) g`)
	exec(`INSERT INTO commerce.metaobject_entries(id,definition_id,handle,status,values_json) SELECT 6,1,'long','active',jsonb_build_object('parts',jsonb_agg(jsonb_build_object('kind','metaobject','id',g::text) ORDER BY g)) FROM generate_series(100,150) g`)
	exec(`INSERT INTO commerce.custom_reference_edges SELECT 1,6,11,g-100,3,g FROM generate_series(100,150) g`)
	ids, err := p.ReferencePath(ctx, store, "guide", "long", []ReferenceHop{parts})
	if err != nil || len(ids) != 50 || ids[0] != 100 || ids[49] != 149 {
		t.Fatalf("visible window: %v %v", ids, err)
	}
	exec(`UPDATE commerce.metaobject_entries SET status='active' WHERE id=150`)
	if _, err := p.ReferencePath(ctx, store, "guide", "long", []ReferenceHop{parts}); !errors.Is(err, ErrQueryBudget) {
		t.Fatalf("over-budget list: %v", err)
	}
	r := roletest.Begin(t, db, "../../../../../db/roles/storefront.sql", "p5_graph_")
	if err := r.Run(`SELECT targets FROM commerce.public_metaobject_edges`); err != nil {
		t.Fatal(err)
	}
	for _, table := range []string{"custom_reference_edges", "custom_reference_targets", "custom_text_index"} {
		if err := r.Run(`SELECT * FROM commerce.` + table); !roletest.InsufficientPrivilege(err) {
			t.Fatalf("raw %s: %v", table, err)
		}
	}
}
