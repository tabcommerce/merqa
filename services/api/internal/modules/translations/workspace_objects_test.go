package translations

import (
	"log/slog"
	"testing"

	"github.com/jackc/pgx/v5"
	"tabcommerce.io/api/internal/modules/audit"
	"tabcommerce.io/platform/pgtest"
)

func TestWorkspaceObjectsReadWriteAndImport(t *testing.T) {
	db := pgtest.Pool(t)
	store := pgtest.Store(t, db)
	ctx := t.Context()
	for _, stmt := range []string{
		`INSERT INTO store_runtime(revision,delivered_revision,directory,directory_revision) VALUES(1,1,'{"markets":[{"paths":[{"locale":"fr_FR"}]}]}',1)`,
		`INSERT INTO commerce.content_entries(id,title,slug,kind,status) VALUES(71,'News','news','blog','publish')`,
		`INSERT INTO commerce.content_entries(id,title,slug,kind,blog_id,status) VALUES(72,'Summer','summer','article',71,'publish')`,
		`INSERT INTO commerce.menus(handle,title,items) VALUES('main','Main','[{"id":1,"key":"sale","title":"Sale","kind":"custom","url":"/sale/"}]'),('extra','Extra','[{"id":1,"key":"sale","title":"Extras","kind":"custom","url":"/extras/"}]')`,
		`INSERT INTO commerce.media_files(name,filename,mime_type,alt_text,url) VALUES('Front','front.png','image/png','Mug','/front.png')`,
		`INSERT INTO commerce.products(id,title,slug,product_kind,status) VALUES(91,'Mug','mug','variable','active')`,
		`SELECT commerce.replace_product_options(91,'[{"name":"Size","options":["Small","Large"]}]')`,
		`INSERT INTO commerce.native_field_definitions(owner_type,namespace,key,name,value_type,is_list,public_read,filterable) VALUES ('product','custom','finish','Finish','single_line_text_field',true,true,true)`,
		`INSERT INTO commerce.native_metafield_documents(source_id,owner_type,owner_id,values_json) SELECT store_id,'product',91,'{"custom":{"finish":["Glossy","Glossy"]}}' FROM store_identity`,
	} {
		if _, err := db.Exec(ctx, stmt); err != nil {
			t.Fatal(err)
		}
	}
	s := New(Deps{DB: db, Audit: audit.New(audit.Deps{DB: db, Logger: slog.New(slog.DiscardHandler)})})
	for _, tc := range []struct{ kind, search, field string }{{"post", "Summer", "title"}, {"menu_item", "Sale", "title"}, {"product_option", "Size", "name"}, {"metafield_definition", "Finish", "name"}, {"metafield_value", "Glossy", "label"}, {"product_option_value", "Small", "name"}, {"image", "Front", "alt"}} {
		t.Run(tc.kind, func(t *testing.T) {
			list, err := s.List(ctx, store, tc.kind, "fr_FR", tc.search, 1, 1)
			if err != nil || len(list.Items) != 1 || list.HasMore {
				t.Fatalf("list %+v: %v", list, err)
			}
			id := list.Items[0].ObjectID
			get := func() Translation {
				v, err := s.Get(ctx, store, tc.kind, id, "fr_FR")
				if err != nil {
					t.Fatal(err)
				}
				return v
			}
			before := get()
			translated := "Traduction"
			after, err := s.Save(ctx, audit.Actor{StoreID: store}, tc.kind, id, "fr_FR", before.Version, map[string]*string{tc.field: &translated})
			if err != nil || after.Version == before.Version {
				t.Fatalf("save %+v: %v", after, err)
			}
			if err := pgx.BeginFunc(ctx, db, func(tx pgx.Tx) error {
				return NewWriter(tx).Upsert(ctx, []ImportField{{ObjectType: tc.kind, ObjectID: id, Locale: "fr_FR", Field: tc.field, Source: tc.search, Value: "Importé"}})
			}); err != nil {
				t.Fatal(err)
			}
			for _, f := range get().Fields {
				if f.Field == tc.field && f.Value != nil && *f.Value == "Importé" {
					return
				}
			}
			t.Fatal("imported field missing")
		})
	}
	for _, stmt := range []string{
		"UPDATE commerce.menus SET items='[]' WHERE handle='main'",
		"DELETE FROM commerce.product_options WHERE product_id=91",
		"DELETE FROM commerce.media_files WHERE name='Front'",
		"DELETE FROM commerce.native_field_definitions WHERE key='finish'",
		"DELETE FROM commerce.content_entries WHERE kind='article'",
	} {
		if _, err := db.Exec(ctx, stmt); err != nil {
			t.Fatal(err)
		}
	}
	var remaining int
	if err := db.QueryRow(ctx, "SELECT count(*) FROM commerce.translation_fields WHERE object_type='metafield_value'").Scan(&remaining); err != nil || remaining != 1 {
		t.Fatal(remaining, err)
	}
	if err := db.QueryRow(ctx, "SELECT count(*) FROM commerce.translation_fields WHERE object_type<>'metafield_value'").Scan(&remaining); err != nil || remaining != 0 {
		t.Fatalf("orphaned fields %d: %v", remaining, err)
	}
}
