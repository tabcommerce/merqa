package customdata

import (
	"context"
	"encoding/json"
	"fmt"
	"github.com/danielgtaylor/huma/v2"
	"github.com/danielgtaylor/huma/v2/adapters/humachi"
	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
	"strings"
	"tabcommerce.io/api/internal/http/identity"
	"tabcommerce.io/api/internal/modules/customdata"
	"tabcommerce.io/platform/pgtest"
	"testing"
)

func TestNativeCustomerMetafieldEditFences(t *testing.T) {
	db := pgtest.Pool(t)
	const customer = "9007199254740993"
	ctx, store := t.Context(), pgtest.Store(t, db)
	exec := func(query string, args ...any) {
		t.Helper()
		if _, err := db.Exec(ctx, query, args...); err != nil {
			t.Fatal(err)
		}
	}
	exec(`INSERT INTO commerce.customers(id) VALUES(9007199254740993)`)
	exec(`INSERT INTO commerce.native_field_definitions(owner_type,namespace,key,name,value_type,is_list) VALUES('customer','custom','note','Note','single_line_text_field',false)`)
	charges := 0
	service := customdata.New(customdata.Deps{Metaobjects: customdata.Metaobjects{
		DB: db, CursorRoot: "customer-fence-test",
		Usage: func(context.Context, pgx.Tx, int64, int64) error { charges++; return nil },
	}})
	router := chi.NewRouter()
	NewHandler(service).Register(humachi.New(router, huma.DefaultConfig("test", "1")))
	call := func(method, body string, status int) customdata.CDMetafieldsGetResult {
		t.Helper()
		req := httptest.NewRequest(method, "/api/v1/metafields/customer/"+customer, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req.WithContext(identity.WithStore(ctx, uuid.New(), store)))
		if w.Code != status {
			t.Fatalf("%s: got %d, want %d: %s", method, w.Code, status, w.Body)
		}
		var out struct {
			Data customdata.CDMetafieldsGetResult
		}
		if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
			t.Fatal(err)
		}
		return out.Data
	}
	write := func(d customdata.CDMetafieldsGetResult, key, text string) string {
		var token string
		if d.EditToken != "" {
			token = fmt.Sprintf(`,"edit_token":%q`, d.EditToken)
		}
		return fmt.Sprintf(`{"idempotency_key":%q,"expected_schema_revision":%q,"expected_revision":%q,"operations":[{"op":"set","namespace":"custom","key":"note","value":%q}]%s}`, key, d.SchemaRevision, d.Revision, text, token)
	}
	empty := call(http.MethodGet, "", 200)
	first := write(empty, "first", "erase this")
	saved := call(http.MethodPatch, first, 200)
	if replay := call(http.MethodPatch, first, 200); replay.EditToken != saved.EditToken || replay.Revision != saved.Revision || string(replay.Values["custom"]["note"]) != `"erase this"` || charges != 1 {
		t.Fatalf("live retry changed the original result or quota: %+v, charges=%d", replay, charges)
	}
	exec(`SELECT commerce.erase_customer_custom_data($1,9007199254740993)`, store)
	call(http.MethodPatch, first, 409)
	current := call(http.MethodGet, "", 200)
	if current.ID != nil || charges != 1 {
		t.Fatalf("first-write replay resurrected erased values: %+v, charges=%d", current, charges)
	}
	replacement := call(http.MethodPatch, write(current, "new", "keep this"), 200)
	if replacement.ID == nil || saved.ID == nil || *replacement.ID == *saved.ID || replacement.Revision != saved.Revision || replacement.SchemaRevision != saved.SchemaRevision || replacement.EditToken == "" || replacement.EditToken == saved.EditToken {
		t.Fatalf("expected a replacement document with the same revisions: old=%+v, new=%+v", saved, replacement)
	}
	call(http.MethodPatch, write(saved, "stale", "stale draft"), 409)
	if kept := call(http.MethodGet, "", 200); string(kept.Values["custom"]["note"]) != `"keep this"` || charges != 2 {
		t.Fatalf("stale edit changed the replacement document or quota: %+v, charges=%d", kept, charges)
	}
	call(http.MethodPatch, write(replacement, "update", "from the new editor"), 200)
}

