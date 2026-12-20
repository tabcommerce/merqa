package translations

import (
	"errors"
	"log/slog"
	"math"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"tabcommerce.io/api/internal/modules/audit"
	"tabcommerce.io/platform/pgtest"
	"tabcommerce.io/platform/pgtest/roletest"
)

func TestTranslationCSVRoundTrip(t *testing.T) {
	value := "=FORMULA(\"x\")\n<p>中文, é</p>"
	rows := []CSVRow{{ObjectType: "product", ObjectID: "7", Locale: "fr_FR", Field: "description", Source: "'original,\ntext", SourceDigest: sourceDigest("'original,\ntext"), Translation: value, Version: strings.Repeat("b", 64), Action: "set"}}
	csv, err := EncodeCSV(rows)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(csv, "'=FORMULA") {
		t.Fatal("unprotected spreadsheet formula")
	}
	got, err := DecodeCSV("\ufeff" + csv)
	if err != nil || len(got) != 1 || got[0] != rows[0] {
		t.Fatalf("round trip: %+v %v", got, err)
	}
	if _, err := DecodeCSV(csv + strings.SplitN(csv, "\n", 2)[1]); err == nil {
		t.Fatal("duplicate field accepted")
	}
	if _, err := DecodeCSV(strings.Replace(csv, "object_id", "wrong", 1)); err == nil {
		t.Fatal("unknown columns accepted")
	}
	rows[0].Action = "clear"
	if _, err := EncodeCSV(rows); err != nil {
		t.Fatal(err)
	}
	csv, _ = EncodeCSV(rows)
	if _, err := DecodeCSV(csv); err == nil {
		t.Fatal("clear with value accepted")
	}
}

func TestTranslationCSVWindowsNewlines(t *testing.T) {
	original := "<p>Line one\r\nline two</p>"
	rows := []CSVRow{{ObjectType: "product", ObjectID: "7", Locale: "fr_FR", Field: "description", Source: original, SourceDigest: sourceDigest(original), Version: strings.Repeat("a", 64), Translation: "Ligne un\r\nligne deux", Action: "set"}}
	body, _ := EncodeCSV(rows)
	got, err := DecodeCSV(body)
	if err != nil || len(got) != 1 || got[0].Translation != "Ligne un\nligne deux" {
		t.Fatalf("Windows newline round trip: %+v %v", got, err)
	}
	if got[0].SourceDigest != sourceDigest(got[0].Source) {
		t.Fatal("normalized source must retain its digest")
	}
}

func TestTranslationCSVRejectsCombinedTypes(t *testing.T) {
	body, _ := EncodeCSV([]CSVRow{{ObjectType: "product,page", ObjectID: "7", Locale: "fr_FR", Field: "title", Source: "Title", SourceDigest: sourceDigest("Title"), Version: strings.Repeat("a", 64), Translation: "Titre", Action: "set"}})
	if _, err := DecodeCSV(body); err == nil {
		t.Fatal("combined object types accepted")
	}
}

func TestTransferResultsNamedByTitleRow(t *testing.T) {
	rows := []CSVRow{
		{ObjectType: "product", ObjectID: "7", Field: "description", Source: "<p>Solid oak</p>"},
		{ObjectType: "product", ObjectID: "7", Field: "title", Source: "Oak Tray"},
		{ObjectType: "image", ObjectID: "9", Field: "alt", Source: "A tray"},
	}
	got := withTitles([]TransferResult{{ObjectType: "product", ObjectID: 7}, {ObjectType: "image", ObjectID: 9}, {ObjectType: "product", ObjectID: 8}}, rows)
	if got[0].Title != "Oak Tray" || got[1].Title != "" || got[2].Title != "" {
		t.Fatalf("titles: %q %q %q", got[0].Title, got[1].Title, got[2].Title)
	}
}

func TestNativeObjectCSVUnavailable(t *testing.T) {
	svc := New(Deps{})
	actor := audit.Actor{StoreID: uuid.New()}
	for _, kind := range []string{"page", "product"} {
		if _, err := svc.Export(t.Context(), actor.StoreID, kind, "fr_FR", "", 1, 20); !errors.Is(err, ErrScopeUnavailable) {
			t.Fatalf("export %s: %v", kind, err)
		}
		for _, apply := range []bool{false, true} {
			if _, err := svc.Transfer(t.Context(), actor, "csv", kind, "fr_FR", "overwrite", apply); !errors.Is(err, ErrScopeUnavailable) {
				t.Fatalf("transfer %s apply=%v: %v", kind, apply, err)
			}
		}
	}
}

