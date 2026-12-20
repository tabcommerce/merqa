package translations

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/danielgtaylor/huma/v2"
	"github.com/danielgtaylor/huma/v2/adapters/humachi"
	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"tabcommerce.io/api/internal/http/identity"
	"tabcommerce.io/api/internal/modules/accounts"
	"tabcommerce.io/api/internal/modules/audit"
	module "tabcommerce.io/api/internal/modules/translations"
	"tabcommerce.io/domain/commerce/nativesource"
	"tabcommerce.io/platform/eventbus"
	"tabcommerce.io/platform/pgtest"
	"tabcommerce.io/platform/pgtest/roletest"
	"tabcommerce.io/platform/riverqueue"
)

// A page title is translated on the store's own rows: the source text is the published page in
// commerce.content_entries, the shop language is the primary market's first language, and the translation
// is written under the store's native source, where Storefront's projection (by store) finds it. The store
// has no Woo connection and no mirror.
func TestAdminPageTitleUsesNativeContentAndStoreScope(t *testing.T) {
	ctx, db := t.Context(), pgtest.PristinePool(t)
	store, user := pgtest.Store(t, db), uuid.New()
	source := nativesource.ID(store)
	exec := func(query string, args ...any) {
		t.Helper()
		if _, err := db.Exec(ctx, query, args...); err != nil {
			t.Fatal(err)
		}
	}
	exec(`INSERT INTO store_markets(markets) VALUES('[{"id":"home","name":"Home","primary":true,"countries":["US"],"currency":"USD","languages":["en_US","fr_FR"]}]')`)
	deliverLanguages := func() {
		t.Helper()
		exec(`INSERT INTO store_runtime(revision,delivered_revision,directory,directory_revision)
		 VALUES(1,1,'{"markets":[{"id":"home","primary":true,"languages":["en_US","fr_FR"],"paths":[{"locale":"en_US","prefix":""},{"locale":"fr_FR","prefix":"/fr"}]}]}',1)
		 ON CONFLICT(singleton) DO UPDATE SET directory=excluded.directory,directory_revision=excluded.directory_revision`)
	}
	setPage := func(id int, kind, status, title string) {
		t.Helper()
		exec(`INSERT INTO commerce.content_entries(id,kind,title,slug,status) VALUES($1::bigint,$2,$3,'p'||$1::bigint::text,$4)
		 ON CONFLICT(id) DO UPDATE SET title=excluded.title,status=excluded.status,version=commerce.content_entries.version+1`, id, kind, title, status)
	}
	setPage(7, "page", "publish", "About us")
	setPage(8, "page", "publish", "100% Untouched")
	// Drafts and articles have no translatable page title.
	setPage(4, "page", "draft", "About hidden")
	setPage(5, "article", "publish", "About hidden")
	// Another store's page with the same id and its translation stay its own.
	peerDB := pgtest.IsolatedPool(t)
	peer := pgtest.Store(t, peerDB)
	if _, err := peerDB.Exec(ctx, `INSERT INTO commerce.content_entries(id,kind,title,slug,status) VALUES(7,'page','Peer about','about','publish')`); err != nil {
		t.Fatal(err)
	}
	if _, err := peerDB.Exec(ctx, `INSERT INTO commerce.translation_fields(source_id,object_type,object_id,market_id,locale,field,value,source_digest,revision)
	 VALUES($1,'page',7,'','fr_FR','title','Pair',repeat('a',64),gen_random_uuid())`, nativesource.ID(peer)); err != nil {
		t.Fatal(err)
	}
	// Same object, wrong market or language: neither override may count.
	exec(`INSERT INTO commerce.translation_fields(source_id,object_type,object_id,market_id,locale,field,value,source_digest,revision)
	 VALUES($1,'page',8,'home','fr_FR','title','market',repeat('a',64),gen_random_uuid()), ($1,'page',8,'','de_DE','title','other locale',repeat('a',64),gen_random_uuid())`, source)

	router := chi.NewRouter()
	router.Use(identity.Middleware(func(_ context.Context, token string, id uuid.UUID) (accounts.Access, error) {
		if token != "owner-session" {
			return accounts.Access{}, accounts.ErrNoSession
		}
		return accounts.Access{UserID: user, StoreID: store, Role: "owner"}, nil
	}, false))
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	if err := riverqueue.Migrate(ctx, db, logger); err != nil {
		t.Fatal(err)
	}
	if err := eventbus.Initialize(ctx, db, eventbus.Topic); err != nil {
		t.Fatal(err)
	}
	apiDB := roletest.Committed(t, db, "../../../../../../db/roles/api.sql", "p5_translation_")
	service := module.New(module.Deps{DB: apiDB, Audit: audit.New(audit.Deps{DB: apiDB, Logger: logger})})
	NewHandler(service).Register(humachi.New(router, huma.DefaultConfig("test", "1")))
	do := func(method, path, body string, authenticated bool) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set(identity.StoreHeader, store.String())
		if authenticated {
			req.AddCookie(&http.Cookie{Name: identity.CookieName, Value: "owner-session"})
		}
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		return rec
	}
	const path = "/api/v1/translations/page/7"
	const getPath = path + "?locale=fr_FR"
	read := func(rec *httptest.ResponseRecorder) Translation {
		t.Helper()
		var out struct{ Data Translation }
		if rec.Code != 200 || json.Unmarshal(rec.Body.Bytes(), &out) != nil || len(out.Data.Fields) != 1 || out.Data.Fields[0].Field != "title" || out.Data.Version == "" {
			t.Fatalf("expected the editable title, got %d %s", rec.Code, rec.Body)
		}
		return out.Data
	}
	put := func(version, values string) *httptest.ResponseRecorder {
		return do("PUT", path, fmt.Sprintf(`{"locale":"fr_FR","expected_version":%q,"values":%s}`, version, values), true)
	}
	if rec := do("GET", getPath, "", false); rec.Code != http.StatusUnauthorized {
		t.Fatalf("anonymous read: %d %s", rec.Code, rec.Body)
	}
	// Target languages come from the applied language directory: none yet.
	if rec := do("GET", getPath, "", true); rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("before the directory is applied: %d %s", rec.Code, rec.Body)
	}
	deliverLanguages()
	initial := read(do("GET", getPath, "", true))
	if f := initial.Fields[0]; f.Source != "About us" || f.Value != nil || f.HTML || f.Outdated {
		t.Fatalf("wrong source field or override: %+v", f)
	}
	saved := read(put(initial.Version, `{"title":"À propos"}`))
	again := read(do("GET", getPath, "", true))
	if f := again.Fields[0]; f.Value == nil || *f.Value != "À propos" || f.Source != "About us" || f.Outdated || again.Version != saved.Version || again.Version == initial.Version {
		t.Fatalf("GET did not observe the exact override: %+v", again)
	}
	assertStatus := func(rec *httptest.ResponseRecorder, want int) {
		t.Helper()
		if rec.Code != want {
			t.Fatalf("want status %d, got %d %s", want, rec.Code, rec.Body)
		}
	}
	// A second editor explicitly cleared the value; the original editor's
	// pre-write empty version must not make that new absence writable.
	cleared := read(put(saved.Version, `{"title":null}`))
	if f := cleared.Fields[0]; f.Value != nil || f.Outdated {
		t.Fatalf("cleared title still projected a value or baseline: %+v", f)
	}
	assertStatus(put(initial.Version, `{"title":"Ancien"}`), 409)
	saved = read(put(cleared.Version, `{"title":"À propos"}`))
	const listPath = "/api/v1/translations?object_type=page&locale="
	readList := func(params string, more bool, want TranslationStatus) {
		t.Helper()
		rec := do("GET", listPath+"fr_FR"+params, "", true)
		assertStatus(rec, 200)
		var out struct{ Data TranslationList }
		if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil || out.Data.HasMore != more || len(out.Data.Items) != 1 || out.Data.Items[0] != want {
			t.Fatalf("list %s: want %+v (more=%v), got %+v (%v)", params, want, more, out.Data, err)
		}
	}
	assertStatus(do("GET", listPath+"fr_FR", "", false), 401)
	assertStatus(do("GET", "/api/v1/translations?object_type=post&locale=fr_FR", "", true), 200)
	assertStatus(do("GET", listPath+"en_US", "", true), 422)
	assertStatus(do("GET", listPath+"de_DE", "", true), 422)
	readList("&per_page=1", true, TranslationStatus{ObjectID: 7, Title: "About us", Fields: 1, Translated: 1})
	readList("&per_page=1&page=2", false, TranslationStatus{ObjectID: 8, Title: "100% Untouched", Fields: 1})
	readList("&q=%25", false, TranslationStatus{ObjectID: 8, Title: "100% Untouched", Fields: 1})
	// Unsupported locales, resources or operations are refused; nothing else answers for them.
	{
		for _, suffix := range []string{"?locale=en_US", "?locale=de_DE"} {
			assertStatus(do("GET", path+suffix, "", true), 422)
		}
		assertStatus(do("GET", "/api/v1/translations/post/7?locale=fr_FR", "", true), 404)
		assertStatus(do("GET", "/api/v1/translations/page/900?locale=fr_FR", "", true), 404)
		assertStatus(do("GET", "/api/v1/translations/page/4?locale=fr_FR", "", true), 404)
		assertStatus(do("GET", "/api/v1/translations/page/5?locale=fr_FR", "", true), 404)
		assertStatus(put(saved.Version, `{"title":"Rejeté","slug":"a-propos"}`), 422)
		assertStatus(put(saved.Version, `{"title":""}`), 422)
		assertStatus(do("POST", "/api/v1/translations/transfer", `{"csv":"not-applied","object_type":"page","locale":"fr_FR","mode":"overwrite","apply":true}`, true), 422)
	}
	// The field revision and original title changing cause separate conflicts.
	{
		assertStatus(put(initial.Version, `{"title":"Ancien"}`), 409)
		setPage(7, "page", "publish", "About our shop")
		assertStatus(put(saved.Version, `{"title":null}`), 409)
		readList("&q=ABOUT", false, TranslationStatus{ObjectID: 7, Title: "About our shop", Fields: 1, Translated: 1, Outdated: true})
		changed := read(do("GET", getPath, "", true))
		if f := changed.Fields[0]; f.Source != "About our shop" || f.Value == nil || *f.Value != "À propos" || !f.Outdated {
			t.Fatalf("source change lost the stored title or its status: %+v", f)
		}
		saved = read(put(changed.Version, `{"title":"À propos"}`))
		if saved.Fields[0].Outdated || saved.Version == changed.Version {
			t.Fatalf("reconfirming the old text did not advance its baseline: %+v", saved)
		}
	}
	// The translation is the store's own row, and Storefront's projection (by store, no source) reads it.
	{
		var stored uuid.UUID
		var projected string
		if err := db.QueryRow(ctx, `SELECT source_id FROM commerce.translation_fields WHERE object_type='page' AND object_id=7 AND market_id='' AND locale='fr_FR' AND field='title'`).Scan(&stored); err != nil || stored != source {
			t.Fatalf("the title was written under source %s, want the store's own %s: %v", stored, source, err)
		}
		if err := db.QueryRow(ctx, `SELECT DISTINCT ON (object_id,field) value FROM commerce.translation_fields
		 WHERE object_type='page' AND object_id=ANY($1::bigint[]) AND market_id IN ('','home') AND locale IN ('','fr_FR') AND value<>''
		 ORDER BY object_id,field,(locale<>'') DESC,(market_id<>'') DESC`, []int64{7}).Scan(&projected); err != nil || projected != "À propos" {
			t.Fatalf("Storefront projects %q: %v", projected, err)
		}
		var connections int
		if err := db.QueryRow(ctx, `SELECT (to_regclass('woo_connections') IS NOT NULL)::int`).Scan(&connections); err != nil || connections != 0 {
			t.Fatalf("the test ran with a Woo connection: %d %v", connections, err)
		}
	}
	// A page unpublished after its title was translated is no longer editable or listed.
	setPage(7, "page", "draft", "About our shop")
	assertStatus(do("GET", getPath, "", true), 404)
	readList("", false, TranslationStatus{ObjectID: 8, Title: "100% Untouched", Fields: 1})
	// Exercise the CSV endpoints with the same restricted API role.
	exec(`INSERT INTO commerce.products(id,title,slug,product_kind,status) VALUES(81,'Desk','desk','simple','active')`)
	for _, kind := range []string{"page", "product"} {
		export := func() []module.CSVRow {
			t.Helper()
			rec := do("GET", "/api/v1/translations/export?locale=fr_FR&object_type="+kind, "", true)
			assertStatus(rec, 200)
			var out struct{ Data Export }
			if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil || out.Data.Resources != 1 {
				t.Fatalf("export %s: %s", kind, rec.Body)
			}
			rows, err := module.DecodeCSV(out.Data.CSV)
			if err != nil {
				t.Fatal(err)
			}
			return rows
		}
		rows := export()
		for i := range rows {
			if rows[i].Field == "title" {
				rows[i].Translation = "Titre"
			}
		}
		body, err := module.EncodeCSV(rows)
		if err != nil {
			t.Fatal(err)
		}
		for _, status := range []string{"ready", "applied", "skipped"} {
			payload, err := json.Marshal(map[string]any{"object_type": kind, "locale": "fr_FR", "csv": body, "mode": "overwrite", "apply": status != "ready"})
			if err != nil {
				t.Fatal(err)
			}
			rec := do("POST", "/api/v1/translations/transfer", string(payload), true)
			assertStatus(rec, 200)
			var out struct{ Data TransferResults }
			if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil || len(out.Data.Items) != 1 || out.Data.Items[0].Status != status || out.Data.Items[0].Title == "" {
				t.Fatalf("%s want %s: %s", kind, status, rec.Body)
			}
		}
		for _, r := range export() {
			if r.Field == "title" && r.Translation != "Titre" {
				t.Fatalf("missing translation: %+v", r)
			}
		}
	}
}