func TestAdminCustomDataBoundary(t *testing.T) {
	db := pgtest.Pool(t)
	store, user := pgtest.Store(t, db), uuid.New()
	service := customdata.New(customdata.Deps{Metaobjects: customdata.Metaobjects{DB: db, CursorRoot: "test", Usage: func(context.Context, pgx.Tx, int64, int64) error { return nil }}})
	router := chi.NewRouter()
	router.Use(func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Header.Get("Authorization") == "test" {
				r = r.WithContext(identity.WithStore(r.Context(), user, store))
			}
			next.ServeHTTP(w, r)
		})
	})
	api := humachi.New(router, huma.DefaultConfig("test", "1"))
	NewHandler(service).Register(api)
	run := func(method, path, body string, auth bool) *httptest.ResponseRecorder {
		t.Helper()
		r := httptest.NewRequest(method, path, strings.NewReader(body))
		r.Header.Set("Content-Type", "application/json")
		if auth {
			r.Header.Set("Authorization", "test")
		}
		w := httptest.NewRecorder()
		router.ServeHTTP(w, r)
		return w
	}
	for _, path := range []string{"/api/v1/custom-data/types", "/api/v1/custom-data/contexts/metaobject/9?locale=fr_FR"} {
		if w := run("GET", path, "", false); w.Code != 401 {
			t.Fatal(path, w.Code)
		}
	}
	create := `{"idempotency_key":"bundle-1","expected_schema_revision":"0","type":"guide","name":"Guide","fields":[{"key":"title","name":"Title","value_type":"single_line_text_field"}]}`
	w := run("POST", "/api/v1/metaobject-definitions", create, true)
	if w.Code != 200 || w.Header().Get("Cache-Control") != "no-store" || !strings.Contains(w.Body.String(), `"key":"title"`) {
		t.Fatalf("create %d %s", w.Code, w.Body)
	}
	if replay := run("POST", "/api/v1/metaobject-definitions", create, true); replay.Body.String() != w.Body.String() {
		t.Fatal("lost create receipt", replay.Body)
	}
	if w := run("POST", "/api/v1/metaobject-definitions", strings.Replace(create, "bundle-1", "bundle-2", 1), true); w.Code != 409 {
		t.Fatalf("stale schema %d %s", w.Code, w.Body)
	}
	if w := run("PATCH", "/api/v1/metaobjects/9", `{"store_id":"evil","idempotency_key":"test","expected_schema_revision":"1","expected_revision":"1"}`, true); w.Code != 422 {
		t.Fatal(w.Code, w.Body)
	}
}

func TestAppendIdentityPreservesDuplicateKeysForBridgeRejection(t *testing.T) {
	body := appendIdentity([]byte(`{"operations":[{"op":"set","key":"json","value":{"x":1,"x":2}}]}`), map[string]string{"id": "9"})
	if !strings.Contains(string(body), `"x":1,"x":2`) {
		t.Fatal("duplicate keys hidden from authoritative validator")
	}
}

