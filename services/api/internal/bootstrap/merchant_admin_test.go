package bootstrap

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"slices"
	"sync/atomic"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"tabcommerce.io/api/internal/http/identity"
	"tabcommerce.io/api/internal/http/openapi"
	"tabcommerce.io/api/internal/http/routes/stores"
	"tabcommerce.io/api/internal/modules"
	"tabcommerce.io/api/internal/modules/accounts"
	"tabcommerce.io/api/internal/modules/team"
	"tabcommerce.io/api/internal/svc"
	"tabcommerce.io/platform/assetstore"
	platformhttp "tabcommerce.io/platform/http"
	"tabcommerce.io/platform/pgtest"
	"tabcommerce.io/platform/sealedbox"
)

type merchantAdminFixture struct {
	db      *pgxpool.Pool
	modules *modules.Services
	router  *chi.Mux
}

func newMerchantAdminFixture(sc *svc.ServiceContext) merchantAdminFixture {
	m := NewModules(sc)
	r := chi.NewRouter()
	r.Use(identity.Middleware(m.Accounts.Resolve, false))
	NewRegistry(sc, m).Register(openapi.NewAPI(r, "development", sc.Logger))
	return merchantAdminFixture{db: sc.DB, modules: m, router: r}
}

func (f merchantAdminFixture) signup(t *testing.T) (accounts.User, accounts.Session) {
	t.Helper()
	u, s, err := signUpVerified(t.Context(), f.modules, f.db, "Merchant acceptance", uuid.NewString()+"@example.test", "fixture-password-with-length")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { f.db.Exec(context.Background(), `DELETE FROM users WHERE id=$1`, u.ID) })
	return u, s
}

func (f merchantAdminFixture) request(method, path, token, body string, id uuid.UUID) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, path, bytes.NewBufferString(body))
	req.Header.Set(identity.StoreHeader, id.String())
	req.Header.Set("Content-Type", "application/json")
	req.AddCookie(&http.Cookie{Name: identity.CookieName, Value: token})
	w := httptest.NewRecorder()
	f.router.ServeHTTP(w, req)
	return w
}

