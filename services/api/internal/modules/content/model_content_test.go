package content

import (
	"errors"
	"testing"

	"tabcommerce.io/api/internal/adminerr"
	"tabcommerce.io/api/internal/modules/media"
	"tabcommerce.io/platform/pgtest"
)

func TestAllMediaReferencesBlockDelete(t *testing.T) {
	ctx, db := t.Context(), pgtest.Pool(t)
	store := pgtest.Store(t, db)
	library := media.Library{DB: db}
	exec := func(sql string, args ...any) {
		t.Helper()
		if _, err := db.Exec(ctx, sql, args...); err != nil {
			t.Fatal(err)
		}
	}
	exec(`INSERT INTO commerce.media_files(id,name,mime_type,url) VALUES(42,'Test','image/png','/image');
 INSERT INTO commerce.native_field_definitions(owner_type,namespace,key,name,value_type,is_list) VALUES('shop','custom','logo','Logo','image_reference',false)`)
	for _, pair := range [][2]string{
		{`INSERT INTO themes(id,name,role) VALUES('cccccccc-cccc-cccc-cccc-cccccccccccc','Media','unpublished');
 WITH doc AS (SELECT convert_to('{"current":{"logo":{"kind":"image","id":"42"}}}','UTF8') AS body)
 INSERT INTO theme_blobs(sha256,body) SELECT sha256(body),body FROM doc;
 INSERT INTO theme_files(theme_id,path,sha256,size) SELECT 'cccccccc-cccc-cccc-cccc-cccccccccccc','config/settings_data.json',sha256,octet_length(body) FROM theme_blobs LIMIT 1`, `DELETE FROM themes WHERE name='Media'`},
		{`INSERT INTO commerce.store_settings(checkout_settings) VALUES('{"brand":{"square_logo":"42"}}') ON CONFLICT(singleton) DO UPDATE SET checkout_settings=excluded.checkout_settings`, `UPDATE commerce.store_settings SET checkout_settings='{}'`},
		{`INSERT INTO commerce.metaobject_definitions(id,type,name,cursor_revision) VALUES (27,'merqa_color','Color',gen_random_uuid());
 INSERT INTO commerce.metaobject_entries(id,definition_id,handle,values_json) VALUES(12,27,'blue','{"image_id":"42","hex":"#555555"}')`, `DELETE FROM commerce.metaobject_entries WHERE id=12`},
		{`INSERT INTO commerce.collections(title,mode,image_id) VALUES('Collection','manual',42)`, `DELETE FROM commerce.collections`},
		{`INSERT INTO commerce.product_brands(name,image_id) VALUES('Brand',42)`, `DELETE FROM commerce.product_brands`},
		{`INSERT INTO commerce.content_entries(title,kind,status,image_id) VALUES('Story','article','publish',42)`, `DELETE FROM commerce.content_entries`},
		{`INSERT INTO commerce.native_metafield_documents(source_id,owner_type,owner_id,values_json) VALUES(gen_random_uuid(),'shop',0,'{"custom":{"logo":{"kind":"image","id":"42"}}}')`, `DELETE FROM commerce.native_metafield_documents`},
	} {
		exec(pair[0])
		var refusal *adminerr.Error
		if err := library.Delete(ctx, store, 42, "1"); !errors.As(err, &refusal) || refusal.Status != 409 {
			t.Fatalf("delete with %s: %v", pair[0], err)
		}
		exec(pair[1])
	}
	if err := library.Delete(ctx, store, 42, "1"); err != nil {
		t.Fatal(err)
	}
}
