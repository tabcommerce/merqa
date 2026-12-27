package storeexit

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
	"tabcommerce.io/domain/downloads"
	model "tabcommerce.io/domain/reviews"
	"tabcommerce.io/jobs/internal/persistence/postgres/exitrestore"
	"tabcommerce.io/jobs/internal/persistence/postgres/sqlc"
	"tabcommerce.io/platform/assetstore"
	"tabcommerce.io/platform/pgtest"
	"tabcommerce.io/platform/sealedbox"
)

type queryObserver func(string)

func (observe queryObserver) TraceQueryStart(ctx context.Context, _ *pgx.Conn, q pgx.TraceQueryStartData) context.Context {
	observe(q.SQL)
	return ctx
}
func (queryObserver) TraceQueryEnd(context.Context, *pgx.Conn, pgx.TraceQueryEndData) {}

func TestExitBundlePristineRoundTrip(t *testing.T) {
	ctx := t.Context()
	db, target := pgtest.PristinePool(t), pgtest.PristinePool(t)
	a, b, source := pgtest.Store(t, db), uuid.New(), uuid.New()
	exec := func(query string, args ...any) {
		t.Helper()
		if _, err := db.Exec(ctx, query, args...); err != nil {
			t.Fatal(err)
		}
	}
	storageRevision := uuid.New()
	storageKey, err := sealedbox.GenerateKey()
	if err != nil {
		t.Fatal(err)
	}
	credentials, err := assetstore.SealS3Credentials(storageKey.Public(), "roundtrip-access", "roundtrip-secret")
	if err != nil {
		t.Fatal(err)
	}
	exec(`INSERT INTO media_storage_settings(revision,backend,endpoint,region,bucket,public_base_url,path_style,sealed_credentials,sealing_key_id,state) VALUES($1,'s3','https://s3.example','auto','media','https://cdn.example',true,$2,$3,'active')`, storageRevision, credentials, fmt.Sprintf("%x", storageKey.Public().KeyID()))
	generation := uuid.New()
	inputObjects := t.TempDir()
	var ownerKey string
	{
		store := a
		label := "local-A"
		exec(`INSERT INTO commerce.store_settings(id,currency) VALUES (1, 'EUR')`)
		exec(`INSERT INTO commerce.tax_rates(id,rate) VALUES (1, 7.5)`)
		exec(`INSERT INTO commerce.products(id,title,slug,status,product_kind) VALUES (1, 'product', 'product', 'active', 'variable')`)
		exec(`INSERT INTO commerce.product_options(id,product_id,name,position) VALUES (1, 1, 'size',1)`)
		exec(`WITH v AS (INSERT INTO commerce.product_variants(id,product_id,sku) VALUES (1, 1, 'XL') RETURNING id),
 x AS (INSERT INTO commerce.product_option_values(option_id,name,position) VALUES(1,'XL',1) RETURNING id)
 INSERT INTO commerce.variant_option_values SELECT v.id,1,x.id FROM v,x`)
		exec(`INSERT INTO commerce.product_brands(id,name) VALUES (1, 'brand')`)
		exec(`INSERT INTO commerce.product_brand_links(product_id,brand_id) VALUES (1, 1)`)
		exec(`INSERT INTO commerce.product_tags(id,name) VALUES (1, 'tag')`)
		exec(`INSERT INTO commerce.product_tag_links(product_id,tag_id) VALUES (1, 1)`)
		exec(`INSERT INTO commerce.collections(id,mode) VALUES (1, 'manual')`)
		exec(`INSERT INTO commerce.collection_products(collection_id,product_id) VALUES (1, 1)`)
		exec(`INSERT INTO commerce.content_entries(id,kind,status) VALUES (1, 'page', 'publish')`)
		exec(`INSERT INTO commerce.menus(id,items) VALUES (1, '[]')`)
		exec(`INSERT INTO commerce.media_files(id,filename) VALUES (1, 'sample.jpg')`)
		exec(`INSERT INTO commerce.customers(id,first_name) VALUES (1, 'Teresa')`)
		exec(`INSERT INTO commerce.customer_addresses(id,customer_id,city) VALUES (1, 1, 'Paris')`)
		exec(`INSERT INTO commerce.stock_documents(id,kind) VALUES (1, 'purchase_order')`)
		exec(`INSERT INTO commerce.stock_document_lines(document_id,owner_id,ordered_qty) VALUES (1, 1, 10)`)
		exec(`INSERT INTO commerce.orders(id,number,total_amount,order_state,currency,price_decimals,shop_currency,shop_price_decimals,exchange_rate,shop_total_minor,refunded_total)
 VALUES (1, 'Order 1', 12.22,'processing','USD',2,'EUR',2,'2',611,2.50)`)
		exec(`INSERT INTO commerce.order_lines(id,order_id,quantity,unit_price,subtotal_net,total_net,total_tax) VALUES (1, 1, 2, 5.5, 11, 10, 1)`)
		exec(`INSERT INTO commerce.order_shipping_lines(id,order_id,amount) VALUES (1, 1, 1.22)`)
		exec(`INSERT INTO commerce.order_discounts(id,order_id,code,discount_amount,discount_tax) VALUES (1, 1, 'discount', 1, 0.10)`)
		exec(`INSERT INTO commerce.order_fulfillment_plans(order_id,position,line_id,quantity) VALUES (1, 1, 1, 2)`)
		exec(`INSERT INTO commerce.order_fulfillments(id,order_id,status) VALUES ($1, 1, 'fulfilled')`, store)
		exec(`INSERT INTO commerce.order_fulfillment_lines(order_id,fulfillment_id,line_id,quantity,position) VALUES (1,$1,1,1,1)`, store)
		exec(`INSERT INTO commerce.order_returns(id,order_id,status) VALUES ($1, 1, 'received')`, store)
		exec(`INSERT INTO commerce.order_return_lines(order_id,fulfillment_id,return_id,line_id,authorized_qty,received_qty,other_qty) VALUES (1,$1,$1,1,1,1,1)`, store)
		exec(`INSERT INTO commerce.order_refunds(id,order_id,amount,tax_amount) VALUES (1, 1, 2.50,0.25)`)
		exec(`INSERT INTO commerce.order_refund_allocations(id,order_id,refund_id,line_id,quantity,net,tax) VALUES(1,1,1,1,2,2.25,0.25)`)
		exec(`INSERT INTO commerce.order_notes(id,order_id,body) VALUES (1, 1, 'Ready')`)
		exec(`INSERT INTO commerce.stock_locations(location_id,rank) VALUES (7, 1)`)
		exec(`INSERT INTO commerce.stock_owners(owner_id) VALUES (9)`)
		exec(`INSERT INTO commerce.stock_movements(id,owner_id,delta) VALUES (1,9,10)`)
		exec(`DELETE FROM commerce.stock_owners WHERE owner_id=9`)
		exec(`INSERT INTO commerce.stock_owners(owner_id) VALUES (9)`)
		exec(`INSERT INTO commerce.stock_balances(owner_id,location_id,quantity) VALUES (9, 7, 30)`)
		exec(`INSERT INTO commerce.stock_commands(command_id,owner_id,location_id,expected_version,expected_stock,delta,digest,state) VALUES (gen_random_uuid(), 9, 7, gen_random_uuid(), 30, -5, sha256('delta'), 'recount')`)
		exec(`INSERT INTO commerce.discounts(title,method,status,starts_at,definition) VALUES ('Demo','automatic','draft',now(),'{"version":1,"action":{"kind":"free_shipping"}}')`)
		exec(`INSERT INTO commerce.catalog_settings DEFAULT VALUES; INSERT INTO commerce.catalogs VALUES('spring','EUR',2,1,'{}')`)
		exec(`INSERT INTO commerce.products(id,title,slug,status,product_kind) SELECT n,'Item',n::text,'active','simple' FROM generate_series(2,257) n`)
		exec(`INSERT INTO commerce.catalog_prices(catalog_id,sale_item_id,price_minor,compare_at_minor)
			SELECT 'spring',id,1230,1480 FROM commerce.sale_items`)
		// Three breaks per item put the 256-row page boundary inside a ladder.
		exec(`INSERT INTO commerce.catalog_price_tiers(catalog_id,sale_item_id,minimum_quantity,price_minor)
			SELECT 'spring',i.id,t.qty,t.price FROM commerce.sale_items i
			CROSS JOIN (VALUES(3,1175),(10,1050),(20,950)) t(qty,price)`)
		exec(`INSERT INTO commerce.catalog_price_receipts(request_key,intent,response)
			SELECT gen_random_uuid(),sha256(uuid_send(p.price_version)),
				jsonb_build_object('catalog',p.catalog_id,'prices',jsonb_build_array(
					(to_jsonb(p)-'catalog_id')||jsonb_build_object('product_id',i.product_id)))
			FROM commerce.catalog_price_values p JOIN commerce.sale_items i ON i.id=p.sale_item_id`)
		exec(`INSERT INTO commerce.collection_publications(term_id,published) VALUES (17, true)`)
		exec(`INSERT INTO store_payment_connections(provider,live,status) VALUES ('stripe', false, 'disconnected')`)
		exec(`INSERT INTO commerce.price_intervals(concrete_id,market,currency,scale,starts_at,ends_at,tax_basis,unit_minor) VALUES (7, 'primary', 'EUR', 2, now(), now()+interval '1 hour', sha256('tax'), 1200)`)
		capture := uuid.New()
		exec(`INSERT INTO commerce.checkout_attempts(checkout_id,quote_revision,attempt_id,source,generation,woo_site,woo_signer,frozen_quote,inventory_identity,cart_change_id,abandon_at,provider,mode,merchant,connection_generation) VALUES ('cart', 1, 1, 'original', 5, 'https://shop.invalid', sha256(uuid_send($1)), '{"currency":"EUR"}', '{"revision":7}', $2, now(), 'test', 'test', 'original', 1)`, store, capture)
		exec(`INSERT INTO commerce.checkout_commands(checkout_id,quote_revision,attempt_id,command_id,operation,semantic_digest,expected_version,actor) VALUES ('cart', 1, 1, $1, 'prepare', sha256(uuid_send($1)), 1, 'storefront')`, capture)
		exec(`INSERT INTO commerce.payment_captures(id,source,checkout_id,quote_revision,attempt_id,provider,mode,merchant,connection_generation,payment_reference,currency,captured_minor) VALUES ($1::uuid, 'sample', 'cart', 1, 1, 'test', 'test', 'merchant', 1, $1::text, 'EUR', 1200)`, capture)
		exec(`INSERT INTO commerce.payment_refunds(command_id,receipt_id,actor_id,intent_digest,amount_minor,prior_refunded,lines,kind,state,refund_reference) VALUES (gen_random_uuid(), $1, gen_random_uuid(), sha256('intent'), 100, 0, '{}', 'external', 'confirmed', 'refund')`, capture)
		exec(`INSERT INTO feed_id_rules(destination,base,prefix,plugin,evidence,choice,merchant_selected,revision,applied_at,imported_rule,imported_plugin) VALUES ('google', 'sku_or_id', $1, 'merchant', 'merchant', 'known', true, 17, '2026-12-06T09:30:25.123456Z', '{"base":"sku"}', 'woo-product-feed-pro')`, label)
		container, pixel := "GTM-PRIMARY12", "90371"
		exec(`INSERT INTO google_tag_containers(container_id) VALUES ($1)`, container)
		exec(`INSERT INTO site_verification_tags(name,content) VALUES ('google-site-verification', $1)`, container)
		exec(`INSERT INTO meta_conversion_settings(pixel_id,sealed_token,enabled,test_event_code,state,funnel_events) VALUES ($1, convert_to('never-export-meta-token','UTF8'), true, 'NEVER_EXPORT_TEST_CODE', 'active', ARRAY['PageView','AddToCart'])`, pixel)
		exec(`INSERT INTO commerce.metaobject_definitions(id,type,name,storefront_access,revision) VALUES (17, 'guide', 'Guide', 'public_read', 9)`)
		exec(`INSERT INTO commerce.custom_field_definitions(id,definition_id,key,name,value_type,public,required) VALUES (19, 17, 'label', 'Label', 'single_line_text_field', true, true), (23, 17, 'memo', 'Notes', 'single_line_text_field', false, false)`)
		exec(`INSERT INTO commerce.metaobject_entries(id,definition_id,handle,status,values_json,revision) SELECT n, 17, 'guide-'||n, CASE n WHEN 33 THEN 'active' ELSE 'draft' END, jsonb_build_object('memo','<private>','label',$1::text), 11 FROM generate_series(1,33)n`, label)
		exec(`UPDATE commerce.custom_field_definitions SET filterable=true WHERE id=19`)
		exec(`INSERT INTO commerce.custom_text_index(definition_id,entry_id,field_id,value,unique_id) SELECT definition_id, id, 19, values_json->>'label', false FROM commerce.metaobject_entries`)
		exec(`INSERT INTO commerce.custom_field_definitions(id,definition_id,key,name,value_type,public,is_list) VALUES (27, 17, 'related', 'Related', 'metaobject_reference', true, true)`)
		exec(`INSERT INTO commerce.custom_reference_targets(field_id,target_definition_id) VALUES (27, 17)`)
		exec(`UPDATE commerce.metaobject_entries SET values_json=values_json||'{"related":[{"id":"1","kind":"metaobject"},{"id":"33","kind":"metaobject"}]}' WHERE id=33`)
		exec(`INSERT INTO commerce.custom_reference_edges(definition_id,entry_id,field_id,position,target_definition_id,target_id) VALUES (17, 33, 27, 0, 17, 1), (17, 33, 27, 1, 17, 33)`)
		exec(`INSERT INTO commerce.metaobject_entries(id,definition_id,handle,status,revision,deleted_at) VALUES (41, 17, 'gone', 'draft', 12, '2026-10-01T12:34:56.123456Z')`)
		exec(`INSERT INTO commerce.native_field_definitions(id,owner_type,namespace,key,name,value_type,is_list) VALUES (35, 'shop', 'custom', 'label', 'Label', 'single_line_text_field', false)`)
		exec(`INSERT INTO commerce.native_metafield_documents(source_id,id,owner_type,owner_id,values_json,revision) VALUES ($1, 17, 'shop', 0, jsonb_build_object('custom',jsonb_build_object('label',$2::text)), 7), (gen_random_uuid(), 18, 'shop', 0, '{}', 2)`, source, label)
		exec(`INSERT INTO commerce.native_field_definitions(id,owner_type,namespace,key,name,value_type,is_list,public_read,revision,created_at,updated_at) VALUES (36, 'customer', 'custom', 'label', 'Label', 'single_line_text_field', false, true, 4, '2026-10-01T11:00:00Z', '2026-10-02T12:34:56.123456Z')`)
		exec(`INSERT INTO commerce.native_metafield_documents(source_id,id,owner_type,owner_id,values_json,revision) VALUES ($1, 19, 'customer', 9007199254740993, jsonb_build_object('custom',jsonb_build_object('label',$2::text)), 9)`, source, label)
		exec(`INSERT INTO commerce.native_field_definitions(id,owner_type,namespace,key,name,value_type,is_list,public_read,filterable,position)
 VALUES(37,'product','custom','fabric','Fabric','single_line_text_field',true,true,true,2)`)
		exec(`INSERT INTO commerce.native_metafield_documents(id,source_id,owner_type,owner_id,values_json)
 VALUES(20,$1,'product',1,'{"custom":{"fabric":["Silk"]}}')`, store)
		exec(`INSERT INTO commerce.custom_data_commands(operation,idempotency_key,request_digest,result_id,result_revision,expires_at) SELECT 'entry.create', k, sha256('create'), 33, 11, now()+dur FROM (VALUES ('live',interval '1 day'),('expired',interval '-1 day')) v(k,dur)`)
		exec(`INSERT INTO commerce.custom_data_commands(operation,idempotency_key,request_digest,expires_at) VALUES ('metafields.patch', 'erased-command', decode(repeat('00',32),'hex'), now()+interval '1 day')`)
		exec(`INSERT INTO commerce.storefront_redirect_versions(source_id,revision,last_id) VALUES ($1, 15, 99)`, source)
		exec(`INSERT INTO commerce.translation_fields(source_id,object_type,object_id,market_id,locale,field,value,source_digest,revision) VALUES ($1, 'product', 7, '', 'fr_FR', 'title', $2, repeat('c',64), $3)`, source, label, generation)
		exec(`INSERT INTO commerce.storefront_redirects(source_id,id,source_path,target,kind,resource_id) VALUES ($1, 17, '/old', $2, 'manual', 0)`, source, "/"+label)
		upload := uuid.New()
		exec(`INSERT INTO commerce.review_records(source_id,id,product_id,body,rating,author,status) VALUES ($1, 7, 13, $2, 5, 'Buyer', 'approved')`, source, label)

		exec(`INSERT INTO commerce.review_moderation_receipts(source_id,review_id,operation_key,fingerprint,result) VALUES ($1, 7, 'approve', sha256('approve'), '{}')`, source)
		exec(`INSERT INTO commerce.review_media_uploads(source_id,review_id,id,request_id,content_type,body_bytes,source_sha256,reserved_at,expires_at,state,actual_bytes,actual_sha256) VALUES ($1, 7, $2, $2, 'image/png', 30, sha256('staging'), now(), now()+interval '1 minute', 'ready', length($3::text), sha256(convert_to($3,'UTF8')))`, source, upload, label)
		key, err := (model.MediaScope{StoreID: store, SourceID: source, ReviewID: 7, UploadID: upload}).ValidatedKey(sha256.Sum256([]byte(label)))
		if err != nil {
			t.Fatal(err)
		}
		if store == a {
			ownerKey = key
		}
		file := filepath.Join(inputObjects, key)
		if err = os.MkdirAll(filepath.Dir(file), 0700); err != nil {
			t.Fatal(err)
		}
		if err = os.WriteFile(file, []byte(label), 0600); err != nil {
			t.Fatal(err)
		}
		if _, err := db.Exec(ctx, `INSERT INTO commerce.product_feed_id_claims(source_id,rule_key,claim_kind,owner_id,preferred,offer_id) SELECT $1, repeat('a',64), 'item', n, $2::text||n, $2::text||n FROM generate_series(1,257) n`, source, label); err != nil {
			t.Fatal(err)
		}
		if _, err := db.Exec(ctx, `INSERT INTO commerce.conversion_receipts(source_id,category_id,collection_id,original_path) VALUES ($1, 7, 19, $2)`, source, "/"+label+"/"); err != nil {
			t.Fatal(err)
		}
		base := int64(9007199254740993)
		for _, query := range []string{
			`INSERT INTO consent_daily(day,market,shown,accepted,rejected) SELECT date '2026-01-01', lpad(n::text,3,'0'), $1::bigint+n, n, 7 FROM generate_series(0,256) n`,
			`INSERT INTO session_drops(day,sessions) SELECT date '2026-01-01'+n, $1::bigint+n FROM generate_series(0,256) n`,
			`INSERT INTO commerce.analytics_session_buckets(bucket_start,channel,sessions,cart_sessions,checkout_sessions,source,landing,device,country,converted_sessions) SELECT timestamptz '2026-01-02T08:00:00Z', 'social', $1::bigint+n, 42, n,'social.example','/'||n,'tablet','CA',n FROM generate_series(0,256) n`,
		} {
			if _, err := db.Exec(ctx, query, base); err != nil {
				t.Fatal(err)
			}
		}
		wishlist := []int64{91, 7, 42}
		if store == b {
			wishlist = []int64{42, 7}
		}
		if _, err := db.Exec(ctx, `INSERT INTO customer_account_bindings(source_id,customer_id,wishlist) VALUES ($1, 17, $2)`, source, wishlist); err != nil {
			t.Fatal(err)
		}
		if _, err := db.Exec(ctx, `INSERT INTO customer_account_sessions(source_id,customer_id,session_hash,address_hash,expires_at) VALUES ($1, 17, sha256('cookie'), sha256('email'), now()+interval '1 day')`, source); err != nil {
			t.Fatal(err)
		}
		if _, err := db.Exec(ctx, `INSERT INTO commerce.recovery_generations(source_id,id,email,lines,state,version,created_at,mutated_at,expires_at,session_hash,token_hash,token_until) VALUES ($1, $2, $3, '[{"product_id":9007199254740993,"quantity":2}]', 'abandoned', 13, '2026-10-01T12:00:00.123456+05', '2026-10-01T15:15:15.777777+05', now()+interval '2 days', sha256('capture'), sha256('link'), now()+interval '1 day')`, source, generation, label+"@example.test"); err != nil {
			t.Fatal(err)
		}
	}
	t.Run("whole instance preserves populated logical members", func(t *testing.T) {
		t.Setenv("SEALING_KEY", storageKey.Encode())
		t.Setenv("PAYMENTS_SEALING_KEY", "")
		meta, err := ExportEnvironment("whole", "")
		if err != nil {
			t.Fatal(err)
		}
		full := WithExportMetadata(WithInstance(t.Context()), meta)
		t.Setenv("ASSETS_DIR", filepath.Join(t.TempDir(), "assets"))
		file, err := downloads.SaveAttachment(ctx, db, 1, "staff", downloads.AttachmentChange{Key: uuid.New(), Action: "upload", Filename: "spec.pdf", Body: []byte("%PDF-1.7\nproof\n%%EOF")})
		if err != nil {
			t.Fatal(err)
		}
		defer exec("DELETE FROM commerce.order_attachments WHERE id=$1", file.ID)
		original, err := WriteBundle(full, db, a, t.TempDir(), privateReviewDir(inputObjects))
		if err != nil {
			t.Fatal(err)
		}
		manifest := func(b Bundle) bundleManifest {
			raw, err := os.ReadFile(filepath.Join(b.Directory, "manifest.json"))
			if err != nil {
				t.Fatal(err)
			}
			var m bundleManifest
			if err = json.Unmarshal(raw, &m); err != nil {
				t.Fatal(err)
			}
			return m
		}
		m := manifest(original)
		// The outer store archive carries private media alongside the logical bundle.
		if len(m.Media) != 1 || !strings.HasPrefix(m.Media[0].ArchivePath(), "private/downloads/") {
			t.Fatal(m.Media)
		}
		var payload bytes.Buffer
		lib := Library{}
		if err = lib.CopyVerified(ctx, a, m.Media[0], &payload); err != nil {
			t.Fatal(err)
		}
		dir := filepath.Join(original.Directory, "library")
		if err = os.Mkdir(dir, 0700); err != nil {
			t.Fatal(err)
		}
		if err = os.WriteFile(filepath.Join(dir, "0"), payload.Bytes(), 0600); err != nil {
			t.Fatal(err)
		}
		dst := pgtest.PristinePool(t)
		t.Setenv("ASSETS_DIR", filepath.Join(t.TempDir(), "assets"))
		t.Run("reject altered shop refund even with matching digests", func(t *testing.T) {
			bad := manifest(original)
			for i := range bad.Members {
				member := &bad.Members[i]
				if member.Name != "native-commerce.json" {
					continue
				}
				if len(member.Parts) != 1 {
					t.Fatal("expected a single volume in this fixture")
				}
				path := filepath.Join(original.Directory, member.Parts[0].Name)
				body, err := os.ReadFile(path)
				if err != nil {
					t.Fatal(err)
				}
				changed := bytes.Replace(body, []byte(`"shop_net_minor":113`), []byte(`"shop_net_minor":999`), 1)
				if bytes.Equal(body, changed) {
					t.Fatal("missing accounting refund in fixture")
				}
				member.SHA256 = digest(changed)
				member.Parts[0].SHA256, bad.Digests[member.Name] = member.SHA256, member.SHA256
				raw, err := json.Marshal(bad)
				if err != nil {
					t.Fatal(err)
				}
				write := func(file string, content []byte) {
					t.Helper()
					if err := os.WriteFile(file, content, 0600); err != nil {
						t.Fatal(err)
					}
				}
				metaPath := filepath.Join(original.Directory, "manifest.json")
				meta, err := os.ReadFile(metaPath)
				if err != nil {
					t.Fatal(err)
				}
				defer write(path, body)
				defer write(metaPath, meta)
				write(path, changed)
				write(metaPath, raw)
				err = RestoreBundle(WithRestoreKeys(full, storageKey, storageKey.Public()), dst, a,
					Bundle{original.Directory, digest(raw)}, filepath.Join(t.TempDir(), "rejected"))
				var problem *MemberError
				if !errors.As(err, &problem) || problem.Member != member.Name || !strings.Contains(problem.Reason, "read back differently") {
					t.Fatalf("expected the accounting read-back check to reject a changed posting: %v", err)
				}
				return
			}
			t.Fatal("missing native commerce member")
		})
		objects := filepath.Join(t.TempDir(), "restored")
		if err = RestoreBundle(WithRestoreKeys(full, storageKey, storageKey.Public()), dst, a, original, objects); err != nil {
			t.Fatal(err)
		}
		restored, err := os.ReadFile(filepath.Join(objects, "library", "0"))
		if err != nil {
			t.Fatal(err)
		}
		if err = lib.Install(ctx, a, m.Media[0], restored); err != nil {
			t.Fatal(err)
		}
		if err = lib.CopyVerified(ctx, a, m.Media[0], io.Discard); err != nil {
			t.Fatal(err)
		}
		history, err := downloads.Attachments(ctx, dst, 1, false)
		if err != nil || len(history) != 1 || history[0] != file {
			t.Fatalf("restored order attachment: %v %v", history, err)
		}
		after, err := writeBundle(full, dst, a, t.TempDir(), m.PartBytes, m.Cutoff, privateReviewDir(objects), offlineThemeSource(objects))
		if err != nil {
			t.Fatal(err)
		}
		fresh := manifest(after)
		for name, sum := range m.Digests {
			if fresh.Digests[name] != sum {
				t.Errorf("restored member changed: %s", name)
			}
		}
	})
	export := func(db *pgxpool.Pool) (Bundle, []byte) {
		t.Helper()
		bundle, err := writeBundle(ctx, db, a, t.TempDir(), 4096, time.Time{}, privateReviewDir(inputObjects))
		if err != nil {
			t.Fatal(err)
		}
		manifest, err := os.ReadFile(filepath.Join(bundle.Directory, "manifest.json"))
		if err != nil {
			t.Fatal(err)
		}
		if fmt.Sprintf("%x", sha256.Sum256(manifest)) != bundle.ManifestSHA256 {
			t.Fatal("wrong manifest receipt")
		}
		return bundle, manifest
	}
	// Commit two related edits on another connection exactly between the
	// member reads. READ COMMITTED would splice the second edit into the bundle.
	changedSource := false
	cfg := db.Config()
	cfg.ConnConfig.Tracer = queryObserver(func(query string) {
		if changedSource || !strings.Contains(query, "FROM commerce.product_feed_id_claims") {
			return
		}
		changedSource = true
		err := pgx.BeginFunc(ctx, db, func(tx pgx.Tx) error {
			if _, err := tx.Exec(ctx, `UPDATE commerce.conversion_receipts SET original_path='/updated/'`); err != nil {
				return err
			}
			_, err := tx.Exec(ctx, `UPDATE commerce.product_feed_id_claims SET preferred='updated', offer_id='updated' WHERE owner_id=257`)
			return err
		})
		if err != nil {
			t.Fatal(err)
		}
	})
	snapshot, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer snapshot.Close()
	bundle, raw := export(snapshot)
	if !changedSource {
		t.Fatal("concurrent edit not exercised")
	}
	var m bundleManifest
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatal(err)
	}
	if m.Cutoff.IsZero() || m.Cutoff.Location() != time.UTC || m.Cutoff.Nanosecond()%1000 != 0 {
		t.Fatal("missing canonical PG snapshot cutoff")
	}
	wantRows := map[string]int64{"conversion-receipts.json": 1, "feed-identifiers.json": 257, "customer-accounts.json": 1, "checkout-recovery.json": 1, "analytics.json": 3 * 257}
	wantRows["migrator-receipts.json"] = 0
	wantRows["storefront-redirects.json"] = 2
	wantRows["shipping-labels.json"] = 0
	wantRows["shipping-connections.json"] = 0
	wantRows["forms.json"] = 0
	wantRows["form-submissions.json"] = 0
	wantRows["marketing-subscriptions.json"] = 0
	wantRows["klaviyo-settings.json"] = 0
	wantRows["inventory.json"] = 5
	wantRows["native-commerce.json"] = 33 + 256
	wantRows["discounts.json"] = 1
	wantRows["discount-codes.json"] = 0
	wantRows["discount-usage.json"] = 0
	wantRows["discount-redemptions.json"] = 0
	wantRows["order-discount-allocations.json"] = 0
	wantRows["catalogs.json"] = 3 + 257*(1+1+3+1) // settings, catalog, publication, then items, prices, tiers and receipts
	wantRows["price-history.json"] = 1
	wantRows["payments.json"] = 5
	wantRows["payment-reconciliation-findings.json"] = 0
	wantRows["reviews.zip"] = 3
	wantRows["translations.zip"] = 1
	wantRows["custom-data.json"] = 47
	wantRows["saved-themes.zip"] = 0
	wantRows["feed-rules.json"] = 1
	wantRows["tracking-settings.json"] = 3
	wantRows["media-storage.json"] = 1
	if ownerKey == "" {
		t.Fatal("missing fixture media")
	}
	if len(m.Members) != len(wantRows) {
		t.Fatalf("missing or incorrect exit member (got %d members)", len(m.Members))
	}
	for _, member := range m.Members {
		if member.Name == "feed-identifiers.json" && len(member.Parts) < 2 {
			t.Fatal("missing second feed identifiers page")
		}
		if member.Name == "installation-identities.json" || member.Name == "app-data.json" {
			t.Fatalf("export contains retired member %s", member.Name)
		}
		if n, ok := wantRows[member.Name]; !ok || member.Rows != n {
			t.Fatalf("unexpected member %s: %d rows", member.Name, member.Rows)
		}
		delete(wantRows, member.Name)
		var joined []byte
		for _, part := range member.Parts {
			data, err := os.ReadFile(filepath.Join(bundle.Directory, part.Name))
			if err != nil {
				t.Fatal(err)
			}
			if int64(len(data)) != part.Bytes || fmt.Sprintf("%x", sha256.Sum256(data)) != part.SHA256 {
				t.Fatal("bad volume receipt")
			}
			joined = append(joined, data...)
		}
		if digest(joined) != member.SHA256 || int64(len(joined)) != member.Bytes {
			t.Fatal("wrong member digest", member.Name)
		}
		if strings.HasSuffix(member.Name, ".zip") {
			z, err := zip.NewReader(bytes.NewReader(joined), int64(len(joined)))
			if err != nil {
				t.Fatal(err)
			}
			if member.Name == "reviews.zip" && (len(z.File) != 3 || z.File[0].Name != "reviews.json" || z.File[1].Name != "reviews.csv" || !strings.HasPrefix(z.File[2].Name, "media/")) {
				t.Fatal("missing review metadata or media")
			}
			if member.Name == "translations.zip" && (len(z.File) != 1 || z.File[0].Name != "fields.ndjson") {
				t.Fatal("missing translation fields")
			}
			joined = nil
			for _, entry := range z.File {
				r, err := entry.Open()
				if err != nil {
					t.Fatal(err)
				}
				body, err := io.ReadAll(r)
				r.Close()
				if err != nil {
					t.Fatal(err)
				}
				joined = append(joined, body...)
			}
		} else if !json.Valid(joined) {
			t.Fatal("invalid JSON member", member.Name)
		}
		if bytes.Contains(joined, []byte("private-B")) || bytes.Contains(joined, []byte(b.String())) {
			t.Fatal("wrong tenant, format or member digest", member.Name)
		}
		if member.Name == "payments.json" {
			for _, hidden := range []string{"command_id", "intent_digest", "dispatch_started", "state_hash", "session_hash", "woo_signer"} {
				if bytes.Contains(joined, []byte(hidden)) {
					t.Fatalf("payment capability field in archive: %s", hidden)
				}
			}
		}
		if member.Name == "tracking-settings.json" {
			for _, omitted := range []string{"sealed_token", "test_event_code", "GTM-OTHER349", "48192"} {
				if bytes.Contains(joined, []byte(omitted)) {
					t.Fatalf("archive leaked tracking field or value %q", omitted)
				}
			}
		}
		if member.Name == "analytics.json" {
			var sections map[string][]json.RawMessage
			if err := json.Unmarshal(joined, &sections); err != nil || len(sections) != 3 || len(sections["consent_counts"]) != 257 || len(sections["undelivered_counts"]) != 257 || len(sections["session_buckets"]) != 257 {
				t.Fatal("missing analytics section or page")
			}
		}
		if member.Name == "checkout-recovery.json" {
			for _, key := range []string{"session_hash", "token_hash", "token_until", "attempt_id", "lease_until"} {
				if bytes.Contains(joined, []byte(key)) {
					t.Fatal("live capability in archive", key)
				}
			}
		}
	}
	objects := filepath.Join(t.TempDir(), "objects")
	restore := func(store uuid.UUID, b Bundle) error { return RestoreBundle(ctx, target, store, b, objects) }
	assertEmpty := func() {
		t.Helper()
		if _, err := os.Lstat(objects); !os.IsNotExist(err) {
			t.Fatalf("bad bundle left object generation: %v", err)
		}
		var n int
		if err := target.QueryRow(ctx, `SELECT count(*) FROM stores`).Scan(&n); err != nil || n != 0 {
			t.Fatalf("bad bundle published: stores=%d err=%v", n, err)
		}
	}
	if err := restore(b, bundle); err == nil {
		t.Fatal("accepted foreign manifest")
	}
	assertEmpty()
	if _, err := target.Exec(ctx, `INSERT INTO stores(name) VALUES('existing owner')`); err != nil {
		t.Fatal(err)
	}
	if err := restore(a, bundle); err == nil {
		t.Fatal("restored into a different owner's nonempty target")
	}
	if _, err := target.Exec(ctx, `TRUNCATE stores,edge_cache_state CASCADE`); err != nil {
		t.Fatal(err)
	}
	assertEmpty()
	// Fail at COMMIT, after the media and all member hashes were verified.
	if _, err := target.Exec(ctx, `CREATE FUNCTION reject_exit_commit() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN RAISE EXCEPTION 'rejected exit commit'; END $$; CREATE CONSTRAINT TRIGGER reject_exit_commit AFTER INSERT ON stores DEFERRABLE INITIALLY DEFERRED FOR EACH ROW EXECUTE FUNCTION reject_exit_commit()`); err != nil {
		t.Fatal(err)
	}
	if err := restore(a, bundle); err == nil || !strings.Contains(err.Error(), "rejected exit commit") {
		t.Fatalf("deferred failure did not reach commit: %v", err)
	}
	assertEmpty()
	if _, err := target.Exec(ctx, `DROP TRIGGER reject_exit_commit ON stores; DROP FUNCTION reject_exit_commit()`); err != nil {
		t.Fatal(err)
	}
	// Re-sign these malformed fixtures so the manifest checksum alone cannot
	// make the test pass. A late row-count error must undo earlier insertions.
	for name, mutate := range map[string]func(*bundleManifest){
		"version":                func(m *bundleManifest) { m.Format = "unknown" },
		"missing member":         func(m *bundleManifest) { m.Members = m.Members[:1] },
		"duplicate member":       func(m *bundleManifest) { m.Members[1] = m.Members[0] },
		"path":                   func(m *bundleManifest) { m.Members[0].Parts[0].Name = "../feed-identifiers.json" },
		"row count":              func(m *bundleManifest) { m.Members[1].Rows++ },
		"analytics count":        func(m *bundleManifest) { m.Members[4].Rows-- },
		"review source mismatch": func(m *bundleManifest) { m.ReviewSources = digest(b[:]) },
		"review count":           func(m *bundleManifest) { m.Members[len(m.Members)-1].Rows-- },
		"expired App receipt":    func(m *bundleManifest) { m.Cutoff = m.Cutoff.Add(48 * time.Hour) },
		"zero cutoff":            func(m *bundleManifest) { m.Cutoff = time.Time{} },
		"nanosecond cutoff":      func(m *bundleManifest) { m.Cutoff = m.Cutoff.Add(time.Nanosecond) },
		"volume size":            func(m *bundleManifest) { m.PartBytes++ },
	} {
		t.Run(name, func(t *testing.T) {
			var bad bundleManifest
			if err := json.Unmarshal(raw, &bad); err != nil {
				t.Fatal(err)
			}
			mutate(&bad)
			data, err := json.Marshal(bad)
			if err != nil {
				t.Fatal(err)
			}
			if err = os.WriteFile(filepath.Join(bundle.Directory, "manifest.json"), data, 0600); err != nil {
				t.Fatal(err)
			}
			if err := restore(a, Bundle{bundle.Directory, digest(data)}); err == nil {
				t.Fatal("malformed bundle published")
			}
			assertEmpty()
		})
	}
	for _, change := range []struct {
		name   string
		member int
		to     uuid.UUID
	}{
		{"retired store key in recovery row", 3, b},
	} {
		t.Run(change.name+" with matching checksums", func(t *testing.T) {
			var bad bundleManifest
			if err := json.Unmarshal(raw, &bad); err != nil {
				t.Fatal(err)
			}
			member := &bad.Members[change.member]
			part := &member.Parts[0]
			path := filepath.Join(bundle.Directory, part.Name)
			original, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			foreign := bytes.Replace(original, []byte(`"source_id":`), []byte(`"store_id":"`+change.to.String()+`","source_id":`), 1)
			if bytes.Equal(foreign, original) {
				t.Fatal("fixture did not change")
			}
			if err = os.WriteFile(path, foreign, 0600); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() {
				if err := os.WriteFile(path, original, 0600); err != nil {
					t.Error(err)
				}
			})
			member.SHA256 = digest(foreign)
			part.SHA256 = member.SHA256
			member.Bytes = int64(len(foreign))
			part.Bytes = member.Bytes
			data, err := json.Marshal(bad)
			if err != nil {
				t.Fatal(err)
			}
			if err = os.WriteFile(filepath.Join(bundle.Directory, "manifest.json"), data, 0600); err != nil {
				t.Fatal(err)
			}
			if err := restore(a, Bundle{bundle.Directory, digest(data)}); err == nil {
				t.Fatal("foreign row accepted")
			}
			assertEmpty()
		})
	}
	if err := os.WriteFile(filepath.Join(bundle.Directory, "manifest.json"), raw, 0600); err != nil {
		t.Fatal(err)
	}
	extra := filepath.Join(bundle.Directory, "unexpected")
	if err := os.WriteFile(extra, []byte("extra"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := restore(a, bundle); err == nil {
		t.Fatal("extra object accepted")
	}
	assertEmpty()
	if err := os.Remove(extra); err != nil {
		t.Fatal(err)
	}
	last := m.Members[1].Parts[len(m.Members[1].Parts)-1]
	path := filepath.Join(bundle.Directory, last.Name)
	old, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	changed := bytes.Clone(old)
	changed[0] ^= 1
	if err = os.WriteFile(path, changed, 0600); err != nil {
		t.Fatal(err)
	}
	if err := restore(a, bundle); err == nil {
		t.Fatal("accepted modified final part")
	}
	assertEmpty()
	if err = os.WriteFile(path, old, 0600); err != nil {
		t.Fatal(err)
	}
	if err := restore(a, bundle); err != nil {
		t.Fatal(err)
	}
	var moneyFacts bool
	if err := target.QueryRow(ctx, `SELECT o.shop_total_minor=611 AND o.shop_refunded_minor=125
		AND l.shop_unit_price_minor=275 AND l.shop_subtotal_net_minor=550 AND l.shop_total_net_minor=500 AND l.shop_total_tax_minor=50
		AND s.shop_amount_minor=61 AND d.shop_discount_minor=50 AND d.shop_discount_tax_minor=5
		AND r.shop_amount_minor=125 AND r.shop_tax_minor=13 AND a.shop_net_minor=113 AND a.shop_tax_minor=13 AND a.cancelled_qty=1 AND a.matched_return_qty=1
		FROM commerce.orders o JOIN commerce.order_lines l ON l.order_id=o.id
		JOIN commerce.order_shipping_lines s ON s.order_id=o.id JOIN commerce.order_discounts d ON d.order_id=o.id
		JOIN commerce.order_refunds r ON r.order_id=o.id JOIN commerce.order_refund_allocations a ON a.refund_id=r.id
		WHERE o.id=1`).Scan(&moneyFacts); err != nil || !moneyFacts {
		t.Fatalf("restored order lost its frozen component amounts: %v", err)
	}
	var catalogFacts bool
	if err := target.QueryRow(ctx, `SELECT count(*)=257 AND count(DISTINCT p.sale_item_id)=257
		FROM commerce.catalog_price_values p JOIN commerce.catalog_price_receipts r
		ON r.response#>>'{prices,0,price_version}'=p.price_version::text
		WHERE p.price='12.30' AND p.compare_at_price='14.80'
			AND p.quantity_prices='[{"minimum_quantity":3,"price":"11.75"},{"minimum_quantity":10,"price":"10.50"},{"minimum_quantity":20,"price":"9.50"}]'::jsonb
			AND r.intent=sha256(uuid_send(p.price_version))
			AND r.response->>'catalog'='spring'
			AND r.response#>>'{prices,0,sale_item_id}'=p.sale_item_id::text
			AND r.response#>'{prices,0,quantity_prices}'=p.quantity_prices`).Scan(&catalogFacts); err != nil || !catalogFacts {
		t.Fatalf("catalog tiers or price command receipts changed across pages: %v", err)
	}
	var historicalOnly bool
	if err := target.QueryRow(ctx, `SELECT count(*)=5 AND NOT EXISTS (SELECT FROM commerce.checkout_attempts)
	    AND NOT EXISTS (SELECT FROM commerce.checkout_commands)
	    AND NOT EXISTS (SELECT FROM commerce.payment_captures)
	    AND NOT EXISTS (SELECT FROM commerce.payment_refunds)
	    AND NOT EXISTS (SELECT FROM store_payment_connections)
	    AND NOT EXISTS (SELECT FROM commerce.payment_grants)
	    AND NOT EXISTS (SELECT FROM commerce.payment_outbox)
	    FROM exit_payment_facts`).Scan(&historicalOnly); err != nil || !historicalOnly {
		t.Fatalf("payment restore did not isolate historical facts: %v, %v", historicalOnly, err)
	}
	var restoredSealed []byte
	if err := target.QueryRow(ctx, `SELECT sealed_credentials FROM media_storage_settings WHERE revision=$1`, storageRevision).Scan(&restoredSealed); err != nil {
		t.Fatal(err)
	}
	restored, err := storageKey.Open(restoredSealed)
	if err != nil || string(restored) != `["roundtrip-access","roundtrip-secret"]` {
		t.Fatal("sealed storage credentials did not round-trip")
	}
	var safeTracking bool
	if err := target.QueryRow(ctx, `SELECT EXISTS (SELECT FROM meta_conversion_settings WHERE pixel_id='90371'
		AND sealed_token=''::bytea AND test_event_code='' AND NOT enabled AND state='needs_token' AND funnel_events=ARRAY['PageView','AddToCart'])
		AND EXISTS (SELECT FROM google_tag_containers WHERE container_id='GTM-PRIMARY12')
		AND EXISTS (SELECT FROM site_verification_tags WHERE name='google-site-verification' AND content='GTM-PRIMARY12')`).Scan(&safeTracking); err != nil || !safeTracking {
		t.Fatalf("tracking settings were not restored without authority: %v, %v", safeTracking, err)
	}
	if body, err := os.ReadFile(filepath.Join(objects, ownerKey)); err != nil || string(body) != "local-A" {
		t.Fatal("wrong restored private bytes", err)
	}
	var customFacts bool
	if err := target.QueryRow(ctx, `SELECT EXISTS(SELECT FROM commerce.metafield_filter_values f JOIN commerce.native_field_definitions d ON d.id=f.definition_id
 WHERE f.definition_id=37 AND f.product_id=1 AND f.variant_id=0 AND f.value_text='Silk' AND d.position=2)`).Scan(&customFacts); err != nil || !customFacts {
		t.Fatalf("restored filter and specification position: %v", err)
	}
	if err := target.QueryRow(ctx, `SELECT e.values_json->>'memo'='<private>' AND p.fields='{"label":"local-A"}' AND c.result_revision=e.revision AND NOT EXISTS(SELECT FROM commerce.custom_data_commands WHERE idempotency_key='expired') AND (SELECT count(*) FROM commerce.public_metaobjects)=1 FROM commerce.metaobject_entries e JOIN commerce.public_metaobjects p USING(id) JOIN commerce.custom_data_commands c ON c.result_id=e.id WHERE e.id=33 AND c.idempotency_key='live'`).Scan(&customFacts); err != nil || !customFacts {
		t.Fatalf("restored Custom Data lost facts or published private values: %v", err)
	}
	if err := target.QueryRow(ctx, `SELECT result_id=0 AND result_revision=0 AND result_json IS NULL AND request_digest=decode(repeat('00',32),'hex')
		FROM commerce.custom_data_commands WHERE operation='metafields.patch' AND idempotency_key='erased-command'`).Scan(&customFacts); err != nil || !customFacts {
		t.Fatalf("restored denial marker was missing or retained erased data: %v", err)
	}
	if err := target.QueryRow(ctx, `SELECT targets=ARRAY[33]::bigint[] AND (SELECT count(*) FROM commerce.custom_reference_edges)=2 AND (SELECT count(*) FROM commerce.custom_text_index WHERE field_id=19 AND value='local-A')=33 AND (SELECT deleted_at='2026-10-01T12:34:56.123456Z' FROM commerce.metaobject_entries WHERE id=41) FROM commerce.public_metaobject_edges WHERE entry_id=33 AND key='related'`).Scan(&customFacts); err != nil || !customFacts {
		t.Fatalf("restored Custom Data lost references, declared search index or tombstone: %v", err)
	}
	if err := target.QueryRow(ctx, `SELECT count(*)=4 AND bool_or(source_id=$1 AND id=17 AND revision=7 AND values_json #>> '{custom,label}'='local-A') AND bool_or(source_id<>$1 AND id=18 AND revision=2)
		AND bool_or(source_id=$1 AND id=19 AND owner_type='customer' AND owner_id=9007199254740993 AND revision=9 AND values_json #>> '{custom,label}'='local-A')
		FROM commerce.native_metafield_documents`, source).Scan(&customFacts); err != nil || !customFacts {
		t.Fatalf("native custom data lost source identity: %v", err)
	}
	if err := target.QueryRow(ctx, `SELECT owner_type='customer' AND public_read AND revision=4 AND created_at='2026-10-01T11:00:00Z' AND updated_at='2026-10-02T12:34:56.123456Z'
		FROM commerce.native_field_definitions WHERE id=36`).Scan(&customFacts); err != nil || !customFacts {
		t.Fatalf("restored native field lost its visibility, revision or timestamps: matched=%t, %v", customFacts, err)
	}
	for seq, max := range map[string]int64{"commerce.discounts_id_seq": 1, "commerce.metaobject_definitions_id_seq": 17, "commerce.custom_field_definitions_id_seq": 36, "commerce.metaobject_entries_id_seq": 41, "commerce.native_metafield_documents_id_seq": 19} {
		var next int64
		if err := target.QueryRow(ctx, `SELECT nextval($1::regclass)`, seq).Scan(&next); err != nil || next <= max {
			t.Fatalf("restored identity allocator %s reused an ID: %d, %v", seq, next, err)
		}
	}
	var usedRows, usedBytes int64
	if err := target.QueryRow(ctx, `SELECT used_rows,used_bytes FROM commerce.extension_usage`).Scan(&usedRows, &usedBytes); err != nil || usedRows != 37 || usedBytes != int64(len(`{"custom":{"fabric":["Silk"]}}`)+2*len(`{"custom":{"label":"local-A"}}`)+len(`{}`)+33*len(`{"label":"local-A","memo":"\u003cprivate\u003e"}`)+len(`,"related":[{"id":"1","kind":"metaobject"},{"id":"33","kind":"metaobject"}]`)) {
		t.Fatalf("restored combined extension allocation: %d rows, %d bytes, %v", usedRows, usedBytes, err)
	}
	var reviewFacts bool
	if err := target.QueryRow(ctx, `SELECT allocated_bytes=7 AND t.value='local-A' AND t.revision=$2 FROM merchant_media_usage u JOIN commerce.translation_fields t ON true WHERE t.source_id=$1 AND t.object_id=7`, source, generation).Scan(&reviewFacts); err != nil || !reviewFacts {
		t.Fatal("wrong restored usage or translation", err)
	}
	var analyticFacts bool
	if err := target.QueryRow(ctx, `SELECT c.shown=9007199254741249 AND c.accepted=256 AND c.rejected=7 AND d.sessions=c.shown AND s.sessions=c.shown AND s.cart_sessions=42 AND s.checkout_sessions=256 FROM consent_daily c JOIN session_drops d ON true JOIN commerce.analytics_session_buckets s ON true WHERE c.day=date '2026-01-01' AND c.market='256' AND d.day=date '2026-01-01'+256 AND s.bucket_start=timestamptz '2026-01-02T08:00:00Z' AND s.channel='social' AND s.source='social.example' AND s.landing='/256' AND s.device='tablet' AND s.country='CA' AND s.converted_sessions=256`).Scan(&analyticFacts); err != nil || !analyticFacts {
		t.Fatalf("lost analytics counts at page boundary: %v", err)
	}
	var offer, pathValue string
	if err := target.QueryRow(ctx, `SELECT r.target FROM commerce.storefront_redirects r JOIN commerce.storefront_redirect_versions v USING(source_id) WHERE r.source_id=$1 AND r.id=17 AND v.revision=15 AND v.last_id=99`, source).Scan(&pathValue); err != nil || pathValue != "/local-A" {
		t.Fatalf("wrong restored redirect or high-water mark: %q %v", pathValue, err)
	}
	if err := target.QueryRow(ctx, `SELECT f.offer_id,c.original_path FROM commerce.product_feed_id_claims f JOIN commerce.conversion_receipts c USING(source_id) WHERE f.owner_id=257 AND c.category_id=7`).Scan(&offer, &pathValue); err != nil || offer != "local-A257" || pathValue != "/local-A/" {
		t.Fatalf("wrong restored facts: %q %q %v", offer, pathValue, err)
	}
	var facts bool
	if err := target.QueryRow(ctx, `SELECT w.wishlist=ARRAY[91,7,42]::bigint[] AND g.email='local-A@example.test' AND g.lines='[{"product_id":9007199254740993,"quantity":2}]'::jsonb AND g.state='abandoned' AND g.version=13 AND g.mutated_at='2026-10-01T10:15:15.777777Z'::timestamptz AND g.session_hash IS NULL AND g.token_hash IS NULL AND g.token_until IS NULL AND g.attempt_id IS NULL AND g.lease_until IS NULL AND NOT EXISTS(SELECT FROM customer_account_sessions) AND NOT EXISTS(SELECT FROM commerce.recovery_sessions) AND NOT EXISTS(SELECT FROM customer_signin_codes) AND NOT EXISTS(SELECT FROM notification_deliveries) FROM customer_account_bindings w JOIN commerce.recovery_generations g USING(source_id) WHERE w.customer_id=17 AND g.id=$1`, generation).Scan(&facts); err != nil || !facts {
		t.Fatalf("restored credential or lost account/recovery facts: %v", err)
	}
	replayed, err := ReexportRestoredBundle(ctx, target, a, t.TempDir(), bundle, objects)
	if err != nil || replayed.ManifestSHA256 != bundle.ManifestSHA256 {
		t.Fatalf("restored PG did not reproduce source manifest: %v", err)
	}
	if err := RestoreBundle(ctx, target, a, bundle, filepath.Join(t.TempDir(), "fresh")); err == nil {
		t.Fatal("overwrote an existing store")
	}
	if _, err := target.Exec(ctx, `DELETE FROM commerce.conversion_receipts`); err != nil {
		t.Fatal(err)
	}
	dest := t.TempDir()
	if _, err := ReexportRestoredBundle(ctx, target, a, dest, bundle, objects); err == nil {
		t.Fatal("re-export accepted target drift")
	}
	if entries, err := os.ReadDir(dest); err != nil || len(entries) != 0 {
		t.Fatal("mismatched generation published", err)
	}
	if err := os.Remove(filepath.Join(inputObjects, ownerKey)); err != nil {
		t.Fatal(err)
	}
	if receipt, err := WriteBundle(ctx, db, a, dest, privateReviewDir(inputObjects)); err == nil || receipt != (Bundle{}) {
		t.Fatal("missing media produced receipt")
	}
	if entries, err := os.ReadDir(dest); err != nil || len(entries) != 0 {
		t.Fatal("incomplete media export published", err)
	}
}

func TestRestoreNativeFieldUsesPrivateInitialRevision(t *testing.T) {
	ctx := t.Context()
	db := pgtest.Pool(t)
	store := pgtest.Store(t, db)
	const created = "2026-10-01T11:12:13.456789Z"
	member := fmt.Sprintf("[\n"+`{"kind":"native_field","fact":{"copy_to_order":false,"targets":[],"choices":[],"external_app_id":null,"merchant_editable":false,"id":1,"owner":"shop","namespace":"custom","key":"label","name":"Label","type":"single_line_text_field","list":false,"filterable":false,"position":null,"public_read":false,"revision":1,"updated":%[1]q,"created":%[1]q}}`+"\n]\n", created)
	if err := restoreCustomData(ctx, exitrestore.New(db), store, time.Now(), strings.NewReader(member), 1); err != nil {
		t.Fatal(err)
	}
	var defaults bool
	if err := db.QueryRow(ctx, `SELECT NOT copy_to_order AND NOT public_read AND revision=1 AND updated_at=created_at AND created_at=$1::timestamptz
		FROM commerce.native_field_definitions WHERE id=1`, created).Scan(&defaults); err != nil || !defaults {
		t.Fatalf("native field did not restore as private at its original creation time: matched=%t, %v", defaults, err)
	}
	var reexport bytes.Buffer
	if n, err := writeCustomData(ctx, sqlc.New(db), store, time.Now(), &reexport); err != nil || n != 1 {
		t.Fatalf("re-export native field: rows=%d, %v", n, err)
	}
	var facts []struct{ Fact map[string]json.RawMessage }
	if err := json.Unmarshal(reexport.Bytes(), &facts); err != nil || len(facts) != 1 || string(facts[0].Fact["copy_to_order"]) != "false" || string(facts[0].Fact["public_read"]) != "false" || string(facts[0].Fact["revision"]) != "1" || string(facts[0].Fact["filterable"]) != "false" || string(facts[0].Fact["position"]) != "null" || string(facts[0].Fact["created"]) != fmt.Sprintf("%q", created) {
		t.Fatalf("re-export changed the representation: %s, %v", &reexport, err)
	}
}

func TestPrivateExitPinsOnlySubmittedReviewObjects(t *testing.T) {
	ctx, db := t.Context(), pgtest.PristinePool(t)
	exec := func(query string, args ...any) {
		t.Helper()
		if _, err := db.Exec(ctx, query, args...); err != nil {
			t.Fatal(err)
		}
	}
	store, source := pgtest.Store(t, db), uuid.New()
	var key string
	{
		s := store
		upload := uuid.New()
		exec(`INSERT INTO commerce.review_records(source_id,id,product_id,body,rating,author,status,purchase_binding,draft_expires_at) VALUES ($1, 7, 11, 'body', 5, 'buyer', 'approved', NULL, NULL), ($1, 8, 12, '', 0, '', 'unapproved', 'draft', now()+interval '1 hour')`, source)
		exec(`INSERT INTO commerce.review_media_uploads(source_id,review_id,id,request_id,content_type,body_bytes,source_sha256,reserved_at,expires_at,state,actual_bytes,actual_sha256,approved_version,staging_cleaned) SELECT $1, n, CASE WHEN n=7 THEN $2::uuid ELSE gen_random_uuid() END, gen_random_uuid(), 'image/png', 9, sha256('staging'), now()-interval '10 minutes', now()-interval '6 minutes', 'ready', 4, sha256('body'), CASE WHEN n=7 THEN 1 ELSE 0 END, true FROM generate_series(7,8)n`, source, upload)
		if s == store {
			key = fmt.Sprintf("/ugc/stores/%s/reviews/7/validated/%s/%x", s, upload, sha256.Sum256([]byte("body")))
		}
	}
	// While a signed GET is in flight, another connection withdraws the media and claims GC work.
	// Only the submitted object's bytes must survive, not its storefront read permission.
	objects := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "GET" || r.URL.Path != key || r.Header.Get("Authorization") == "" {
			t.Errorf("unexpected private GET: %s %s", r.Method, r.URL.Path)
			http.Error(w, "wrong object", 400)
			return
		}
		c, cancel := context.WithTimeout(r.Context(), 3*time.Second)
		defer cancel()
		if _, err := db.Exec(c, `UPDATE commerce.review_media_uploads SET state='canceled',approved_version=0`); err != nil {
			t.Error(err)
			http.Error(w, "busy", 500)
			return
		}
		var visible bool
		if err := db.QueryRow(c, `SELECT EXISTS(SELECT FROM commerce.review_public_media)`).Scan(&visible); err != nil || visible {
			t.Errorf("withdrawn media visible=%t err=%v", visible, err)
		}
		q := sqlc.New(db)
		first, err := q.PickReviewMediaGarbage(c)
		if err != nil || first.ReviewID != 8 {
			t.Errorf("only draft GC should run, got review=%d err=%v", first.ReviewID, err)
		}
		if next, err := q.PickReviewMediaGarbage(c); !errors.Is(err, pgx.ErrNoRows) {
			t.Errorf("snapshot bytes not held during GET: review=%d err=%v", next.ReviewID, err)
		}
		_, _ = io.WriteString(w, "body")
	}))
	defer objects.Close()
	reader := assetstore.R2{Bucket: "ugc", Endpoint: objects.URL, AccessKeyID: "fixture", SecretAccessKey: "fixture", HTTP: objects.Client()}
	if b, err := WriteBundle(ctx, db, store, t.TempDir(), reader); err != nil || b.ManifestSHA256 == "" {
		t.Fatalf("no private generation: %v", err)
	}
	var bounded bool
	if err := db.QueryRow(ctx, `SELECT gc_after BETWEEN now() AND now()+interval '15 minutes' FROM commerce.review_media_uploads WHERE review_id=7`).Scan(&bounded); err != nil || !bounded {
		t.Fatalf("pin bounded=%t err=%v", bounded, err)
	}
	exec(`UPDATE commerce.review_media_uploads SET gc_after=now() WHERE review_id=7`)
	row, err := sqlc.New(db).PickReviewMediaGarbage(ctx)
	if err != nil || row.ReviewID != 7 {
		t.Fatalf("GC did not resume: %+v %v", row, err)
	}
	// The other ordering: withdrawal commits after the snapshot starts, but before the hold.
	exec(`UPDATE commerce.review_media_uploads SET state='ready',approved_version=1 WHERE review_id=7`)
	changed := false
	cfg := db.Config()
	cfg.ConnConfig.Tracer = queryObserver(func(query string) {
		if !changed && strings.Contains(query, "ReviewExitConsistentSnapshot") {
			changed = true
			exec(`UPDATE commerce.review_media_uploads SET state='canceled',approved_version=0 WHERE review_id=7`)
		}
	})
	racing, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer racing.Close()
	dest := t.TempDir()
	var conflict *pgconn.PgError
	if b, err := WriteBundle(ctx, racing, store, dest, reader); b != (Bundle{}) || !changed || !errors.As(err, &conflict) || conflict.Code != "40001" {
		t.Fatalf("changed input must abort the whole generation: %v, %v", b, err)
	}
	if entries, err := os.ReadDir(dest); err != nil || len(entries) != 0 {
		t.Fatalf("failed snapshot left a generation: %v", err)
	}
}