func TestAdminCustomDataCapabilities(t *testing.T) {
	call, store, _ := customDataFixture(t)
	got := customDataResponse[customdata.CDTypesResult](t, call(store, "GET", "/api/v1/custom-data/types", "", 200))
	if len(got.Types) != 64 || len(got.FieldDefinitions) != 17 {
		t.Fatalf("incomplete capabilities: %+v", got)
	}
	kinds := map[string]string{"number_integer": "", "number_decimal": "", "boolean": "", "date": "", "single_line_text_field": "", "id": "", "metaobject_reference": "metaobject", "mixed_reference": "metaobject", "product_reference": "product", "variant_reference": "variant", "page_reference": "page", "article_reference": "article", "collection_reference": "collection", "file_reference": "file", "blog_reference": "blog", "company_reference": "company", "order_reference": "order", "customer_reference": "customer", "image_reference": "image", "video_reference": "video", "email": "", "choice_list": ""}
	scalars := []string{"number_integer", "number_decimal", "boolean", "date", "date_time", "multi_line_text_field", "rich_text_field", "url", "link", "color", "money", "rating", "json", "language", "antenna_gain", "area", "battery_charge_capacity", "battery_energy_capacity", "capacitance", "concentration", "data_storage_capacity", "data_transfer_rate", "dimension", "display_density", "distance", "duration", "electric_current", "electrical_resistance", "energy", "frequency", "illuminance", "inductance", "luminous_flux", "mass_flow_rate", "power", "pressure", "resolution", "rotational_speed", "sound_level", "speed", "temperature", "thermal_power", "voltage", "volume", "volumetric_flow_rate", "weight"}
	for _, typ := range scalars {
		kinds[typ] = ""
	}
	for _, typ := range got.Types {
		kind, ok := kinds[typ.ValueType]
		if !ok || !typ.Supported || typ.Units == nil || typ.ValidationKeys == nil || typ.FilterOperators == nil || typ.CollectionOperators == nil ||
			(kind != "" && (typ.ReferenceKind == nil || *typ.ReferenceKind != kind || !typ.ListAllowed || typ.Editor == nil || *typ.Editor != "resource" || typ.LiquidValue == nil || *typ.LiquidValue != "reference")) {
			t.Fatalf("bad type capability: %+v", typ)
		}
		delete(kinds, typ.ValueType)
	}
	native := customdata.CDFieldDefinitionCapability{ValueTypes: []string{"single_line_text_field", "id", "metaobject_reference", "mixed_reference", "page_reference", "article_reference", "product_reference", "variant_reference", "file_reference", "collection_reference", "blog_reference", "company_reference", "order_reference", "customer_reference", "image_reference", "video_reference"}, CreateFields: []string{"namespace", "key", "name", "value_type", "is_list", "target_definition_ids", "validations"}, UpdateFields: []string{}}
	native.ValueTypes = append(append(native.ValueTypes, scalars...), "email", "choice_list")
	product := native
	product.ValueTypes = append([]string(nil), native.ValueTypes...)

	product.Deletable = true
	// Product and variant fields can be opened to the online store.
	product.CreateFields = []string{"namespace", "key", "name", "value_type", "is_list", "target_definition_ids", "validations", "public", "filterable", "position"}
	product.UpdateFields = []string{"public", "filterable", "position"}
	variant := native

	variant.CreateFields = product.CreateFields
	variant.UpdateFields = product.UpdateFields

	paired := native
	paired.CreateFields = append([]string(nil), native.CreateFields...)
	paired.CreateFields = append(paired.CreateFields, "copy_to_order")
	paired.UpdateFields = []string{"copy_to_order"}
	want := map[string]customdata.CDFieldDefinitionCapability{
		"customer":   {ValueTypes: native.ValueTypes, CreateFields: []string{"namespace", "key", "name", "value_type", "is_list", "target_definition_ids", "validations", "public"}, UpdateFields: []string{"public"}},
		"metaobject": {ValueTypes: []string{"single_line_text_field", "id", "metaobject_reference", "mixed_reference"}, CreateFields: []string{"key", "name", "value_type", "is_list", "required", "public", "filterable", "target_definition_ids"}, UpdateFields: []string{}},
		"product":    product, "variant": variant, "page": native, "article": native, "shop": native,
		"collection": native, "file": native, "order": paired, "transfer": native, "market": native, "location": native, "blog": native, "draft_order": paired, "company": native, "company_location": native,
	}
	if !reflect.DeepEqual(got.FieldDefinitions, want) {
		t.Fatalf("owner capabilities: %+v", got.FieldDefinitions)
	}
}

