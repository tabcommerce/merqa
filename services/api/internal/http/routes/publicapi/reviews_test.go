package publicapi_test

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"

	"tabcommerce.io/api/internal/http/openapi"
	"tabcommerce.io/api/internal/http/routes/publicapi"
	"tabcommerce.io/api/internal/modules/audit"
	"tabcommerce.io/api/internal/modules/discounts"
	"tabcommerce.io/api/internal/modules/integrations"
	"tabcommerce.io/api/internal/modules/products"
	"tabcommerce.io/api/internal/modules/reviews"
	"tabcommerce.io/api/internal/modules/stores"
	"tabcommerce.io/platform/assetstore"
	"tabcommerce.io/platform/eventbus"
	"tabcommerce.io/platform/pgtest"
	"tabcommerce.io/platform/pgtest/roletest"
	"tabcommerce.io/platform/riverqueue"
	"tabcommerce.io/platform/sealedbox"
)

// newReviewsHarness wires the public API with the reviews module against a fake store Bridge answering with upstream.
func newReviewsHarness(t *testing.T, private *assetstore.R2, upstream http.HandlerFunc, configure ...func(*publicapi.Handler)) *publicHarness {
	t.Helper()
	ctx := context.Background()
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	pool := pgtest.Pool
	if private != nil {
		// Installing role grants must not race another test granting the shared schema.
		pool = pgtest.PristinePool
	}
	db := pool(t)
	runtimeDB := db
	if private != nil {
		if err := riverqueue.Migrate(ctx, db, logger); err != nil {
			t.Fatal(err)
		}
		if err := eventbus.Initialize(ctx, db, eventbus.Topic); err != nil {
			t.Fatal(err)
		}
		runtimeDB = roletest.Committed(t, db, "../../../../../../db/roles/api.sql", "p5_review_api_")
	}
	h := &publicHarness{t: t, db: db, store: pgtest.Store(t, db), user: uuid.New()}
	if _, e := db.Exec(ctx, `INSERT INTO users(id,email,name,password_hash) VALUES($1,$2,'Reviews owner','test')`, h.user, h.user.String()+"@example.test"); e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { db.Exec(ctx, `DELETE FROM users WHERE id=$1`, h.user) })
	if _, e := db.Exec(ctx, `INSERT INTO memberships(user_id,role) VALUES($1,'owner')`, h.user); e != nil {
		t.Fatal(e)
	}
	h.tokens = integrations.New(integrations.Deps{DB: runtimeDB, Now: time.Now, Logger: logger})

	log := audit.New(audit.Deps{DB: runtimeDB, Logger: logger})
	adminKey, err := sealedbox.GenerateKey()
	if err != nil {
		t.Fatal(err)
	}
	sfKey, err := sealedbox.GenerateKey()
	if err != nil {
		t.Fatal(err)
	}
	deps := reviews.Deps{
		DB:            runtimeDB,
		Key:           adminKey,
		StorefrontKey: sfKey.Public(),
		Now:           time.Now,
		Audit:         log,
	}
	if private != nil {

		deps.PrivateMedia = *private
	}
	shop := func(context.Context, uuid.UUID) (stores.PublicShop, error) { return stores.PublicShop{}, nil }
	h.router = chi.NewRouter()
	handler := publicapi.NewHandler(h.tokens, products.New(products.Deps{DB: db, Audit: log}), nil, discounts.New(discounts.Deps{Audit: log}), shop).WithReviews(reviews.New(deps))
	for _, setup := range configure {
		setup(handler)
	}
	handler.Register(openapi.NewPublicAPI(h.router, "development", logger))
	return h
}

