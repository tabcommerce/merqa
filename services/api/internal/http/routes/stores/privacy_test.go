package stores

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/danielgtaylor/huma/v2"
	"github.com/danielgtaylor/huma/v2/adapters/humachi"
	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"tabcommerce.io/api/internal/http/identity"
	"tabcommerce.io/api/internal/modules/accounts"
	module "tabcommerce.io/api/internal/modules/stores"
	"tabcommerce.io/platform/pgtest"
)

type privateBucket struct {
	bodies    map[string][]byte
	opened    int
	afterOpen func()
}

func (b *privateBucket) Open(_ context.Context, key string) (io.ReadCloser, int64, error) {
	b.opened++
	body, ok := b.bodies[key]
	if !ok {
		return nil, 0, fmt.Errorf("no object %s", key)
	}
	if b.afterOpen != nil {
		b.afterOpen()
	}
	return io.NopCloser(strings.NewReader(string(body))), int64(len(body)), nil
}

type privacyFixture struct {
	t      *testing.T
	pool   *pgxpool.Pool
	bucket *privateBucket
	router *chi.Mux
	// who answers a request: the session the identity middleware resolved.
	who accounts.Access
}

func newPrivacyFixture(t *testing.T, withBucket bool) *privacyFixture {
	t.Helper()
	f := &privacyFixture{t: t, pool: pgtest.IsolatedPool(t), bucket: &privateBucket{bodies: map[string][]byte{}}}
	archives := module.Archives{DB: f.pool}
	if withBucket {
		archives.Objects = f.bucket
	}
	h := NewHandler(nil).WithPrivacy(archives, module.Erasures{DB: f.pool})
	f.router = chi.NewRouter()
	f.router.Use(func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			next.ServeHTTP(w, r.WithContext(identity.WithAccess(r.Context(), f.who)))
		})
	})
	api := humachi.New(f.router, huma.DefaultConfig("test", "1"))
	h.registerExitArchive(api)
	h.registerErasures(api)
	return f
}

func (f *privacyFixture) exec(query string, args ...any) {
	f.t.Helper()
	if _, err := f.pool.Exec(context.Background(), query, args...); err != nil {
		f.t.Fatal(err)
	}
}

// owned creates a store and the user who owns it.
func (f *privacyFixture) owned() accounts.Access {
	f.t.Helper()
	store := pgtest.Store(f.t, f.pool)
	var user uuid.UUID
	if err := f.pool.QueryRow(context.Background(), `INSERT INTO users(email,name,password_hash) VALUES($1,'Owner','x') RETURNING id`, "privacy-"+uuid.NewString()+"@example.test").Scan(&user); err != nil {
		f.t.Fatal(err)
	}
	f.exec(`INSERT INTO memberships(user_id,role) VALUES($1,'owner')`, user)
	f.t.Cleanup(func() { _, _ = f.pool.Exec(context.Background(), `DELETE FROM users WHERE id=$1`, user) })
	return accounts.Access{UserID: user, StoreID: store, Role: "owner"}
}

func (f *privacyFixture) call(who accounts.Access, method, path, body string) *httptest.ResponseRecorder {
	f.t.Helper()
	f.who = who
	var reader io.Reader
	if body != "" {
		reader = strings.NewReader(body)
	}
	r := httptest.NewRequest(method, path, reader)
	if body != "" {
		r.Header.Set("Content-Type", "application/json")
	}
	w := httptest.NewRecorder()
	f.router.ServeHTTP(w, r)
	return w
}

func decode[T any](t *testing.T, w *httptest.ResponseRecorder, status int) T {
	t.Helper()
	var out struct {
		Data T `json:"data"`
	}
	if w.Code != status {
		t.Fatalf("status %d, want %d: %s", w.Code, status, w.Body.String())
	}
	if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
		t.Fatalf("%v: %s", err, w.Body.String())
	}
	return out.Data
}

func refused(t *testing.T, why string, w *httptest.ResponseRecorder, status int, code string) {
	t.Helper()
	var out struct {
		Error struct {
			Code string `json:"code"`
		} `json:"error"`
	}
	_ = json.Unmarshal(w.Body.Bytes(), &out)
	if w.Code != status || out.Error.Code != code {
		t.Fatalf("%s: status %d, want %d %s: %s", why, w.Code, status, code, w.Body.String())
	}
}