func TestAdminCustomDataIncomingReferences(t *testing.T) {
	call, store, otherStore := customDataFixture(t)
	def := customDataResponse[customdata.CDDefinitionsGetResult](t, call(store, "POST", "/api/v1/metaobject-definitions", `{"idempotency_key":"target-def","expected_schema_revision":"0","type":"target","name":"Target"}`, 200))
	sourceBody := fmt.Sprintf(`{"idempotency_key":"source-def","expected_schema_revision":"1","type":"source","name":"Source","fields":[{"key":"first","name":"First","value_type":"metaobject_reference","is_list":true,"target_definition_ids":[%q]},{"key":"second","name":"Second","value_type":"metaobject_reference","is_list":true,"target_definition_ids":[%q]}]}`, def.ID, def.ID)
	sourceDef := customDataResponse[customdata.CDDefinitionsGetResult](t, call(store, "POST", "/api/v1/metaobject-definitions", sourceBody, 200))
	entry := func(handle, definition, status, operations string) customdata.CDEntriesGetResult {
		body := fmt.Sprintf(`{"idempotency_key":%q,"expected_schema_revision":"2","definition_id":%q,"handle":%q,"status":%q,"operations":%s}`, handle, definition, handle, status, operations)
		return customDataResponse[customdata.CDEntriesGetResult](t, call(store, "POST", "/api/v1/metaobjects", body, 200))
	}
	target := entry("target", def.ID, "active", "[]")
	other := entry("other", def.ID, "active", "[]")
	empty := entry("empty", def.ID, "active", "[]")
	draft := entry("draft", def.ID, "draft", "[]")
	deleted := entry("deleted", def.ID, "active", "[]")
	one := entry("one", sourceDef.ID, "active", fmt.Sprintf(`[{"op":"set","key":"first","value":[{"kind":"metaobject","id":%q},{"kind":"metaobject","id":%q}]},{"op":"set","key":"second","value":[{"kind":"metaobject","id":%q}]}]`, other.ID, target.ID, target.ID))
	two := entry("two", sourceDef.ID, "active", fmt.Sprintf(`[{"op":"set","key":"first","value":[{"kind":"metaobject","id":%q}]}]`, target.ID))
	call(store, "DELETE", "/api/v1/metaobjects/"+deleted.ID, fmt.Sprintf(`{"idempotency_key":"remove","expected_schema_revision":"2","expected_revision":%q}`, deleted.Revision), 200)

	base := "/api/v1/custom-data/references?first=1&target_kind="
	path := base + "metaobject&target_id=" + target.ID
	want := []customdata.CDReferenceEdge{
		{SourceKind: "metaobject", SourceID: one.ID, FieldDefinitionID: sourceDef.Fields[0].ID, ContextID: "0", Position: 1, TargetKind: "metaobject", TargetID: target.ID},
		{SourceKind: "metaobject", SourceID: one.ID, FieldDefinitionID: sourceDef.Fields[1].ID, ContextID: "0", Position: 0, TargetKind: "metaobject", TargetID: target.ID},
		{SourceKind: "metaobject", SourceID: two.ID, FieldDefinitionID: sourceDef.Fields[0].ID, ContextID: "0", Position: 0, TargetKind: "metaobject", TargetID: target.ID},
	}
	pagePath := path
	for i, edge := range want {
		page := customDataResponse[customdata.CDReferencesResult](t, call(store, "GET", pagePath, "", 200))
		if !reflect.DeepEqual(page.Nodes, []customdata.CDReferenceEdge{edge}) || page.PageInfo.HasNextPage != (i < len(want)-1) || page.PageInfo.EndCursor == nil || page.Coverage != "merchant_custom_data" || page.SchemaRevision != "2" {
			t.Fatalf("page %d: %+v", i, page)
		}
		after := "&after=" + url.QueryEscape(*page.PageInfo.EndCursor)
		if i == 0 {
			call(store, "GET", base+"metaobject&target_id="+other.ID+after, "", 422)
			call(store, "GET", base+"product&target_id="+target.ID+after, "", 422)
		}
		pagePath = path + after
	}
	for _, path := range []string{pagePath, base + "metaobject&target_id=" + empty.ID, base + "product&target_id=" + target.ID, "/api/v1/custom-data/references?target_kind=metaobject&target_id=" + draft.ID + "&first=25"} {
		page := customDataResponse[customdata.CDReferencesResult](t, call(store, "GET", path, "", 200))
		if page.Nodes == nil || len(page.Nodes) != 0 || page.PageInfo != (customdata.CDReferencesResultPageInfo{}) || page.Coverage != "merchant_custom_data" || page.SchemaRevision != "2" {
			t.Fatalf("empty page: %+v", page)
		}
	}
	call(otherStore, "GET", path, "", 404)
	call(otherStore, "GET", base+"metaobject&target_id="+draft.ID, "", 404)
	call(store, "GET", base+"metaobject&target_id="+deleted.ID, "", 404)
	call(store, "GET", base+"metaobject&target_id=9223372036854775807", "", 404)
	call(store, "GET", base+"metaobject&target_id=9999999999999999999", "", 422)
	call(store, "GET", base+"shop&target_id="+target.ID, "", 422)
	call(store, "GET", strings.Replace(path, "first=1", "first=51", 1), "", 422)
}