func TestNativeCSVExportPageAndSearch(t *testing.T) {
	ctx, db := t.Context(), pgtest.Pool(t)
	store := pgtest.Store(t, db)
	s := New(Deps{DB: db})
	if _, err := s.Export(ctx, store, "page", "fr_FR", "", 1, 1); !errors.Is(err, ErrTitleSourceUnavailable) {
		t.Fatalf("missing directory: %v", err)
	}
	if _, err := db.Exec(ctx, `
	INSERT INTO store_runtime(revision,delivered_revision,directory,directory_revision) VALUES(1,1,'{"markets":[{"paths":[{"locale":"fr_FR"},{"locale":"en_US"}]}]}',1);
	INSERT INTO commerce.products(id,title,slug,product_kind,status) VALUES(11,'Chair','chair','simple','active'),(12,'Desk','desk','simple','active');
	INSERT INTO commerce.content_entries(id,title,slug,kind,status) VALUES(11,'Chair','chair','page','publish'),(12,'Desk','desk','page','publish');`); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		kind, locale string
		page, size   int
	}{
		{"theme", "fr_FR", 1, 1}, {"page", "en_US", 1, 1}, {"page", "de_DE", 1, 1}, {"product", "fr-FR", 1, 1}, {"page", "fr_FR", 0, 1}, {"product", "fr_FR", 1, 0}, {"page", "fr_FR", 1, 51}, {"product", "fr_FR", math.MaxInt, 50},
	} {
		if _, err := s.Export(ctx, store, tc.kind, tc.locale, "", tc.page, tc.size); !errors.Is(err, ErrInvalidField) {
			t.Errorf("%+v: %v", tc, err)
		}
	}
	for _, kind := range []string{"page", "product"} {
		for _, tc := range []struct {
			query string
			page  int
			more  bool
			id    string
		}{{"", 1, true, "11"}, {"", 2, false, "12"}, {" dEsK ", 1, false, "12"}, {"absent", 1, false, ""}} {
			out, err := s.Export(ctx, store, kind, "fr_FR", tc.query, tc.page, 1)
			if err != nil || out.HasMore != tc.more {
				t.Fatalf("%s %+v: %+v %v", kind, tc, out, err)
			}
			if tc.id == "" {
				if out.Resources != 0 || out.CSV != strings.Join(csvHeader, ",")+"\n" {
					t.Fatalf("empty page: %+v", out)
				}
				continue
			}
			rows, err := DecodeCSV(out.CSV)
			if err != nil || out.Resources != 1 || len(rows) != map[string]int{"page": 1, "product": 6}[kind] {
				t.Fatalf("%s: %+v %v", kind, out, err)
			}
			for _, r := range rows {
				if r.ObjectID != tc.id || r.ObjectType != kind || r.Version != rows[0].Version || r.Action != "set" {
					t.Fatalf("wrong resource: %+v", r)
				}
			}
		}
	}
}

type csvFixture struct {
	s  *Service
	a  audit.Actor
	db *pgxpool.Pool
}

func newCSVFixture(t *testing.T) csvFixture {
	t.Helper()
	db := pgtest.Pool(t)
	a := audit.Actor{StoreID: pgtest.Store(t, db)}
	if _, err := db.Exec(t.Context(), `
	INSERT INTO store_runtime(revision,delivered_revision,directory,directory_revision) VALUES(1,1,'{"markets":[{"paths":[{"locale":"fr_FR"}]}]}',1);
	INSERT INTO commerce.products(id,title,slug,product_kind,status) VALUES(91,'=Mug','mug','variable','active'),(92,'Desk','desk','simple','active');
	INSERT INTO commerce.collections(id,title,slug,mode) VALUES(71,'Season','season','manual');
	INSERT INTO commerce.content_entries(id,title,slug,kind,status) VALUES(71,'News','news','blog','publish'),(73,'About','about','page','publish');
	INSERT INTO commerce.content_entries(id,title,slug,kind,blog_id,status) VALUES(72,'Summer','summer','article',71,'publish');
	INSERT INTO commerce.menus(handle,title,items) VALUES('main','Main','[{"id":1,"key":"sale","title":"Sale","kind":"custom","url":"/sale/"}]');
	INSERT INTO commerce.media_files(name,filename,mime_type,alt_text,url) VALUES('Front','front.png','image/png','Mug','/front.png');
	SELECT commerce.replace_product_options(91,'[{"name":"Size","options":["Small","Large"]}]');
	INSERT INTO commerce.native_field_definitions(owner_type,namespace,key,name,value_type,is_list,public_read,filterable) VALUES ('product','custom','finish','Finish','single_line_text_field',true,true,true);
	INSERT INTO commerce.native_metafield_documents(source_id,owner_type,owner_id,values_json) SELECT store_id,'product',91,'{"custom":{"finish":["Glossy"]}}' FROM store_identity;`); err != nil {
		t.Fatal(err)
	}
	api := roletest.Committed(t, db, "../../../../../db/roles/api.sql", "csv_translation_")
	return csvFixture{New(Deps{DB: api, Audit: audit.New(audit.Deps{DB: api, Logger: slog.New(slog.DiscardHandler)})}), a, db}
}

