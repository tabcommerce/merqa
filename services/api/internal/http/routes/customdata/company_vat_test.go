package customdata

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/danielgtaylor/huma/v2"
	"github.com/danielgtaylor/huma/v2/adapters/humachi"
	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"

	"tabcommerce.io/api/internal/http/identity"
	"tabcommerce.io/api/internal/http/routes/team"
	"tabcommerce.io/api/internal/modules/accounts"
	"tabcommerce.io/api/internal/modules/customdata"
	"tabcommerce.io/platform/pgtest"
)

type vatRegistryStub struct{ calls int }

func (r *vatRegistryStub) Check(_ context.Context, country, id string) (string, error) {
	r.calls++
	if id == "FR123" && country == "FR" {
		return "valid", nil
	}
	return "invalid", nil
}

func TestCompanyVATProfile(t *testing.T) {
	db := pgtest.IsolatedPool(t)
	ctx, store := t.Context(), pgtest.Store(t, db)
	router := chi.NewRouter()
	api := humachi.New(router, huma.DefaultConfig("test", "1"))
	team.NewHandler(nil).BeforeRegister(api)
	vat := new(vatRegistryStub)
	NewHandler(customdata.New(customdata.Deps{Metaobjects: customdata.Metaobjects{DB: db, VAT: vat}})).Register(api)
	call := func(path, body, permission string, want int) customdata.CompanyRecord {
		t.Helper()
		req := httptest.NewRequest("POST", "/api/v1/custom-data/companies"+path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		a := accounts.Access{UserID: uuid.New(), StoreID: store, Role: "staff", Permissions: []string{permission}}
		router.ServeHTTP(w, req.WithContext(identity.WithAccess(ctx, a)))
		if w.Code != want {
			t.Fatalf("%d want %d: %s", w.Code, want, w.Body)
		}
		var out struct{ Data customdata.CompanyRecord }
		if want == 200 {
			if path != "" && !strings.Contains(w.Body.String(), `"status":"valid"`) {
				t.Fatal(w.Body.String())
			}
			if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
				t.Fatal(err)
			}
		}
		return out.Data
	}
	const preview = `{"country":"FR","tax_id":"FR123"}`
	call("/validate-vat", preview, "customers.read", 403)
	call("/validate-vat", preview, "customers.write", 200)
	if vat.calls != 1 {
		t.Fatal("unexpected registry access", vat.calls)
	}
	if _, err := db.Exec(ctx, "INSERT INTO commerce.company_records(id,name) VALUES(71,'Books')"); err != nil {
		t.Fatal(err)
	}
	const policy = `"purchasing":{"buyers":{},"catalog":"","address":{"country":"FR","city":"Paris","postcode":"75001","address_1":"1 Place"},"flexible":false,"terms":30,"review":false,"deposit_percent":30,"reverse_charge":true}`
	const create = `{"id":"0","name":"North","parent":"71","expected_revision":"0","expected_schema_revision":"0","idempotency_key":"new","tax_id":"FR123",` + policy + `}`
	l := call("", create, "customers.write", 200)
	if l.VATStatus != "valid" || l.VATCheckedAt == "" || !l.Purchasing.ReverseCharge {
		t.Fatalf("missing verification: %+v", l)
	}
	call("", create, "customers.write", 200)
	update := `{"id":"` + l.ID + `","name":"North","parent":"71","expected_revision":"1","expected_schema_revision":"0","idempotency_key":"edit",`
	l = call("", update+policy+`}`, "customers.write", 200)
	if vat.calls != 2 || l.VATStatus != "valid" {
		t.Fatal("receipt replay or policy edit refreshed unchanged VAT", vat.calls)
	}
	update = strings.NewReplacer(`"edit"`, `"change"`, `"expected_revision":"1"`, `"expected_revision":"2"`).Replace(update)
	l = call("", update+`"tax_id":"FR456"}`, "customers.write", 200)
	if l.VATStatus != "invalid" || l.Purchasing.ReverseCharge || l.Purchasing.DepositPercent != 30 {
		t.Fatalf("stale or lost policy: %+v", l)
	}
	call("", strings.TrimSuffix(strings.Replace(create, `"new"`, `"spoof"`, 1), "}")+`,"vat_status":"valid"}`, "customers.write", 422)
}