func TestAdminCustomDataDefinitionUpdateSnapshot(t *testing.T) {
	call, store, _ := customDataFixture(t)
	title := `{"key":"title","name":"Title","value_type":"single_line_text_field","required":true,"public":true}`
	code := `{"key":"code","name":"Code","value_type":"id"}`
	create := `{"idempotency_key":"create","expected_schema_revision":"0","type":"guide","name":"Guide","fields":[` + title + "," + code + `]}`
	def := customDataResponse[customdata.CDDefinitionsGetResult](t, call(store, "POST", "/api/v1/metaobject-definitions", create, 200))
	for i, field := range def.Fields {
		if field.Position == nil || *field.Position != i {
			t.Fatalf("metaobject field %d position: %v", i, field.Position)
		}
	}
	path := "/api/v1/metaobject-definitions/" + def.ID
	update := func(key, fields string, status int) *httptest.ResponseRecorder {
		body := fmt.Sprintf(`{"idempotency_key":%q,"expected_revision":%q,"expected_schema_revision":%q,"name":"Renamed","storefront_access":"public_read"%s}`, key, def.Revision, def.SchemaRevision, fields)
		return call(store, "PATCH", path, body, status)
	}
	def = customDataResponse[customdata.CDDefinitionsGetResult](t, update("omit", "", 200))
	title = fmt.Sprintf(`{"id":%q,"expected_revision":"1",%s`, def.Fields[0].ID, title[1:])
	for key, fields := range map[string]string{
		"modified":             strings.Replace(title, "Title", "Changed", 1) + "," + code,
		"added":                title + "," + code + `,{"key":"extra","name":"Extra","value_type":"id"}`,
		"removed":              title,
		"empty":                "",
		"reordered":            code + "," + title,
		"conflicting_revision": strings.Replace(title, `"expected_revision":"1"`, `"expected_revision":"2"`, 1) + "," + code,
		"unsupported":          strings.Replace(title, `"required":true`, `"description":"extra","required":true`, 1) + "," + code,
	} {
		if w := update(key, `,"fields":[`+fields+`]`, 422); !strings.Contains(w.Body.String(), "merqa_custom_data_unsupported_operation") {
			t.Fatalf("%s: %s", key, w.Body)
		}
	}
	snapshot := `,"fields":[` + title + "," + code + `]`
	w := update("unchanged", snapshot, 200)
	got := customDataResponse[customdata.CDDefinitionsGetResult](t, w)
	if got.Name != "Renamed" || got.StorefrontAccess != "public_read" || got.Revision != "3" || !reflect.DeepEqual(got.Fields, def.Fields) {
		t.Fatalf("updated definition: %+v", got)
	}
	if replay := update("unchanged", snapshot, 200); replay.Body.String() != w.Body.String() {
		t.Fatalf("snapshot replay: %s", replay.Body)
	}
}