func (c csvFixture) row(t *testing.T, kind, query, field string) CSVRow {
	t.Helper()
	out, err := c.s.Export(t.Context(), c.a.StoreID, kind, "fr_FR", query, 1, 1)
	if err != nil {
		t.Fatal(err)
	}
	rows, err := DecodeCSV(out.CSV)
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range rows {
		if r.Field == field && r.ObjectType == kind {
			return r
		}
	}
	t.Fatalf("missing %s/%s in %s", kind, field, out.CSV)
	return CSVRow{}
}

func (c csvFixture) transfer(t *testing.T, mode string, apply bool, want string, rows ...CSVRow) []TransferResult {
	t.Helper()
	body, err := EncodeCSV(rows)
	if err != nil {
		t.Fatal(err)
	}
	out, err := c.s.Transfer(t.Context(), c.a, body, rows[0].ObjectType, "fr_FR", mode, apply)
	statuses := strings.Fields(want)
	if err != nil || len(out.Items) != len(statuses) {
		t.Fatalf("want %s, got %+v %v", want, out, err)
	}
	for i, r := range out.Items {
		if r.Status != statuses[i] || r.Changes == nil || r.ObjectType != rows[0].ObjectType || r.Locale != "fr_FR" {
			t.Fatalf("want %s, got %+v", want, out)
		}
	}
	return out.Items
}

func TestNativeCSVAllTypes(t *testing.T) {
	c := newCSVFixture(t)
	for _, kind := range strings.Split(Types, ",") {
		t.Run(kind, func(t *testing.T) {
			field := map[string]string{"product_option": "name", "product_option_value": "name", "metafield_definition": "name", "metafield_value": "label", "image": "alt", "checkout": "checkout.contact"}[kind]
			if field == "" {
				field = "title"
			}
			export := func() CSVRow { return c.row(t, kind, "", field) }
			before := export()
			r := before
			r.Translation = "=Texte-" + kind
			preview := c.transfer(t, "overwrite", false, "ready", r)[0]
			wantTitle := ""
			if kind != "image" && kind != "checkout" {
				wantTitle = r.Source
			}
			if len(preview.Changes) != 1 || export() != before || preview.Title != wantTitle {
				t.Fatalf("preview: %+v", preview)
			}
			c.transfer(t, "overwrite", true, "applied", r)
			if after := export(); after.Translation != r.Translation || after.Version == r.Version {
				t.Fatalf("after: %+v", after)
			}
			c.transfer(t, "overwrite", true, "skipped", r)
		})
	}
}

func TestNativeCSVSlugConflictsAndAtomicity(t *testing.T) {
	c := newCSVFixture(t)
	first := c.row(t, "product", "Desk", "slug")
	second := c.row(t, "product", "Mug", "slug")
	title := c.row(t, "product", "Mug", "title")
	title.Translation = "Conflicting title"
	second.Translation = "desk"
	c.transfer(t, "overwrite", false, "conflict", title, second)
	c.transfer(t, "overwrite", true, "conflict", title, second)
	first.Translation, second.Translation = "bureau", "bureau"
	c.transfer(t, "overwrite", false, "ready conflict", first, title, second)
	items := c.transfer(t, "overwrite", true, "applied conflict", first, title, second)
	if items[0].ObjectID != 92 || items[1].ObjectID != 91 || c.row(t, "product", "Desk", "slug").Translation != "bureau" || c.row(t, "product", "Mug", "title").Translation != "" {
		t.Fatalf("partial apply: %+v", items)
	}
	c.transfer(t, "overwrite", false, "conflict", second)
	c.transfer(t, "overwrite", true, "conflict", second)
	for _, kind := range []string{"collection", "merqa_collection"} {
		slug := c.row(t, kind, "", "slug")
		for _, v := range []string{"all", "Bad slug"} {
			slug.Translation = v
			c.transfer(t, "overwrite", true, "error", slug)
		}
	}
}