func TestMerchantAdminAuthorization(t *testing.T) {
	ctx := context.Background()
	db := pgtest.Pool(t)
	key, _ := sealedbox.GenerateKey()
	sc := &svc.ServiceContext{DB: db, Now: time.Now, Logger: slog.Default(), SealingKey: key, Config: svc.Config{PreviewOrigin: "https://{token}.preview.test"}}
	f := newMerchantAdminFixture(sc)
	owner, _ := f.signup(t)
	staff, staffSession := f.signup(t)
	store := pgtest.Store(t, db)
	_, outsider := f.signup(t)
	if _, err := db.Exec(ctx, `INSERT INTO memberships(user_id,role) VALUES($1,'owner')`, owner.ID); err != nil {
		t.Fatal(err)
	}
	teams := team.New(team.Deps{DB: db, Now: time.Now})
	invite, err := teams.Invite(ctx, store, owner.ID, staff.Email, team.Assignment{Role: "staff"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = teams.Accept(ctx, staff.ID, invite.Token); err != nil {
		t.Fatal(err)
	}
	request := f.request
	for _, tc := range []struct {
		method, path, body string
		want               int
	}{
		{"POST", "/api/v1/products/csv/preview", `{"csv":"id,name\n,Fixture product"}`, 200},
		{"POST", "/api/v1/products/batch-read", `{"ids":[1]}`, 200},
		{"GET", "/api/v1/orders", "", 200},
		{"GET", "/api/v1/store/export", "", 403},
		{"GET", "/api/v1/store/exit", "", 403},
		{"POST", "/api/v1/store/exit", `{"native_fallback_confirmed":true}`, 403},
		{"DELETE", "/api/v1/store", `{"confirm_store_id":"` + store.String() + `"}`, 405},
	} {
		if w := request(tc.method, tc.path, staffSession.Token, tc.body, store); w.Code != tc.want {
			t.Errorf("staff %s %s: %d %s", tc.method, tc.path, w.Code, w.Body.String())
		}
	}
	preview := request("POST", "/api/v1/orders/shipments-preview", staffSession.Token, `{"ids":[1]}`, store)
	if preview.Code != http.StatusOK {
		t.Fatalf("staff shipment preview: %d %s", preview.Code, preview.Body.String())
	}
	if w := request("GET", "/api/v1/store/exit", outsider.Token, "", store); w.Code != 403 {
		t.Fatal("cross-store owner access", w.Code)
	}
	revision := func() int64 {
		var v int64
		if err := db.QueryRow(ctx, `SELECT revision FROM team_members WHERE user_id=$1`, staff.ID).Scan(&v); err != nil {
			t.Fatal(err)
		}
		return v
	}
	if err = teams.Update(ctx, store, owner.ID, staff.ID, team.Assignment{Role: "marketer"}, revision()); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{"/api/v1/products/csv/preview", "/api/v1/products/batch-edit", "/api/v1/orders/manual", "/api/v1/orders/manual/shipping-tax", "/api/v1/orders/shipments-preview", "/api/v1/orders/shipments-batch"} {
		if w := request("POST", path, staffSession.Token, `{}`, store); w.Code != 403 {
			t.Errorf("marketer %s: %d", path, w.Code)
		}
	}
	if err = teams.Remove(ctx, store, owner.ID, staff.ID, revision()); err != nil {
		t.Fatal(err)
	}
	if w := request("POST", "/api/v1/products/batch-read", staffSession.Token, `{"ids":[1]}`, store); w.Code != 403 {
		t.Fatal("removed staff retained access", w.Code)
	}
}

func TestMerchantAdminPrivacyAuthorization(t *testing.T) {
	const (
		archivePath  = "/api/v1/store/exit-archive"
		erasuresPath = "/api/v1/store/privacy/erasures"
		bucket       = "privacy-fixture"
		manifestName = "manifest.json"
		volumeName   = "app-data.json.part-000001"
		volume       = `{"fixture":"owner-only"}`
		customerID   = "9007199254740993"
		customerBody = `{"customer_id":"` + customerID + `"}`
	)
	ctx := t.Context()
	db := pgtest.Pool(t)
	store, foreignStore := pgtest.Store(t, db), uuid.New()
	phases := []struct {
		name, transition, email string
		generation              uuid.UUID
	}{
		{"billing_paused", `UPDATE stores SET billing_paused=true WHERE singleton`, "billing@example.test", uuid.New()},
		{"edge_paused", `UPDATE stores SET billing_paused=false,edge_paused=true WHERE singleton`, "edge@example.test", uuid.New()},
		{"pending_exit", `INSERT INTO store_exit(singleton) VALUES(true)`, "pending@example.test", uuid.New()},
		{"disconnected", `UPDATE store_exit SET phase='disconnected',completed_at=now() WHERE singleton`, "disconnected@example.test", uuid.New()},
	}
	volumeDigest := sha256.Sum256([]byte(volume))
	manifest := fmt.Sprintf(`{"members":[{"name":"app-data.json","bytes":%d,"sha256":"%x","parts":[{"name":%q,"bytes":%d,"sha256":"%x"}]}]}`,
		len(volume), volumeDigest, volumeName, len(volume), volumeDigest)
	objects := []struct{ name, body string }{{manifestName, manifest}, {volumeName, volume}}
	storageBodies := map[string]string{}
	for _, phase := range phases {
		prefix := "/" + bucket + "/exit/stores/" + store.String() + "/" + phase.generation.String() + "/"
		for _, object := range objects {
			storageBodies[prefix+object.name] = object.body
		}
	}
	var storageCalls atomic.Int64
	storage := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		storageCalls.Add(1)
		body, ok := storageBodies[r.URL.Path]
		if r.Method != http.MethodGet || !ok {
			http.NotFound(w, r)
			return
		}
		_, _ = io.WriteString(w, body)
	}))
	t.Cleanup(storage.Close)
	f := newMerchantAdminFixture(&svc.ServiceContext{DB: db, Now: time.Now, Logger: slog.Default(), Config: svc.Config{
		PreviewOrigin: "https://{token}.preview.test",
		ExitObjects:   assetstore.R2{Endpoint: storage.URL, Bucket: bucket, AccessKeyID: "test", SecretAccessKey: "test", HTTP: storage.Client()},
	}})
	owner, ownerSession := f.signup(t)
	employee, employeeSession := f.signup(t)
	_, foreignSession := f.signup(t)
	exec := func(t *testing.T, query string, args ...any) {
		t.Helper()
		if _, err := db.Exec(t.Context(), query, args...); err != nil {
			t.Fatal(err)
		}
	}
	exec(t, `INSERT INTO memberships(user_id,role) VALUES($1,'owner')`, owner.ID)
	// Only the verified connection's source is needed. No request goes to Woo.

	teams := team.New(team.Deps{DB: db, Now: time.Now})
	role, err := teams.CreateRole(ctx, store, owner.ID, team.RoleInput{Name: "Support", Permissions: []string{"customers.read", "customers.write"}})
	if err != nil {
		t.Fatal(err)
	}
	invite, err := teams.Invite(ctx, store, owner.ID, employee.Email, team.Assignment{Role: "custom", RoleID: &role.ID})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = teams.Accept(ctx, employee.ID, invite.Token); err != nil {
		t.Fatal(err)
	}
	call := func(t *testing.T, method, path, token, body string, storeID uuid.UUID, want int) *httptest.ResponseRecorder {
		t.Helper()
		w := f.request(method, path, token, body, storeID)
		if w.Code != want {
			t.Fatalf("%s %s: got %d, want %d: %s", method, path, w.Code, want, w.Body.String())
		}
		return w
	}
	t.Cleanup(func() {
		// Object receipts deliberately survive store deletion.
		if _, err := db.Exec(context.Background(), `DELETE FROM commerce.exit_archive_objects WHERE true`); err != nil {
			t.Error(err)
		}
	})
	manifestDigest := sha256.Sum256([]byte(manifest))
	var previousRequest uuid.UUID
	var objectPath, erasurePath string
	for _, phase := range phases {
		exec(t, phase.transition)
		// The first phase has no archive. Expire each published fixture before the
		// next phase so POST must queue new work instead of returning ready data.
		if previousRequest != uuid.Nil {
			exec(t, `UPDATE commerce.exit_archives SET ready_at=now()-interval '2 days',expires_at=now()-interval '1 day' WHERE true`)
		}
		if !t.Run(phase.name, func(t *testing.T) {
			ownerCall := func(method, path, body string, want int) *httptest.ResponseRecorder {
				t.Helper()
				return call(t, method, path, ownerSession.Token, body, store, want)
			}
			archive := merchantAdminData[stores.ExitArchive](t, ownerCall(http.MethodPost, archivePath, "", http.StatusAccepted))
			if archive.State != "requested" || archive.RequestID == uuid.Nil || archive.RequestID == previousRequest || archive.ReadyAt != nil {
				t.Fatalf("fresh archive not queued: %+v (previous request %s)", archive, previousRequest)
			}
			previousRequest = archive.RequestID
			// Seed what Jobs would publish, leaving the real API to fetch both objects.
			for _, object := range objects {
				digest := sha256.Sum256([]byte(object.body))
				exec(t, `INSERT INTO commerce.exit_archive_objects(generation,name,bytes,sha256,gc_after) VALUES($1,$2,$3,$4,now())`, phase.generation, object.name, len(object.body), digest[:])
			}
			exec(t, `UPDATE commerce.exit_archives SET state='ready',generation=$1,verified_generation=$1,manifest_sha256=$2,archive_bytes=$3,archive_files=2,ready_at=now(),expires_at=now()+interval '1 day' WHERE true`, phase.generation, manifestDigest[:], len(manifest)+len(volume))
			status := merchantAdminData[stores.ExitArchive](t, ownerCall(http.MethodGet, archivePath, "", http.StatusOK))
			if status.RequestID != archive.RequestID || status.State != "ready" {
				t.Fatalf("owner cannot read the ready archive: %+v", status)
			}
			objectBase := archivePath + "/" + archive.RequestID.String() + "/objects/"
			for _, object := range objects {
				if w := ownerCall(http.MethodGet, objectBase+object.name, "", http.StatusOK); w.Body.String() != object.body {
					t.Fatalf("owner received the wrong %s: %q", object.name, w.Body.String())
				}
			}
			objectPath = objectBase + volumeName

			checkErasure := func(body, email, customerID string) string {
				t.Helper()
				created := merchantAdminData[stores.PrivacyErasure](t, ownerCall(http.MethodPost, erasuresPath, body, http.StatusAccepted))
				if created.ID == uuid.Nil || created.State != "pending" || created.Email != email || created.CustomerID != customerID {
					t.Fatalf("erasure not queued for the expected subject: %+v", created)
				}
				path := erasuresPath + "/" + created.ID.String()
				if got := merchantAdminData[stores.PrivacyErasure](t, ownerCall(http.MethodGet, path, "", http.StatusOK)); got.ID != created.ID || got.Email != email || got.CustomerID != customerID {
					t.Fatalf("owner read a different erasure: %+v", got)
				}
				list := merchantAdminData[[]stores.PrivacyErasure](t, ownerCall(http.MethodGet, erasuresPath, "", http.StatusOK))
				if !slices.ContainsFunc(list, func(e stores.PrivacyErasure) bool {
					return e.ID == created.ID && e.Email == email && e.CustomerID == customerID
				}) {
					t.Fatalf("owner's erasure missing from list: %+v", list)
				}
				return path
			}
			// A customer ID names a native customer, so erasing by it needs no store connection in any phase.
			checkErasure(customerBody, "", customerID)
			erasurePath = checkErasure(`{"email":"`+phase.email+`"}`, phase.email, "")
		}) {
			return
		}
	}

	readsBeforeDenials := storageCalls.Load()
	t.Run("non_owner", func(t *testing.T) {
		call(t, http.MethodGet, "/api/v1/team/access", employeeSession.Token, "", store, http.StatusOK)
		for _, req := range []struct{ method, path, body string }{
			{http.MethodPost, archivePath, ""}, {http.MethodGet, archivePath, ""}, {http.MethodGet, objectPath, ""},
			{http.MethodPost, erasuresPath, `{"email":"staff@example.test"}`}, {http.MethodGet, erasuresPath, ""}, {http.MethodGet, erasurePath, ""},
		} {
			call(t, req.method, req.path, employeeSession.Token, req.body, store, http.StatusForbidden)
		}
	})
	t.Run("foreign_store", func(t *testing.T) {
		for _, path := range []string{objectPath, erasurePath} {
			call(t, http.MethodGet, path, foreignSession.Token, "", store, http.StatusForbidden)
			call(t, http.MethodGet, path, foreignSession.Token, "", foreignStore, http.StatusForbidden)
		}
	})
	exec(t, `UPDATE memberships SET suspended_at=now() WHERE user_id=$1`, owner.ID)
	t.Run("suspended_owner", func(t *testing.T) {
		for _, path := range []string{objectPath, erasurePath} {
			call(t, http.MethodGet, path, ownerSession.Token, "", store, http.StatusForbidden)
		}
	})
	if reads := storageCalls.Load() - readsBeforeDenials; reads != 0 {
		t.Errorf("denied downloads made %d object storage calls", reads)
	}
}

func merchantAdminData[T any](t *testing.T, w *httptest.ResponseRecorder) T {
	t.Helper()
	var out platformhttp.Envelope[T]
	if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
		t.Fatalf("invalid response: %v: %s", err, w.Body.String())
	}
	return out.Data
}