func TestOwnerExitArchiveRequestStatusAndDownload(t *testing.T) {
	f := newPrivacyFixture(t, true)
	peerInstance := newPrivacyFixture(t, true)
	owner, peer := f.owned(), peerInstance.owned()
	// A session of the same store that is not its owner: a team member, whatever permissions it lists.
	employee := accounts.Access{UserID: uuid.New(), StoreID: owner.StoreID, Role: "developer", Permissions: []string{"settings.manage", "*"}}
	const base = "/api/v1/store/exit-archive"

	if w := f.call(owner, http.MethodGet, base, ""); w.Code != 200 || !strings.Contains(w.Body.String(), `"data":null`) {
		t.Fatal(w.Code, w.Body)
	}
	for _, c := range [][2]string{{http.MethodPost, base}, {http.MethodGet, base}, {http.MethodGet, base + "/" + uuid.NewString() + "/objects/manifest.json"}} {
		refused(t, "employee "+c[0]+" "+c[1], f.call(employee, c[0], c[1], ""), http.StatusForbidden, "owner_required")
	}
	requested := decode[ExitArchive](t, f.call(owner, http.MethodPost, base, ""), http.StatusAccepted)
	if requested.State != "requested" || requested.RequestID == uuid.Nil || requested.ReadyAt != nil || requested.Files != 0 {
		t.Fatalf("requested: %+v", requested)
	}
	if again := decode[ExitArchive](t, f.call(owner, http.MethodPost, base, ""), http.StatusAccepted); again.RequestID != requested.RequestID {
		t.Fatalf("a queued request was replaced: %+v", again)
	}
	object := func(name string) string { return base + "/" + requested.RequestID.String() + "/objects/" + name }
	refused(t, "download before generation", f.call(owner, http.MethodGet, object("manifest.json"), ""), http.StatusNotFound, "exit_archive_not_found")

	// What Jobs' archiver leaves when it publishes the generation.
	generation, manifest, volume := uuid.New(), `{"members":[]}`, strings.Repeat("row\n", 1024)
	for name, body := range map[string]string{"manifest.json": manifest, "app-data.json.part-000001": volume} {
		sum := sha256.Sum256([]byte(body))
		f.exec(`INSERT INTO commerce.exit_archive_objects(generation,name,bytes,sha256,gc_after) VALUES($1,$2,$3,$4,now())`, generation, name, len(body), sum[:])
		f.bucket.bodies["exit/stores/"+owner.StoreID.String()+"/"+generation.String()+"/"+name] = []byte(body)
	}
	manifestSum, volumeSum := sha256.Sum256([]byte(manifest)), sha256.Sum256([]byte(volume))
	f.exec(`UPDATE commerce.exit_archives SET state='ready',generation=$1,verified_generation=$1,manifest_sha256=$2,archive_bytes=$3,archive_files=2,ready_at=now(),expires_at=now()+interval '1 day' WHERE true`, generation, manifestSum[:], len(manifest)+len(volume))

	ready := decode[ExitArchive](t, f.call(owner, http.MethodGet, base, ""), http.StatusOK)
	if ready.State != "ready" || ready.RequestID != requested.RequestID || ready.Files != 2 || ready.Bytes != int64(len(manifest)+len(volume)) ||
		ready.ManifestSHA256 != hex.EncodeToString(manifestSum[:]) || ready.ReadyAt == nil || ready.ExpiresAt == nil {
		t.Fatalf("ready: %+v", ready)
	}
	got := f.call(owner, http.MethodGet, object("app-data.json.part-000001"), "")
	if got.Code != http.StatusOK || got.Body.String() != volume {
		t.Fatalf("volume: status %d, %d bytes", got.Code, got.Body.Len())
	}
	for header, want := range map[string]string{"Content-Type": "application/octet-stream", "Cache-Control": "private, no-store", "X-Content-Type-Options": "nosniff",
		"Content-Disposition": `attachment; filename="app-data.json.part-000001"`, "Content-Length": fmt.Sprint(len(volume)), "X-Merqa-Content-Sha256": hex.EncodeToString(volumeSum[:])} {
		if got.Header().Get(header) != want {
			t.Errorf("%s: %q, want %q", header, got.Header().Get(header), want)
		}
	}
	if w := f.call(owner, http.MethodGet, object("manifest.json"), ""); w.Code != http.StatusOK || w.Body.String() != manifest {
		t.Fatalf("manifest: %d %s", w.Code, w.Body.String())
	}

	// Another store's owner reaches neither the status nor a byte, with the right request ID or without.
	if w := peerInstance.call(peer, http.MethodGet, base, ""); w.Code != 200 || !strings.Contains(w.Body.String(), `"data":null`) {
		t.Fatal(w.Code, w.Body)
	}
	opened := f.bucket.opened
	for why, path := range map[string]string{"peer download": object("manifest.json"), "unrecorded name": object("other.json"), "name with a dot path": object("..%2Fmanifest.json"),
		"unknown request": base + "/" + uuid.NewString() + "/objects/manifest.json"} {
		who := owner
		if why == "peer download" {
			who = peer
		}
		refused(t, why, f.call(who, http.MethodGet, path, ""), http.StatusNotFound, "exit_archive_not_found")
	}
	// A user whose session still says owner of this store but whose membership is another store's.
	stale := accounts.Access{UserID: peer.UserID, StoreID: owner.StoreID, Role: "owner"}
	refused(t, "stale owner session download", f.call(stale, http.MethodGet, object("manifest.json"), ""), http.StatusNotFound, "exit_archive_not_found")
	refused(t, "stale owner session request", f.call(stale, http.MethodPost, base, ""), http.StatusNotFound, "exit_archive_not_found")
	if f.bucket.opened != opened {
		t.Fatalf("%d object reads for refused downloads", f.bucket.opened-opened)
	}
	// A stored object that differs from its record is never sent, not even partly.
	key := "exit/stores/" + owner.StoreID.String() + "/" + generation.String() + "/manifest.json"
	f.bucket.bodies[key] = []byte(`{"members":["tampered"]}`)
	if w := f.call(owner, http.MethodGet, object("manifest.json"), ""); w.Code != http.StatusBadGateway || strings.Contains(w.Body.String(), "tampered") {
		t.Fatalf("tampered object: %d %s", w.Code, w.Body.String())
	}
	f.bucket.bodies[key] = []byte(manifest)

	// Ownership ends while the object is being read from storage: nothing is released.
	f.bucket.afterOpen = func() { f.exec(`UPDATE memberships SET suspended_at=now() WHERE true`) }
	if w := f.call(owner, http.MethodGet, object("manifest.json"), ""); w.Code != http.StatusNotFound || strings.Contains(w.Body.String(), "members") {
		t.Fatalf("owner suspended during the object read: %d %s", w.Code, w.Body.String())
	}
	f.bucket.afterOpen = nil
	refused(t, "suspended owner status", f.call(owner, http.MethodGet, base, ""), http.StatusNotFound, "exit_archive_not_found")
	f.exec(`UPDATE memberships SET suspended_at=NULL WHERE true`)

	// An erasure withdraws the archive while the object is being read (Jobs' RevokeExitArchives).
	f.bucket.afterOpen = func() {
		f.exec(`UPDATE commerce.exit_archives SET state='withdrawn',reason='erasure',generation=NULL,manifest_sha256=NULL,archive_bytes=NULL,archive_files=NULL,ready_at=NULL,expires_at=NULL WHERE true`)
	}
	if w := f.call(owner, http.MethodGet, object("manifest.json"), ""); w.Code != http.StatusNotFound || strings.Contains(w.Body.String(), "members") {
		t.Fatalf("erased during the object read: %d %s", w.Code, w.Body.String())
	}
	f.bucket.afterOpen = nil
	if gone := decode[ExitArchive](t, f.call(owner, http.MethodGet, base, ""), http.StatusOK); gone.State != "withdrawn" || gone.Reason != "erasure" || gone.ManifestSHA256 != "" || gone.ExpiresAt != nil {
		t.Fatalf("withdrawn: %+v", gone)
	}
	if next := decode[ExitArchive](t, f.call(owner, http.MethodPost, base, ""), http.StatusAccepted); next.State != "requested" || next.RequestID == requested.RequestID {
		t.Fatalf("request after withdrawal: %+v", next)
	}
	refused(t, "superseded request", f.call(owner, http.MethodGet, object("manifest.json"), ""), http.StatusNotFound, "exit_archive_not_found")
}