func customDataFixture(t *testing.T) (func(uuid.UUID, string, string, string, int) *httptest.ResponseRecorder, uuid.UUID, uuid.UUID) {
	t.Helper()
	db := pgtest.Pool(t)
	peerDB := pgtest.IsolatedPool(t)
	store, otherStore, user := pgtest.Store(t, db), pgtest.Store(t, peerDB), uuid.New()
	service := customdata.New(customdata.Deps{Metaobjects: customdata.Metaobjects{DB: db, CursorRoot: "custom-data-test", Usage: func(context.Context, pgx.Tx, int64, int64) error { return nil }}})
	router := chi.NewRouter()
	NewHandler(service).Register(humachi.New(router, huma.DefaultConfig("test", "1")))
	peerRouter := chi.NewRouter()
	NewHandler(customdata.New(customdata.Deps{Metaobjects: customdata.Metaobjects{DB: peerDB, CursorRoot: "custom-data-test"}})).Register(humachi.New(peerRouter, huma.DefaultConfig("test", "1")))
	return func(store uuid.UUID, method, path, body string, status int) *httptest.ResponseRecorder {
		t.Helper()
		r := httptest.NewRequest(method, path, strings.NewReader(body))
		r.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		target := router
		if store == otherStore {
			target = peerRouter
		}
		target.ServeHTTP(w, r.WithContext(identity.WithStore(r.Context(), user, store)))
		if w.Code != status {
			t.Fatalf("%s %s: got %d, want %d: %s", method, path, w.Code, status, w.Body)
		}
		return w
	}, store, otherStore
}

func customDataResponse[T any](t *testing.T, w *httptest.ResponseRecorder) T {
	t.Helper()
	var out struct{ Data T }
	if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	return out.Data
}

func TestUnsupportedNativeFieldCommands(t *testing.T) {
	db := pgtest.Pool(t)
	store := pgtest.Store(t, db)
	user := uuid.New()
	router := chi.NewRouter()
	NewHandler(customdata.New(customdata.Deps{Metaobjects: customdata.Metaobjects{DB: db}})).Register(humachi.New(router, huma.DefaultConfig("test", "1")))
	check := func(t *testing.T, method, path, body string) {
		t.Helper()
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req.WithContext(identity.WithStore(req.Context(), user, store)))
		reason := "merqa_custom_data_unsupported_operation"
		if strings.Contains(body, `"sortable":true`) || strings.Contains(body, `"searchable":true`) {
			reason = "validation failed"
		}
		if w.Code != 422 || !strings.Contains(w.Body.String(), reason) {
			t.Fatalf("%d %s", w.Code, w.Body)
		}
	}
	for _, tc := range []struct{ name, method, suffix, extra string }{
		{"sortable", "PATCH", "", `,"sortable":true`},
		{"searchable", "PATCH", "", `,"searchable":true`},
		{"translatable", "PATCH", "", `,"translatable":true`},
		{"retry", "POST", "/reindex", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			check(t, tc.method, "/api/v1/metafield-definitions/9"+tc.suffix, `{"idempotency_key":"filter-retry","expected_schema_revision":"0","expected_revision":"2"`+tc.extra+`}`)
		})
	}
	for _, tc := range []struct{ name, method, path, body string }{
		{"create", "POST", "/api/v1/metafield-definitions", `{"idempotency_key":"cc-create","expected_schema_revision":"4","owner_type":"product","namespace":"custom","key":"size","name":"Size","value_type":"number_integer","collection_condition":true}`},
		{"enable", "PATCH", "/api/v1/metafield-definitions/9", `{"idempotency_key":"cc-on","expected_schema_revision":"4","expected_revision":"2","collection_condition":true}`},
		{"disable", "PATCH", "/api/v1/metafield-definitions/9", `{"idempotency_key":"cc-off","expected_schema_revision":"4","expected_revision":"2","collection_condition":false}`},
		{"create default", "POST", "/api/v1/metafield-definitions", `{"idempotency_key":"cc-default","expected_schema_revision":"4","owner_type":"product","namespace":"custom","key":"size","name":"Size","value_type":"number_integer","position":3,"filterable":true,"public":false}`},
	} {
		t.Run(tc.name, func(t *testing.T) { check(t, tc.method, tc.path, tc.body) })
	}
}

