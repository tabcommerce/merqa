package commerce

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http/httptest"
	"strconv"
	"testing"

	"github.com/danielgtaylor/huma/v2"
	"github.com/danielgtaylor/huma/v2/adapters/humachi"
	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"

	"tabcommerce.io/api/internal/http/identity"
	"tabcommerce.io/api/internal/modules/audit"
	module "tabcommerce.io/api/internal/modules/commerce"
	"tabcommerce.io/api/internal/modules/content"
	"tabcommerce.io/platform/pgtest"
)

func TestPolicyPageAndSlotSaveTogether(t *testing.T) {
	db := pgtest.IsolatedPool(t)
	store := pgtest.Store(t, db)
	ctx := t.Context()
	svc := module.New(module.Deps{DB: db, Record: func(_ context.Context, _ audit.Actor, w audit.Write, _ error) {
		if w.Request != nil {
			t.Error("policy payload in audit")
		}
	}})
	router := chi.NewRouter()
	NewHandler(svc).Register(humachi.New(router, huma.DefaultConfig("test", "1")))
	snapshot := func() (string, string) {
		t.Helper()
		v, err := svc.Get(ctx, store, "policies")
		if err != nil {
			t.Fatal(err)
		}
		for _, f := range v.Fields {
			if f.ID == "returns_page" {
				return v.Version, f.Value
			}
		}
		t.Fatal("missing returns slot")
		return "", ""
	}
	initial, _ := snapshot()
	in := map[string]any{"expected_version": initial, "idempotency_key": uuid.NewString(), "entry": content.ContentInput{Title: "Returns", Slug: "returns", Content: "<p>Within 14 days</p>", Status: "publish"}}
	save := func(auth bool, want int) content.ContentEntry {
		t.Helper()
		body, err := json.Marshal(in)
		if err != nil {
			t.Fatal(err)
		}
		req := httptest.NewRequest("PUT", "/api/v1/commerce/policies/returns", bytes.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		if auth {
			req = req.WithContext(identity.WithStore(req.Context(), uuid.New(), store))
		}
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)
		if w.Code != want {
			t.Fatalf("expected %d got %d %s", want, w.Code, w.Body.String())
		}
		var out struct{ Data content.ContentEntry }
		if want == 200 {
			if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
				t.Fatal(err)
			}
		}
		return out.Data
	}
	save(false, 401)
	valid := in["entry"]
	in["entry"] = content.ContentInput{Title: "Empty", Slug: "empty", Content: "<p><br>&nbsp;</p>", Status: "publish"}
	save(true, 422)
	in["entry"] = valid
	// Deliberately fail the assignment after page creation. No page or command receipt may survive.
	if _, err := db.Exec(ctx, `ALTER TABLE commerce.store_settings ADD CONSTRAINT refuse_returns CHECK (checkout_settings#>>'{policies,returns_page}' IS NULL)`); err != nil {
		t.Fatal(err)
	}
	save(true, 500)
	var count int
	if err := db.QueryRow(ctx, "SELECT count(*) FROM commerce.content_entries WHERE slug='returns'").Scan(&count); err != nil || count != 0 {
		t.Fatalf("orphan page %d %v", count, err)
	}
	if _, err := db.Exec(ctx, "ALTER TABLE commerce.store_settings DROP CONSTRAINT refuse_returns"); err != nil {
		t.Fatal(err)
	}
	page := save(true, 200)
	version, slot := snapshot()
	if slot != strconv.FormatInt(page.ID, 10) || version == initial || page.URL != "/pages/returns" || page.Content != "<p>Within 14 days</p>" || page.Version == "" {
		t.Fatalf("slot %s page %+v", slot, page)
	}
	if save(true, 200) != page {
		t.Fatal("replay changed the saved page")
	}
	if _, err := db.Exec(ctx, "UPDATE commerce.content_entries SET seo_title='Preserved', template_suffix='details' WHERE id=$1", page.ID); err != nil {
		t.Fatal(err)
	}
	in["entry"] = content.ContentInput{Title: "Returns", Slug: "changed", Content: "<p>Within 30 days</p>", Status: "publish"}
	in["page_id"], in["page_version"], in["expected_version"] = page.ID, page.Version, version
	save(true, 409) // reused key for a different change
	in["idempotency_key"] = uuid.NewString()
	in["expected_version"] = initial
	save(true, 409) // stale slot
	in["expected_version"] = version
	changed := save(true, 200)
	if changed.ID != page.ID || changed.URL != page.URL || changed.SEOTitle != "Preserved" || changed.TemplateSuffix != "details" || changed.Version == page.Version || changed.Content != "<p>Within 30 days</p>" {
		t.Fatalf("changed: %+v", changed)
	}
	in["idempotency_key"] = uuid.NewString()
	in["expected_version"], _ = snapshot()
	save(true, 409) // stale content
	delete(in, "page_id")
	delete(in, "page_version")
	save(true, 409) // abandoning an existing page would leave an orphan
	if _, err := db.Exec(ctx, "DELETE FROM commerce.content_entries WHERE id=$1", page.ID); err != nil {
		t.Fatal(err)
	}
	in["expected_version"], _ = snapshot()
	replaced := save(true, 200)
	if _, bound := snapshot(); replaced.ID == page.ID || bound != strconv.FormatInt(replaced.ID, 10) {
		t.Fatalf("deleted policy was not replaced: %+v", replaced)
	}
}