// Without the private bucket nothing can be built or read: say so instead of queueing forever.
func TestExitArchiveNeedsItsPrivateBucket(t *testing.T) {
	f := newPrivacyFixture(t, false)
	owner := f.owned()
	const base = "/api/v1/store/exit-archive"
	refused(t, "request", f.call(owner, http.MethodPost, base, ""), http.StatusServiceUnavailable, "exit_archive_unavailable")
	refused(t, "download", f.call(owner, http.MethodGet, base+"/"+uuid.NewString()+"/objects/manifest.json", ""), http.StatusServiceUnavailable, "exit_archive_unavailable")
	var slots int
	if err := f.pool.QueryRow(context.Background(), `SELECT count(*) FROM commerce.exit_archives WHERE true`).Scan(&slots); err != nil || slots != 0 {
		t.Fatalf("a request was queued without storage: %d %v", slots, err)
	}
}

func TestOwnerPrivacyErasureRequestAndProgress(t *testing.T) {
	f := newPrivacyFixture(t, true)
	peerInstance := newPrivacyFixture(t, true)
	owner, peer := f.owned(), peerInstance.owned()
	employee := accounts.Access{UserID: uuid.New(), StoreID: owner.StoreID, Role: "staff", Permissions: []string{"settings.manage", "customers.write"}}
	const base = "/api/v1/store/privacy/erasures"

	refused(t, "employee request", f.call(employee, http.MethodPost, base, `{"email":"subject@example.test"}`), http.StatusForbidden, "owner_required")
	refused(t, "employee list", f.call(employee, http.MethodGet, base, ""), http.StatusForbidden, "owner_required")
	for _, body := range []string{`{}`, `{"email":"not an address"}`, `{"email":""}`} {
		refused(t, "subject "+body, f.call(owner, http.MethodPost, base, body), http.StatusUnprocessableEntity, "invalid_erasure_subject")
	}
	for _, body := range []string{`{"customer_id":"0"}`, `{"customer_id":"-4"}`, `{"customer_id":"7.0"}`, `{"customer_id":7}`, `{"customer_id":"92233720368547758070"}`} {
		if w := f.call(owner, http.MethodPost, base, body); w.Code != http.StatusUnprocessableEntity {
			t.Fatalf("customer %s: %d %s", body, w.Code, w.Body.String())
		}
	}
	// IDs above 2^53 survive: the contract carries them as decimal strings.
	created := decode[PrivacyErasure](t, f.call(owner, http.MethodPost, base, `{"email":" Subject@Example.TEST ","customer_id":"9007199254740993"}`), http.StatusAccepted)
	if created.State != "pending" || created.Email != "subject@example.test" || created.CustomerID != "9007199254740993" || created.ErasedAt != nil || created.CompletedAt != nil {
		t.Fatalf("created: %+v", created)
	}
	if again := decode[PrivacyErasure](t, f.call(owner, http.MethodPost, base, `{"email":"subject@example.test","customer_id":"9007199254740993"}`), http.StatusAccepted); again.ID != created.ID {
		t.Fatalf("an open erasure was duplicated: %+v", again)
	}
	one := base + "/" + created.ID.String()
	if got := decode[PrivacyErasure](t, f.call(owner, http.MethodGet, one, ""), http.StatusOK); got != created {
		t.Fatalf("read: %+v, created %+v", got, created)
	}
	refused(t, "peer read", peerInstance.call(peer, http.MethodGet, one, ""), http.StatusNotFound, "privacy_erasure_not_found")
	if list := decode[[]PrivacyErasure](t, peerInstance.call(peer, http.MethodGet, base, ""), http.StatusOK); len(list) != 0 {
		t.Fatalf("peer lists another store's requests: %+v", list)
	}
	stale := accounts.Access{UserID: peer.UserID, StoreID: owner.StoreID, Role: "owner"}
	refused(t, "stale owner session read", f.call(stale, http.MethodGet, one, ""), http.StatusNotFound, "privacy_erasure_not_found")
	refused(t, "stale owner session list", f.call(stale, http.MethodGet, base, ""), http.StatusNotFound, "privacy_erasure_not_found")
	refused(t, "stale owner session request", f.call(stale, http.MethodPost, base, `{"email":"new@example.test"}`), http.StatusNotFound, "privacy_erasure_not_found")

	// Progress as Jobs records it; the row scan ending is not completion.
	f.exec(`UPDATE commerce.privacy_erasures SET state='reviews' WHERE id=$1`, created.ID)
	if got := decode[PrivacyErasure](t, f.call(owner, http.MethodGet, one, ""), http.StatusOK); got.State != "erasing" || got.ErasedAt != nil {
		t.Fatalf("erasing: %+v", got)
	}
	f.exec(`UPDATE commerce.privacy_erasures SET state='purging',scanned_at=now() WHERE id=$1`, created.ID)
	if got := decode[PrivacyErasure](t, f.call(owner, http.MethodGet, one, ""), http.StatusOK); got.State != "purging" || got.ErasedAt == nil || got.CompletedAt != nil {
		t.Fatalf("purging: %+v", got)
	}
	f.exec(`UPDATE commerce.privacy_erasures SET state='completed',completed_at=now(),email='',customer_source_id=NULL,customer_id=NULL WHERE id=$1`, created.ID)
	list := decode[[]PrivacyErasure](t, f.call(owner, http.MethodGet, base, ""), http.StatusOK)
	if len(list) != 1 || list[0].State != "completed" || list[0].Email != "" || list[0].CustomerID != "" || list[0].CompletedAt == nil {
		t.Fatalf("completed list: %+v", list)
	}
	f.exec(`INSERT INTO commerce.privacy_erasures(requested_by,email) SELECT $1,'bulk'||n||'@example.test' FROM generate_series(1,100) n`, owner.UserID)
	refused(t, "too many open requests", f.call(owner, http.MethodPost, base, `{"email":"more@example.test"}`), http.StatusTooManyRequests, "erasure_requests_limit")
}