func TestNativeFilterSettings(t *testing.T) {
	call, store, _ := customDataFixture(t)
	path := "/api/v1/metafield-definitions"
	body := `{"idempotency_key":"variant-rate","expected_schema_revision":"0","owner_type":"variant","namespace":"custom","key":"rate","name":"Rate","value_type":"number_decimal","public":true,"filterable":true,"position":3}`
	f := customDataResponse[customdata.CDFieldsGetResult](t, call(store, "POST", path, body, 200))
	if !f.Filterable || f.Position == nil || *f.Position != 3 || f.IndexState != "ready" {
		t.Fatal(f)
	}
	body = fmt.Sprintf(`{"idempotency_key":"disable-rate","expected_schema_revision":%q,"expected_revision":%q,"filterable":false}`, f.SchemaRevision, f.Revision)
	f = customDataResponse[customdata.CDFieldsGetResult](t, call(store, "PATCH", path+"/"+f.ID, body, 200))
	if f.Filterable || f.Position == nil || *f.Position != 3 || !f.Public || f.IndexState != "disabled" {
		t.Fatal(f)
	}
}

// Keep raw JSON to distinguish a missing position from an explicit null.
type fieldPosition struct {
	ID       string          `json:"id"`
	Position json.RawMessage `json:"position"`
}

func TestNativePositionClear(t *testing.T) {
	call, store, _ := customDataFixture(t)
	const base = "/api/v1/metafield-definitions"
	body := `{"idempotency_key":"fabric-create","expected_schema_revision":"0","owner_type":"product","namespace":"custom","key":"fabric","name":"Fabric","value_type":"single_line_text_field","position":0}`
	f := customDataResponse[fieldPosition](t, call(store, "POST", base, body, 200))
	if string(f.Position) != "0" {
		t.Fatal(string(f.Position))
	}
	path := base + "/" + f.ID
	body = `{"idempotency_key":"fabric-clear","expected_schema_revision":"1","expected_revision":"1","position":null}`
	for _, r := range []*httptest.ResponseRecorder{call(store, "PATCH", path, body, 200), call(store, "GET", path, "", 200)} {
		got := customDataResponse[fieldPosition](t, r)
		if string(got.Position) != "null" {
			t.Fatalf("expected explicit null: %s", r.Body)
		}
	}
	list := customDataResponse[struct{ Nodes []fieldPosition }](t, call(store, "GET", base+"?owner_type=product", "", 200))
	if len(list.Nodes) != 1 || string(list.Nodes[0].Position) != "null" {
		t.Fatal(list)
	}
}

func TestNativePositionOmitted(t *testing.T) {
	for name, extra := range map[string]string{"omitted": "", "null": `,"position":null`} {
		t.Run(name, func(t *testing.T) {
			call, store, _ := customDataFixture(t)
			const base = "/api/v1/metafield-definitions"
			body := `{"idempotency_key":"fit-create","expected_schema_revision":"0","owner_type":"variant","namespace":"custom","key":"fit","name":"Fit","value_type":"single_line_text_field"` + extra + `}`
			f := customDataResponse[fieldPosition](t, call(store, "POST", base, body, 200))
			if string(f.Position) != "null" {
				t.Fatal(string(f.Position))
			}
			path := base + "/" + f.ID
			call(store, "PATCH", path, `{"idempotency_key":"fit-set","expected_schema_revision":"1","expected_revision":"1","position":65535}`, 200)
			call(store, "PATCH", path, `{"idempotency_key":"fit-open","expected_schema_revision":"2","expected_revision":"2","public":true}`, 200)
			got := customDataResponse[fieldPosition](t, call(store, "GET", path, "", 200))
			if string(got.Position) != "65535" {
				t.Fatal(string(got.Position))
			}
		})
	}
}