// A preview reads the validated object from private storage under the store's own key, and is
// refused when the attachment stops being the one that was read while the bytes were in flight.
func TestReviewPreviewReadsPrivateStorageAndRechecksTheAttachment(t *testing.T) {
	const payload = "validated private attachment"
	var duringRead func()
	var reads int
	var key string
	objects := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		reads++
		if r.URL.Path != key || r.Method != "GET" || r.Header.Get("Authorization") == "" {
			t.Errorf("invalid private object request: %s %s", r.Method, r.URL.Path)
		}
		if duringRead != nil {
			duringRead()
		}
		io.WriteString(w, payload)
	}))
	defer objects.Close()
	r2 := assetstore.R2{Endpoint: objects.URL, HTTP: objects.Client(), Bucket: "ugc", AccessKeyID: "reader", SecretAccessKey: "fixture"}
	h := newReviewsHarness(t, &r2, func(w http.ResponseWriter, _ *http.Request) {
		t.Error("a preview contacted Woo")
		http.NotFound(w, nil)
	})
	ctx := t.Context()
	token := reviewGrant(t, h, "reviews.read")
	other := reviewGrant(t, h, "reviews.write")
	upload := uuid.New()
	exec := func(stmt string, args ...any) {
		t.Helper()
		if _, err := h.db.Exec(ctx, stmt, args...); err != nil {
			t.Error(err)
		}
	}
	exec(`INSERT INTO commerce.review_records(source_id,id,product_id,rating,body,author) VALUES($1,21,9,5,'text','buyer')`, h.store)
	sum := sha256.Sum256([]byte(payload))
	exec(`INSERT INTO commerce.review_media_uploads(source_id,review_id,id,request_id,media_id,state,content_type,body_bytes,source_sha256,reserved_at,expires_at,actual_sha256,actual_bytes) VALUES($1,21,$2,gen_random_uuid(),77,'ready','image/png',$3,$4,now(),now()+interval '4 minutes',$4,$3)`, h.store, upload, len(payload), sum[:])
	key = fmt.Sprintf("/ugc/stores/%s/reviews/21/validated/%s/%x", h.store, upload, sum)
	preview := func(token string, want, total int) {
		t.Helper()
		w := h.call("GET", "/reviews/media/77", "", token)
		if w.Code != want || reads != total || strings.Contains(w.Body.String(), base64.StdEncoding.EncodeToString([]byte(payload))) != (want == 200) || w.Header().Get("Cache-Control") != "private, no-store" {
			t.Fatalf("preview: status=%d reads=%d body=%s", w.Code, reads, w.Body.String())
		}
	}
	preview(other, 403, 0)
	preview(token, 200, 1)
	duringRead = func() {
		exec(`UPDATE commerce.review_media_uploads SET actual_sha256=sha256('replaced'),source_sha256=sha256('replaced') WHERE id=$1`, upload)
	}
	preview(token, 404, 2)
	duringRead = nil
	exec(`UPDATE commerce.review_media_uploads SET actual_sha256=$2,source_sha256=$2 WHERE id=$1`, upload, sum[:])
	preview(token, 200, 3)
	exec(`UPDATE integration_tokens SET revoked_at=now() WHERE true`)
	preview(token, 401, 3)
}