func TestLegacyArchiveCannotReuseMissingMedia(t *testing.T) {
	f := newPrivacyFixture(t, true)
	owner := f.owned()
	const base = "/api/v1/store/exit-archive"
	prior := decode[ExitArchive](t, f.call(owner, http.MethodPost, base, ""), http.StatusAccepted)
	generation := uuid.New()
	body := []byte(`{"media":[{"key":"missing.jpg"}],"members":[]}`)
	sum := sha256.Sum256(body)
	f.exec(`INSERT INTO commerce.exit_archive_objects(generation,name,bytes,sha256,gc_after) VALUES($1,'manifest.json',$2,$3,now())`, generation, len(body), sum[:])
	f.bucket.bodies["exit/stores/"+owner.StoreID.String()+"/"+generation.String()+"/manifest.json"] = body
	f.exec(`UPDATE commerce.exit_archives SET state='ready',generation=$1,manifest_sha256=$2,archive_bytes=$3,archive_files=1,ready_at=now(),expires_at=now()+interval '1 day'`, generation, sum[:], len(body))
	if got := decode[ExitArchive](t, f.call(owner, http.MethodGet, base, ""), http.StatusOK); got.State != "withdrawn" || got.Reason != "failed" || got.ManifestSHA256 != "" {
		t.Fatal(got)
	}
	refused(t, "incomplete generation", f.call(owner, http.MethodGet, base+"/"+prior.RequestID.String()+"/objects/manifest.json", ""), http.StatusNotFound, "exit_archive_not_found")
	if next := decode[ExitArchive](t, f.call(owner, http.MethodPost, base, ""), http.StatusAccepted); next.RequestID == prior.RequestID || next.State != "requested" {
		t.Fatal(next)
	}
}