func TestInvalidMetafieldOperationPath(t *testing.T) {
	db := pgtest.Pool(t)
	ctx, store := t.Context(), pgtest.Store(t, db)
	if _, err := db.Exec(ctx, `INSERT INTO commerce.products(id,title,slug,product_kind,status) VALUES(7,'Hat','hat','simple','active');
 INSERT INTO commerce.native_field_definitions(owner_type,namespace,key,name,value_type,is_list) VALUES('product','custom','note','Note','single_line_text_field',false),('product','custom','size','Size','number_integer',false)`); err != nil {
		t.Fatal(err)
	}
	service := customdata.New(customdata.Deps{Metaobjects: customdata.Metaobjects{DB: db, CursorRoot: "test", Usage: func(context.Context, pgx.Tx, int64, int64) error { return nil }}})
	router := chi.NewRouter()
	NewHandler(service).Register(humachi.New(router, huma.DefaultConfig("test", "1")))
	body := fmt.Sprintf(`{"idempotency_key":"invalid-value","expected_revision":"0","expected_schema_revision":"2","operations":[{"op":"set","namespace":"custom","key":"size","value":"1"},{"op":"set","namespace":"custom","key":"note","value":%q}]}`, strings.Repeat("x", 256))
	req := httptest.NewRequest("PATCH", "/api/v1/metafields/product/7", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	router.ServeHTTP(w, req.WithContext(identity.WithStore(ctx, uuid.New(), store)))
	for _, want := range []string{"merqa_custom_data_invalid", "custom.note", "255", "body.operations[1].value"} {
		if w.Code != 422 || !strings.Contains(w.Body.String(), want) {
			t.Fatal(w.Code, w.Body.String())
		}
	}
}

func TestOrderDefinitionPair(t *testing.T) {
	call, store, _ := customDataFixture(t)
	const path = "/api/v1/metafield-definitions"
	body := `{"idempotency_key":"pair","expected_schema_revision":"0","owner_type":"draft_order","namespace":"custom","key":"note","name":"Note","value_type":"multi_line_text_field","copy_to_order":true}`
	draft := customDataResponse[customdata.CDFieldsGetResult](t, call(store, "POST", path, body, 200))
	if !draft.CopyToOrder {
		t.Fatal(draft)
	}
	read := func(owner string, enabled bool) customdata.CDFieldsGetResult {
		t.Helper()
		list := customDataResponse[customdata.CDFieldsListResult](t, call(store, "GET", path+"?owner_type="+owner, "", 200))
		if len(list.Nodes) != 1 || list.Nodes[0].CopyToOrder != enabled {
			t.Fatalf("%s: %+v", owner, list)
		}
		f := customDataResponse[customdata.CDFieldsGetResult](t, call(store, "GET", path+"/"+list.Nodes[0].ID, "", 200))
		if f.OwnerType != owner || f.Key != draft.Key || f.ValueType != draft.ValueType || f.CopyToOrder != enabled {
			t.Fatal(f)
		}
		return f
	}
	for i, owner := range []string{"order", "draft_order"} {
		enabled := i == 1
		f := read(owner, !enabled)
		patch := fmt.Sprintf(`{"idempotency_key":"toggle-%d","expected_schema_revision":%q,"expected_revision":%q,"copy_to_order":%t}`, i, f.SchemaRevision, f.Revision, enabled)
		got := customDataResponse[customdata.CDFieldsGetResult](t, call(store, "PATCH", path+"/"+f.ID, patch, 200))
		if got.CopyToOrder != enabled {
			t.Fatal(got)
		}
		read("order", enabled)
		read("draft_order", enabled)
	}
}