func TestNativeCSVRevisions(t *testing.T) {
	c := newCSVFixture(t)
	for _, kind := range []string{"page", "product"} {
		t.Run(kind, func(t *testing.T) {
			export := func() CSVRow { return c.row(t, kind, "", "title") }
			stale := export()
			stale.Translation = "Titre"
			c.transfer(t, "fill_missing", true, "applied", stale)
			clear := export()
			clear.Action, clear.Translation = "clear", ""
			c.transfer(t, "overwrite", true, "applied", clear)
			c.transfer(t, "overwrite", true, "skipped", clear)
			if r := export(); r.Translation != "" || r.Version == stale.Version {
				t.Fatalf("clear lost revision: %+v", r)
			}
			for _, mode := range []string{"fill_missing", "overwrite"} {
				c.transfer(t, mode, true, "conflict", stale)
			}
			current := export()
			current.Translation = "Titre"
			c.transfer(t, "overwrite", true, "applied", current)
			existing := export()
			existing.Translation = "Autre"
			c.transfer(t, "fill_missing", true, "skipped", existing)
			blank := existing
			blank.Translation = "  "
			c.transfer(t, "overwrite", true, "skipped", blank)
			if export().Translation != "Titre" {
				t.Fatal("existing value overwritten")
			}
			c.transfer(t, "overwrite", true, "applied", existing)
			query := `UPDATE commerce.products SET title='New source' WHERE id=91`
			if kind == "page" {
				query = `UPDATE commerce.content_entries SET title='New source' WHERE id=73`
			}
			if _, err := c.db.Exec(t.Context(), query); err != nil {
				t.Fatal(err)
			}
			for _, mode := range []string{"fill_missing", "overwrite"} {
				if r := c.transfer(t, mode, true, "conflict", existing)[0]; r.Message != "The original changed. Export again." {
					t.Fatal(r)
				}
			}
			review := export()
			c.transfer(t, "fill_missing", true, "skipped", review)
			c.transfer(t, "overwrite", true, "applied", review)
			c.transfer(t, "overwrite", true, "skipped", review)
			if r := export(); r.Version == review.Version || r.Translation != "Autre" {
				t.Fatalf("reconfirmation: %+v", r)
			}
		})
	}
}

func TestNativeCSVFileValidationBeforeWrites(t *testing.T) {
	c := newCSVFixture(t)
	first := c.row(t, "product", "Mug", "title")
	first.Translation = "Titre"
	other := c.row(t, "product", "Desk", "title")
	for _, tc := range []struct {
		mode   string
		change func(*CSVRow)
	}{
		{"fill_missing", func(r *CSVRow) { r.Action = "clear" }},
		{"overwrite", func(r *CSVRow) { r.Locale = "de_DE" }},
		{"overwrite", func(r *CSVRow) { r.ObjectType = "post" }},
		{"overwrite", func(r *CSVRow) { r.Field = "slug"; r.ObjectID = first.ObjectID }},
		{"unknown", func(r *CSVRow) {}},
	} {
		r := other
		tc.change(&r)
		body, err := EncodeCSV([]CSVRow{first, r})
		if err != nil {
			t.Fatal(err)
		}
		_, err = c.s.Transfer(t.Context(), c.a, body, "product", "fr_FR", tc.mode, true)
		if !errors.As(err, new(*InvalidTransfer)) {
			t.Fatalf("file accepted: %+v %v", r, err)
		}
	}
	if c.row(t, "product", "Mug", "title").Translation != "" {
		t.Fatal("file rejection left partial writes")
	}
	for _, tc := range []struct{ kind, locale string }{{"theme", "fr_FR"}, {"product", "fr-FR"}, {"product", "de_DE"}, {"product", "en_US"}} {
		r := first
		r.Locale = tc.locale
		body, err := EncodeCSV([]CSVRow{r})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := c.s.Transfer(t.Context(), c.a, body, tc.kind, tc.locale, "overwrite", true); !errors.Is(err, ErrInvalidField) {
			t.Fatalf("%+v: %v", tc, err)
		}
	}
}

