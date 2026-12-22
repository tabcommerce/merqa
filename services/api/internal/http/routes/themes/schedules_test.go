package themes

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/danielgtaylor/huma/v2"
	"github.com/danielgtaylor/huma/v2/adapters/humachi"
	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"

	"tabcommerce.io/api/internal/http/identity"
	"tabcommerce.io/api/internal/modules/accounts"
	"tabcommerce.io/api/internal/modules/themes"
	"tabcommerce.io/platform/assetstore"
	"tabcommerce.io/platform/pgtest"
)

func TestThemeScheduleRoutes(t *testing.T) {
	pool := pgtest.Pool(t)
	store := pgtest.Store(t, pool)
	peerDB := pgtest.IsolatedPool(t)
	other := pgtest.Store(t, peerDB)
	svc := themes.New(themes.Deps{DB: pool, Assets: assetstore.Dir{Root: t.TempDir()}})
	live, e := svc.InstallStarter(context.Background(), store, "")
	if e != nil {
		t.Fatal(e)
	}
	draft, e := svc.Copy(context.Background(), store, live.ID, "")
	if e != nil {
		t.Fatal(e)
	}
	review, e := svc.PublicationReview(context.Background(), store, draft.ID, uuid.Nil)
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
	url := "/api/v1/themes/" + draft.ID.String() + "/schedule"
	req := themes.ScheduleRequest{PublishRequest: review.Request(uuid.New(), false), RunAt: time.Now().UTC().Add(time.Hour)}
	raw, _ := json.Marshal(req)
	if out := call("POST", url, string(raw), uuid.Nil); out.Code != 401 {
		t.Fatalf("identity %d", out.Code)
	}
	if out := call("POST", url, string(raw), other); out.Code != 404 {
		t.Fatalf("tenant %d", out.Code)
	}
	if out := call("POST", url, string(raw[:len(raw)-1])+`,"store_id":"`+other.String()+`"}`, store); out.Code != 422 {
		t.Fatalf("injected identity %d", out.Code)
	}
	if out := call("POST", url, string(raw), store); out.Code != 200 || out.Header().Get("Cache-Control") != "private, no-store" {
		t.Fatalf("schedule %d %s", out.Code, out.Body.String())
	}
	status := "/api/v1/themes/schedules/" + req.OperationID.String()
	if out := call("GET", status, "", other); out.Code != 404 {
		t.Fatalf("foreign receipt %d", out.Code)
	}
	if out := call("GET", "/api/v1/themes/schedules", "", store); out.Code != 200 {
		t.Fatalf("list %d %s", out.Code, out.Body.String())
	}
	if out := call("POST", status+"/cancel", "{}", store); out.Code != 200 || !strings.Contains(out.Body.String(), `"state":"cancelled"`) {
		t.Fatalf("cancel %d %s", out.Code, out.Body.String())
	}
	if out := call("POST", url, string(raw), store); out.Code != 200 || !strings.Contains(out.Body.String(), `"state":"cancelled"`) {
		t.Fatalf("replay %d %s", out.Code, out.Body.String())
	}
}

func TestPublishAndScheduleThemeWithNewScript(t *testing.T) {
	ctx := context.Background()
	pool := pgtest.Pool(t)
	store := pgtest.Store(t, pool)
	svc := themes.New(themes.Deps{DB: pool, DevelopmentEnabled: true, Assets: assetstore.Dir{Root: t.TempDir()}})
	live, err := svc.InstallStarter(ctx, store, "")
	if err != nil {
		t.Fatal(err)
	}
	view, err := svc.CodeContext(ctx, store, live.ID)
	if err != nil {
		t.Fatal(err)
	}
	js := "document.documentElement.dataset.ready='true'"
	receipt, err := svc.SaveCode(ctx, store, live.ID, themes.CodeSaveRequest{OperationID: uuid.New(), BaseRevisionID: uuid.MustParse(view.Manifest.Revision.ID), Path: "assets/ready.js", Content: &js})
	if err != nil {
		t.Fatal(err)
	}
	draft := uuid.MustParse(receipt.TargetThemeID)
	review, err := svc.PublicationReview(ctx, store, draft, uuid.Nil)
	if err != nil {
		t.Fatal(err)
	}
	router := chi.NewRouter()
	NewHandler(svc).Register(humachi.New(router, huma.DefaultConfig("test", "1")))
	post := func(action string, body any, permissions []string, want int) {
		t.Helper()
		data, err := json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
		r := httptest.NewRequest("POST", "/api/v1/themes/"+draft.String()+"/"+action, strings.NewReader(string(data)))
		r.Header.Set("Content-Type", "application/json")
		r = r.WithContext(identity.WithAccess(ctx, accounts.Access{UserID: uuid.New(), StoreID: store, Role: "custom", Permissions: permissions}))
		w := httptest.NewRecorder()
		router.ServeHTTP(w, r)
		if w.Code != want {
			t.Fatalf("%s: got %d, want %d: %s", action, w.Code, want, w.Body.String())
		}
	}
	publisher := []string{"themes.write"}
	req := review.Request(uuid.New(), false)
	scheduled := themes.ScheduleRequest{PublishRequest: req, RunAt: time.Now().UTC().Add(time.Hour)}
	scheduled.OperationID = uuid.New()
	post("schedule", scheduled, publisher, 200)
	if _, err = svc.CancelSchedule(ctx, store, scheduled.OperationID); err != nil {
		t.Fatal(err)
	}
	post("publish", req, publisher, 200)
}
