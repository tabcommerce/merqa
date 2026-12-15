package themes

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
	"tabcommerce.io/api/internal/modules/themes"
	"tabcommerce.io/platform/assetstore"
	"tabcommerce.io/platform/pgtest"
)

func TestBrowserCodeRouteIdentityAndReceipts(t *testing.T) {
	pool := pgtest.Pool(t)
	store := pgtest.Store(t, pool)
	peerDB := pgtest.IsolatedPool(t)
	other := pgtest.Store(t, peerDB)
	svc := themes.New(themes.Deps{DB: pool, Assets: assetstore.Dir{Root: t.TempDir()}, DevelopmentEnabled: true})
	th, e := svc.InstallStarter(context.Background(), store, "")
	if e != nil {
		t.Fatal(e)
	}
	view, e := svc.CodeContext(context.Background(), store, th.ID)
	if e != nil {
		t.Fatal(e)
	}
	router := chi.NewRouter()
	api := humachi.New(router, huma.DefaultConfig("test", "1"))
	NewHandler(svc).Register(api)
	peerRouter := chi.NewRouter()
	NewHandler(themes.New(themes.Deps{DB: peerDB, DevelopmentEnabled: true})).Register(humachi.New(peerRouter, huma.DefaultConfig("test", "1")))
	call := func(method, url, body string, tenant uuid.UUID) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, url, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		if tenant != uuid.Nil {
			req = req.WithContext(identity.WithStore(req.Context(), uuid.New(), tenant))
		}
		out := httptest.NewRecorder()
		if tenant == other {
			peerRouter.ServeHTTP(out, req)
		} else {
			router.ServeHTTP(out, req)
		}
		return out
	}
	url := "/api/v1/themes/" + th.ID.String() + "/code"
	if out := call("GET", url, "", uuid.Nil); out.Code != 401 {
		t.Fatalf("identity %d", out.Code)
	}
	if out := call("GET", url, "", other); out.Code != 404 {
		t.Fatalf("tenant %d", out.Code)
	}
	if out := call("GET", url, "", store); out.Code != 200 || out.Header().Get("Cache-Control") != "private, no-store" {
		t.Fatalf("read %d %s", out.Code, out.Body.String())
	}
	op := uuid.NewString()
	body := `{"operation_id":"` + op + `","base_revision_id":"` + view.Manifest.Revision.ID + `","path":"assets/route.css","content":"body { color: #123456; }"}`
	if out := call("POST", url, body[:len(body)-1]+`,"store_id":"`+other.String()+`"}`, store); out.Code != 422 {
		t.Fatalf("store injection: %d", out.Code)
	}
	out := call("POST", url, body, store)
	if out.Code != 200 {
		t.Fatalf("save %d %s", out.Code, out.Body.String())
	}
	var receipt struct{ Data themes.Upload }
	if e = json.Unmarshal(out.Body.Bytes(), &receipt); e != nil {
		t.Fatal(e)
	}
	if receipt.Data.State != "committed" {
		t.Fatal(receipt.Data)
	}
	opURL := "/api/v1/themes/code/operations/" + op
	if out = call("GET", opURL, "", other); out.Code != 404 {
		t.Fatalf("foreign receipt %d", out.Code)
	}
	if out = call("GET", opURL, "", store); out.Code != 200 || !strings.Contains(out.Body.String(), receipt.Data.RevisionID) {
		t.Fatalf("receipt %d %s", out.Code, out.Body.String())
	}
	if out = call("GET", "/api/v1/themes/code/revisions/"+receipt.Data.RevisionID+"/file?path=assets/route.css", "", store); out.Code != 200 || !strings.Contains(out.Body.String(), "#123456") {
		t.Fatalf("file %d %s", out.Code, out.Body.String())
	}
}