func TestNativeCSVSanitizationAndMissingResources(t *testing.T) {
	c := newCSVFixture(t)
	desc := c.row(t, "product", "Mug", "description")
	desc.Translation = "<p>Texte</p><script>x</script>"
	preview := c.transfer(t, "overwrite", false, "ready", desc)[0]
	if len(preview.Changes) != 1 || preview.Changes[0].Value == nil || *preview.Changes[0].Value != "<p>Texte</p>" {
		t.Fatalf("unsafe preview: %+v", preview)
	}
	c.transfer(t, "overwrite", true, "applied", desc)
	desc = c.row(t, "product", "Mug", "description")
	if desc.Translation != "<p>Texte</p>" {
		t.Fatal(desc)
	}
	desc.Translation = "<script>x</script>"
	title := c.row(t, "product", "Mug", "title")
	title.Translation = "Should roll back"
	good := c.row(t, "product", "Desk", "title")
	good.Translation = "Bureau"
	c.transfer(t, "overwrite", false, "error ready", title, good, desc)
	c.transfer(t, "overwrite", true, "error applied", title, good, desc)
	if c.row(t, "product", "Mug", "description").Translation != "<p>Texte</p>" || c.row(t, "product", "Mug", "title").Translation != "" || c.row(t, "product", "Desk", "title").Translation != "Bureau" {
		t.Fatal("bad resource affected other fields or objects")
	}
	title.Field = "unknown"
	c.transfer(t, "overwrite", true, "error", title)
	page := c.row(t, "page", "", "title")
	if _, err := c.db.Exec(t.Context(), `DELETE FROM commerce.content_entries WHERE id=73;DELETE FROM commerce.products WHERE id=92`); err != nil {
		t.Fatal(err)
	}
	for _, r := range []CSVRow{page, good} {
		if item := c.transfer(t, "overwrite", true, "error", r)[0]; item.Message != "Resource not found." {
			t.Fatal(item)
		}
	}
}

func TestNativeCSVAuditAndStoreIsolation(t *testing.T) {
	ctx := t.Context()
	c := newCSVFixture(t)
	peer := pgtest.IsolatedPool(t)
	store := pgtest.Store(t, peer)
	if _, err := peer.Exec(ctx, `INSERT INTO store_runtime(revision,delivered_revision,directory,directory_revision) VALUES(1,1,'{"markets":[{"paths":[{"locale":"fr_FR"}]}]}',1);
	INSERT INTO commerce.products(id,title,slug,product_kind,status) VALUES(91,'Peer','peer','simple','active')`); err != nil {
		t.Fatal(err)
	}
	other := csvFixture{New(Deps{DB: peer}), audit.Actor{StoreID: store}, peer}
	title := c.row(t, "product", "Mug", "title")
	title.Translation = "=Secret"
	missing := title
	missing.ObjectID = "10001"
	c.transfer(t, "overwrite", false, "ready error", title, missing)
	c.transfer(t, "overwrite", true, "applied error", title, missing)
	out, err := c.s.Export(ctx, c.a.StoreID, "product", "fr_FR", "Mug", 1, 1)
	if err != nil || !strings.Contains(out.CSV, "'=Mug") || !strings.Contains(out.CSV, "'=Secret") {
		t.Fatalf("formula guards: %+v %v", out, err)
	}
	if r := other.row(t, "product", "", "title"); r.Source != "Peer" || r.Translation != "" {
		t.Fatalf("peer changed: %+v", r)
	}
	other.transfer(t, "overwrite", true, "conflict", title)
	var count int
	var changes, ids string
	err = c.db.QueryRow(ctx, `SELECT count(*),min(changes::text),min(resource_id) FROM audit_events WHERE action='translation.import' AND resource_type='product'`).Scan(&count, &changes, &ids)
	if err != nil || count != 1 || ids != "91,10001" || strings.Contains(changes, "Mug") || strings.Contains(changes, "Secret") || !strings.Contains(changes, `"applied": 1`) || !strings.Contains(changes, `"error": 1`) {
		t.Fatalf("audit: %d %s %s %v", count, ids, changes, err)
	}
}