func TestLegacyArchiveNeedsCompatibleReader(t *testing.T) {
	f := newPrivacyFixture(t, true)
	owner := f.owned()
	const base = "/api/v1/store/exit-archive"
	prior := decode[ExitArchive](t, f.call(owner, http.MethodPost, base, ""), http.StatusAccepted)
	gen := uuid.New()
	prefix := "exit/stores/" + owner.StoreID.String() + "/" + gen.String() + "/"
	const name = "app-data.json.part-000001"
	sum := sha256.Sum256([]byte("rows"))
	manifest := fmt.Sprintf(`{"members":[{"name":"app-data.json","bytes":4,"sha256":"%x","parts":[{"name":%q,"bytes":4,"sha256":"%x"}]}]}`, sum, name, sum)
	for key, body := range map[string]string{"manifest.json": manifest, name: "rows"} {
		digest := sha256.Sum256([]byte(body))
		f.exec(`INSERT INTO commerce.exit_archive_objects(generation,name,bytes,sha256,gc_after) VALUES($1,$2,$3,$4,now())`, gen, key, len(body), digest[:])
		f.bucket.bodies[prefix+key] = []byte(body)
	}
	root := sha256.Sum256([]byte(manifest))
	f.exec(`UPDATE commerce.exit_archives SET state='ready',generation=$1,manifest_sha256=$2,archive_bytes=$3,archive_files=2,ready_at=now(),expires_at=now()+interval '1 day' WHERE true`, gen, root[:], len(manifest)+4)
	status := func() string {
		return decode[ExitArchive](t, f.call(owner, http.MethodGet, base, ""), http.StatusOK).State
	}
	if status() != "withdrawn" || f.bucket.opened != 0 {
		t.Fatal("legacy receipts alone cannot attest to a compatible restore profile")
	}
	f.bucket.bodies[prefix+name] = []byte("oops")
	if status() != "withdrawn" {
		t.Fatal("corrupt object with valid receipt was reused")
	}
	delete(f.bucket.bodies, prefix+name)
	if status() != "withdrawn" {
		t.Fatal("missing object with valid receipt was reused")
	}
	if next := decode[ExitArchive](t, f.call(owner, http.MethodPost, base, ""), http.StatusAccepted); next.RequestID == prior.RequestID || next.State != "requested" {
		t.Fatal(next)
	}
}