// seedReview stores one built-in review: its source is the store itself.
func seedReview(t *testing.T, h *publicHarness) uuid.UUID {
	t.Helper()
	if _, err := h.db.Exec(t.Context(), `INSERT INTO commerce.review_records(source_id,id,product_id,rating,body,author) VALUES($1,77,10,5,'Great stitching','Ada')`, h.store); err != nil {
		t.Fatal(err)
	}
	return h.store
}
func reviewGrant(t *testing.T, h *publicHarness, scopes ...string) string {
	t.Helper()
	return h.token(scopes...)
}
func readReviewVersion(t *testing.T, h *publicHarness, token string) string {
	t.Helper()
	w := h.call("GET", "/reviews", "", token)
	var page struct {
		Data struct {
			Items []struct {
				Version string
				Text    string
			}
		}
	}
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &page) != nil || len(page.Data.Items) != 1 || page.Data.Items[0].Text != "Great stitching" {
		t.Fatalf("review list %d %s", w.Code, w.Body)
	}
	return page.Data.Items[0].Version
}
func TestPublicReviewsScopesAndEnforcement(t *testing.T) {
	var policyEnabled = false
	var policyDelay int32 = 7
	var policyVersion int64 = 1

	h := newReviewsHarness(t, nil, func(w http.ResponseWriter, r *http.Request) {
		restRoute := strings.TrimPrefix(r.URL.Query().Get("rest_route"), "/merqa/v1")
		raw, _ := io.ReadAll(r.Body)
		var body map[string]any
		_ = json.Unmarshal(raw, &body)
		w.Header().Set("Content-Type", "application/json")
		switch restRoute {
		case "/admin/reviews/settings/get":
			_ = json.NewEncoder(w).Encode(map[string]any{"enabled": policyEnabled, "delay_days": policyDelay, "version": policyVersion})
		case "/admin/reviews/settings/save":
			v, _ := body["version"].(float64)
			if int64(v) != policyVersion {
				w.WriteHeader(409)
				io.WriteString(w, `{"code":"conflict","message":"settings changed"}`)
				return
			}
			policyEnabled, _ = body["enabled"].(bool)
			if d, ok := body["delay_days"].(float64); ok {
				policyDelay = int32(d)
			}
			policyVersion++
			_ = json.NewEncoder(w).Encode(map[string]any{"enabled": policyEnabled, "delay_days": policyDelay, "version": policyVersion})
		default:
			w.WriteHeader(404)
			io.WriteString(w, `{"code":"not_found","message":"unknown route"}`)
		}
	})
	seedReview(t, h)
	db, ctx := h.db, context.Background()
	opID := strings.Repeat("b", 64)
	if _, e := db.Exec(ctx, `INSERT INTO review_deliveries(operation_id,state) VALUES($1,'unknown')`, opID); e != nil {
		t.Fatal(e)
	}

	// A store owner can grant review access without an installation. The public route
	// reads native reviews in the store selected by the key.
	ownerRead, err := h.tokens.Create(ctx, h.user, h.store, integrations.CreateRequest{
		ID: uuid.New(), Name: "Review reader", Scopes: []string{"reviews.read"},
		ExpiresAt: time.Now().Add(48 * time.Hour),
	})
	if err != nil {
		t.Fatal(err)
	}
	readReviewVersion(t, h, ownerRead.Token)

	// A key with only catalog scopes cannot access review operations.
	made, err := h.tokens.Create(ctx, h.user, h.store, integrations.CreateRequest{
		ID:        uuid.New(),
		Name:      "Public scopes",
		Scopes:    integrations.Scopes,
		ExpiresAt: time.Now().Add(24 * time.Hour),
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ method, path, body string }{
		{"GET", "/reviews", ""},
		{"GET", "/reviews/media/9", ""},
		{"POST", "/reviews/77/moderate", `{"action":"approve","expected_version":"v1","idempotency_key":"key-1234567890123456"}`},
		{"GET", "/reviews/settings", ""},
		{"PUT", "/reviews/settings", `{"enabled":true,"delay_days":14,"version":1}`},
		{"POST", "/reviews/deliveries/" + opID + "/acknowledge", ""},
	} {
		if w := h.call(tc.method, tc.path, tc.body, made.Token); w.Code != 403 || errorCode(w) != "forbidden" {
			t.Errorf("owner credential %s %s: got %d %s, want 403 forbidden", tc.method, tc.path, w.Code, w.Body.String())
		}
	}

	// 2. Installation token with reviews.read can read reviews & media, cannot write or read settings,
	// and cannot override store via header or query.
	readTok := reviewGrant(t, h, "reviews.read")
	version := readReviewVersion(t, h, readTok)
	if w := h.call("GET", "/reviews/media/9", "", readTok); w.Code != 404 {
		t.Fatalf("unknown attachment: %d %s", w.Code, w.Body)
	}
	if w := h.call("POST", "/reviews/77/moderate", `{"action":"approve","expected_version":"v1","idempotency_key":"key-1234567890123456"}`, readTok); w.Code != 403 {
		t.Errorf("reviews.read moderated review: %d", w.Code)
	}
	if w := h.call("GET", "/reviews/settings", "", readTok); w.Code != 403 {
		t.Errorf("reviews.read read settings: %d", w.Code)
	}
	req := httptest.NewRequest("GET", "/api/public/v1/reviews?store_id="+uuid.NewString(), nil)
	req.Header.Set("Authorization", "Bearer "+readTok)
	rec := httptest.NewRecorder()
	h.router.ServeHTTP(rec, req)
	if rec.Code != 422 {
		t.Errorf("store_id override got %d, want 422", rec.Code)
	}

	// 3. Installation token with reviews.write moderates and enforces CAS 409 conflict.
	writeTok := reviewGrant(t, h, "reviews.write")
	if w := h.call("POST", "/reviews/77/moderate", `{"action":"approve","expected_version":"stale","idempotency_key":"key-1234567890123457"}`, writeTok); w.Code != 409 {
		t.Fatalf("stale moderate got %d %s, want 409", w.Code, w.Body.String())
	}
	if w := h.call("POST", "/reviews/77/moderate", `{"action":"approve","expected_version":"`+version+`","idempotency_key":"key-1234567890123458"}`, writeTok); w.Code != 200 || !strings.Contains(w.Body.String(), `"status":"approved"`) {
		t.Fatalf("valid moderate got %d %s", w.Code, w.Body.String())
	}

	// 4. Installation token with reviews.settings reads/saves settings, handles CAS 409, and acknowledges unknown deliveries.
	settingsTok, instID := h.credential("reviews.settings")
	if w := h.call("GET", "/reviews/settings", "", settingsTok); w.Code != 200 || !strings.Contains(w.Body.String(), opID) {
		t.Fatalf("GET /reviews/settings got %d %s", w.Code, w.Body.String())
	}
	if w := h.call("PUT", "/reviews/settings", `{"enabled":true,"delay_days":14,"version":99}`, settingsTok); w.Code != 409 {
		t.Fatalf("stale PUT /reviews/settings got %d %s, want 409", w.Code, w.Body.String())
	}
	if w := h.call("PUT", "/reviews/settings", `{"enabled":true,"delay_days":14,"version":1}`, settingsTok); w.Code != 200 || !strings.Contains(w.Body.String(), `"enabled":true`) || !strings.Contains(w.Body.String(), `"delay_days":14`) {
		t.Fatalf("valid PUT /reviews/settings got %d %s", w.Code, w.Body.String())
	}
	if w := h.call("POST", "/reviews/deliveries/"+opID+"/acknowledge", "", settingsTok); w.Code != 200 {
		t.Fatalf("acknowledge delivery got %d %s", w.Code, w.Body.String())
	}
	if w := h.call("GET", "/reviews/settings", "", settingsTok); w.Code != 200 || strings.Contains(w.Body.String(), opID) {
		t.Fatalf("acknowledged delivery still returned: %d %s", w.Code, w.Body.String())
	}

	// 5. Revoking the installation token immediately refuses access with 401.
	if err := h.tokens.Revoke(ctx, h.user, h.store, instID); err != nil {
		t.Fatal(err)
	}
	if w := h.call("GET", "/reviews/settings", "", settingsTok); w.Code != 401 {
		t.Fatalf("revoked installation token got %d %s, want 401", w.Code, w.Body.String())
	}
}

// A store reply can be edited and deleted through the Public API; only those two actions take reply_id.
func TestModerateReplyActions(t *testing.T) {
	h := newReviewsHarness(t, nil, func(w http.ResponseWriter, r *http.Request) { t.Error("moderation reached Woo"); http.NotFound(w, r) })
	source := seedReview(t, h)
	if _, err := h.db.Exec(t.Context(), `INSERT INTO commerce.review_records(source_id,id,parent_id,product_id,rating,body,author,merchant_reply,status) VALUES($1,81,77,10,0,'Original','Store',true,'approved')`, source); err != nil {
		t.Fatal(err)
	}
	tok := reviewGrant(t, h, "reviews.read", "reviews.write")
	version := readReviewVersion(t, h, tok)
	for _, tc := range []struct {
		action, fields string
		status         int
	}{{"edit_reply", `"reply_id":81,"text":"Edited"`, 200}, {"delete_reply", `"reply_id":81`, 200}, {"delete_reply", `"reply_id":404`, 404}} {
		w := h.call("POST", "/reviews/77/moderate", fmt.Sprintf(`{"action":%q,"expected_version":%q,"idempotency_key":%q,%s}`, tc.action, version, uuid.NewString(), tc.fields), tok)
		if w.Code != tc.status {
			t.Fatalf("%s: %d %s", tc.action, w.Code, w.Body)
		}
		if w.Code == 200 {
			if strings.Contains(w.Body.String(), "Edited") != (tc.action == "edit_reply") {
				t.Fatal(w.Body)
			}
			version = readReviewVersion(t, h, tok)
		}
	}
	for _, body := range []string{
		`{"action":"edit_reply","text":"No reply id","expected_version":"v3","idempotency_key":"key-1234567890123464"}`,
		`{"action":"approve","reply_id":81,"expected_version":"v3","idempotency_key":"key-1234567890123465"}`,
	} {
		if w := h.call("POST", "/reviews/77/moderate", body, tok); w.Code != 422 {
			t.Errorf("%s got %d %s, want 422", body, w.Code, w.Body.String())
		}
	}
}
