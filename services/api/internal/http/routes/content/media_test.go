package content

import (
	"encoding/json"
	"log/slog"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/danielgtaylor/huma/v2"
	"github.com/danielgtaylor/huma/v2/adapters/humachi"
	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"

	"tabcommerce.io/api/internal/http/identity"
	"tabcommerce.io/api/internal/modules/audit"
	module "tabcommerce.io/api/internal/modules/content"
	"tabcommerce.io/api/internal/modules/media"
	"tabcommerce.io/platform/assetstore"
	"tabcommerce.io/platform/pgtest"
)

func TestRuntimeMediaSettingsAndRefusal(t *testing.T) {
	db := pgtest.Pool(t)
	store := pgtest.Store(t, db)
	for _, hosted := range []bool{false, true} {
		l := &media.Library{DB: db, Root: t.TempDir()}
		if hosted {
			l.Objects = &assetstore.R2{Bucket: "bucket", AccessKeyID: "private-access", SecretAccessKey: "private-secret"}
			l.PublicBase = "https://cdn.example.test"
		}
		r := chi.NewRouter()
		NewHandler(module.New(module.Deps{DB: db, Library: l})).Register(humachi.New(r, huma.DefaultConfig("test", "1")))
		request := func(method, path, body string, auth bool) *httptest.ResponseRecorder {
			req := httptest.NewRequest(method, path, strings.NewReader(body))
			if auth {
				req = req.WithContext(identity.WithStore(req.Context(), uuid.New(), store))
			}
			req.Header.Set("Content-Type", "application/json")
			w := httptest.NewRecorder()
			r.ServeHTTP(w, req)
			return w
		}
		if w := request("GET", "/api/v1/media-settings", "", false); w.Code != 401 {
			t.Fatal(w.Code)
		}
		w := request("GET", "/api/v1/media-settings", "", true)
		var view struct{ Data MediaSettings }
		if err := json.Unmarshal(w.Body.Bytes(), &view); err != nil || w.Code != 200 || view.Data.PlatformAvailable != hosted || view.Data.HostingOffered != hosted || view.Data.Version == "" || strings.Contains(w.Body.String(), "private-secret") {
			t.Fatal(w.Code, w.Body.String(), err)
		}
		for _, action := range []string{"test", "save"} {
			w = request("POST", "/api/v1/media-settings/"+action, `{"mode":"s3","endpoint":"","region":"","bucket":"","prefix":"","cdn_base":"","public_base":"","expected_version":"`+view.Data.Version+`","access_key":"private-access","secret_key":"private-secret"}`, true)
			if w.Code != 422 || !strings.Contains(w.Body.String(), "media_mode_unavailable") || strings.Contains(w.Body.String(), "private-secret") {
				t.Fatal(action, w.Code, w.Body.String())
			}
		}
	}
}

func TestManagedStorageRejectsProbeAndSave(t *testing.T) {
	t.Setenv("MERQA_MANAGED_MEDIA", "1")
	t.Setenv("MERQA_HOST_PURGE_URL", "https://host.example.test/purge")
	r := chi.NewRouter()
	NewHandler(module.New(module.Deps{DB: pgtest.Pool(t)})).Register(humachi.New(r, huma.DefaultConfig("test", "1")))
	for _, action := range []string{"", "/test", "/save"} {
		method := "POST"
		if action == "" {
			method = "GET"
		}
		req := httptest.NewRequest(method, "/api/v1/media-settings"+action, strings.NewReader(`{"mode":"s3","endpoint":"","region":"","bucket":"","prefix":"","cdn_base":"","public_base":"","expected_version":"00000000-0000-0000-0000-000000000000"}`))
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req.WithContext(identity.WithStore(req.Context(), uuid.New(), uuid.New())))
		if action == "" {
			if w.Code != 200 || !strings.Contains(w.Body.String(), `"storage_managed":true`) || !strings.Contains(w.Body.String(), `"cdn_managed":true`) {
				t.Fatal(w.Code, w.Body.String())
			}
		} else if w.Code != 403 {
			t.Fatal(action, w.Code, w.Body.String())
		}
	}
}

func TestMediaCleanupReview(t *testing.T) {
	ctx, db := t.Context(), pgtest.Pool(t)
	store, user, generation, token := pgtest.Store(t, db), uuid.New(), uuid.New(), uuid.New()
	if _, err := db.Exec(ctx, `INSERT INTO users(id,email,name,password_hash) VALUES($1,'reviewer@example.org','reviewer','hash')`, user); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(ctx, `INSERT INTO commerce.media_cleanup(storage_key,storage_revision,backend,generation,operation,lease,lease_until,attempts,review_reason)
	  VALUES('private-object',gen_random_uuid(),'local:private-root',$1,'delete',$2,now(),1,'storage_changed')`, generation, token); err != nil {
		t.Fatal(err)
	}
	r := chi.NewRouter()
	l := &media.Library{DB: db, Root: t.TempDir()}
	log := audit.New(audit.Deps{DB: db, Logger: slog.Default()})
	NewHandler(module.New(module.Deps{DB: db, Library: l, Audit: log})).Register(humachi.New(r, huma.DefaultConfig("test", "1")))
	if _, err := db.Exec(ctx, `INSERT INTO commerce.media_files(id,name,mime_type,url) VALUES(42,'Test','image/png','/image');
	 INSERT INTO commerce.collections(title,mode,image_id) VALUES('Collection','manual',42)`); err != nil {
		t.Fatal(err)
	}
	blocked := httptest.NewRecorder()
	req := httptest.NewRequest("DELETE", "/api/v1/files/42?expected_version=1", nil)
	r.ServeHTTP(blocked, req.WithContext(identity.WithStore(req.Context(), user, store)))
	if blocked.Code != 409 || !strings.Contains(blocked.Body.String(), "media_in_use") {
		t.Fatal("file deletion conflict", blocked.Code, blocked.Body.String())
	}
	const path = "/api/v1/media-settings/cleanup"
	request := func(method, suffix, body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, path+suffix, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req.WithContext(identity.WithStore(req.Context(), user, store)))
		return w
	}
	w := request("GET", "", "")
	if w.Code != 200 || strings.Contains(w.Body.String(), "private-") || !strings.Contains(w.Body.String(), token.String()) {
		t.Fatal(w.Code, w.Body.String())
	}
	resolve := func(decision string, want int) {
		t.Helper()
		w := request("POST", "/"+generation.String(), `{"decision":"`+decision+`","review_token":"`+token.String()+`"}`)
		if w.Code != want {
			t.Fatal(decision, w.Code, w.Body.String())
		}
	}
	resolve("retry_verified", 409)
	resolve("retain_obsolete_backend", 204)
	resolve("retain_obsolete_backend", 409)
	var ok bool
	if err := db.QueryRow(ctx, `SELECT NOT EXISTS(SELECT FROM commerce.media_cleanup)
	AND (SELECT count(*) FROM audit_events WHERE user_id=$1 AND action='media.cleanup_retain_obsolete_backend' AND resource_id=$2)=1`, user, generation.String()).Scan(&ok); err != nil || !ok {
		t.Fatal("retention must commit with one audit event", err)
	}
}
