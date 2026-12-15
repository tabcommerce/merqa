package developer

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/danielgtaylor/huma/v2"
	"github.com/danielgtaylor/huma/v2/adapters/humachi"
	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"

	"tabcommerce.io/api/internal/modules/accounts"
	module "tabcommerce.io/api/internal/modules/developer"
	"tabcommerce.io/api/internal/modules/editor"
	"tabcommerce.io/api/internal/modules/themes"
	"tabcommerce.io/domain/themedev"
	"tabcommerce.io/platform/assetstore"
	"tabcommerce.io/platform/pgtest"
	"tabcommerce.io/starter"
)

func TestDeveloperUploadHTTPAtomicRecovery(t *testing.T) {
	ctx := context.Background()
	db := pgtest.Pool(t)
	store := pgtest.Store(t, db)
	// A verified user signs in on an instance without account mail.
	ac := accounts.New(accounts.Deps{DB: db, Now: time.Now})
	addr := uuid.NewString() + "@example.test"
	hash, err := accounts.HashPassword("test-only-password")
	if err == nil {
		_, err = db.Exec(ctx, `INSERT INTO users(email,name,password_hash,email_verified_at) VALUES($1,$2,$3,now())`, addr, "Upload test", hash)
	}
	if err != nil {
		t.Fatal(err)
	}
	user, _, err := ac.SignIn(ctx, addr, "test-only-password")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Exec(ctx, "DELETE FROM users WHERE id=$1", user.ID) })
	if _, err = db.Exec(ctx, "INSERT INTO memberships(user_id,role) VALUES($1,'owner')", user.ID); err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	auth := module.New(module.Deps{DB: db, Now: func() time.Time { return now }})
	attempt, err := auth.Start(ctx, "HTTP upload", []string{"theme.read", "theme.write", "theme.preview", "theme.publish"})
	if err != nil {
		t.Fatal(err)
	}
	if err = auth.Decide(ctx, user.ID, store, attempt.UserCode, true); err != nil {
		t.Fatal(err)
	}
	now = now.Add(6 * time.Second)
	token, err := auth.Poll(ctx, attempt.DeviceCode)
	if err != nil {
		t.Fatal(err)
	}
	svc := themes.New(themes.Deps{DB: db, Assets: assetstore.Dir{Root: filepath.Join(t.TempDir(), "assets")}, DevelopmentEnabled: true})
	main, err := svc.InstallStarter(ctx, store, "")
	if err != nil {
		t.Fatal(err)
	}
	history, _ := svc.History(ctx, store, main.ID)
	router := chi.NewRouter()
	api := humachi.New(router, huma.DefaultConfig("test", "1"))
	NewHandler(auth, svc, editor.New(editor.Deps{DB: db, Documents: svc.Documents, PreviewOrigin: "https://{token}.preview.example.test", Now: time.Now})).Register(api)
	call := func(method, path string, input any, authorized bool) *httptest.ResponseRecorder {
		t.Helper()
		b, _ := json.Marshal(input)
		r := httptest.NewRequest(method, "/api/v1/developer/uploads"+path, bytes.NewReader(b))
		r.Header.Set("Content-Type", "application/json")
		if authorized {
			r.Header.Set("Authorization", "Bearer "+token.AccessToken)
		}
		w := httptest.NewRecorder()
		router.ServeHTTP(w, r)
		return w
	}
	files, _ := starter.Files()
	files["assets/cli.css"] = []byte("body{color:blue}")
	entries := []themedev.Entry{}
	for p, b := range files {
		e, _ := themedev.Describe(p, b)
		entries = append(entries, e)
	}
	digest, _ := themedev.Digest(entries)
	req := themes.PrepareUpload{OperationID: uuid.New(), ThemeID: main.ID, BaseRevisionID: uuid.MustParse(history[0].ID), Digest: digest, Files: entries, Runtime: themedev.LocalRuntime()}
	if w := call("POST", "", req, false); w.Code != http.StatusUnauthorized {
		t.Fatalf("anonymous: %d %s", w.Code, w.Body)
	}
	w := call("POST", "", req, true)
	if w.Code != 200 {
		t.Fatalf("prepare: %d %s", w.Code, w.Body)
	}
	var prepared struct {
		Data themes.Upload `json:"data"`
	}
	if err = json.Unmarshal(w.Body.Bytes(), &prepared); err != nil {
		t.Fatal(err)
	}
	if len(prepared.Data.Missing) != 1 {
		t.Fatalf("missing: %+v", prepared.Data)
	}
	op := "/" + req.OperationID.String()
	w = call("POST", op+"/commit", nil, true)
	if w.Code != 409 {
		t.Fatalf("incomplete: %d %s", w.Code, w.Body)
	}
	entry := prepared.Data.Missing[0]
	w = call("PUT", op+"/blobs/"+entry.SHA256, map[string]any{"content": files[entry.Path]}, true)
	if w.Code != 204 {
		t.Fatalf("blob: %d %s", w.Code, w.Body)
	}
	w = call("POST", op+"/commit", nil, true)
	if w.Code != 200 {
		t.Fatalf("commit: %d %s", w.Code, w.Body)
	}
	var receipt struct {
		Data themes.Upload `json:"data"`
	}
	json.Unmarshal(w.Body.Bytes(), &receipt)
	w = call("GET", op, nil, true)
	var status struct {
		Data themes.Upload `json:"data"`
	}
	json.Unmarshal(w.Body.Bytes(), &status)
	if w.Code != 200 || status.Data.RevisionID != receipt.Data.RevisionID || status.Data.State != "committed" {
		t.Fatalf("lost response status: %d %s", w.Code, w.Body)
	}

	releaseCall := func(method, path string, input any) *httptest.ResponseRecorder {
		b, _ := json.Marshal(input)
		r := httptest.NewRequest(method, "/api/v1/developer"+path, bytes.NewReader(b))
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("Authorization", "Bearer "+token.AccessToken)
		w := httptest.NewRecorder()
		router.ServeHTTP(w, r)
		return w
	}
	w = releaseCall("POST", "/revisions/"+receipt.Data.RevisionID+"/preview", nil)
	if w.Code != 200 {
		t.Fatalf("revision preview: %d %s", w.Code, w.Body)
	}
	var preview struct {
		Data editor.PreviewSession `json:"data"`
	}
	json.Unmarshal(w.Body.Bytes(), &preview)
	if preview.Data.RevisionID != receipt.Data.RevisionID || preview.Data.Kind != "revision" {
		t.Fatalf("preview pin: %+v", preview.Data)
	}
	w = releaseCall("GET", "/themes/"+receipt.Data.TargetThemeID+"/publication-review?revision="+receipt.Data.RevisionID, nil)
	if w.Code != 200 {
		t.Fatalf("review: %d %s", w.Code, w.Body)
	}
	var review struct {
		Data themes.PublicationReview `json:"data"`
	}
	json.Unmarshal(w.Body.Bytes(), &review)
	publication := review.Data.Request(uuid.New(), false)
	w = releaseCall("POST", "/themes/"+receipt.Data.TargetThemeID+"/publish", publication)
	if w.Code != 200 {
		t.Fatalf("publish: %d %s", w.Code, w.Body)
	}
	w = releaseCall("GET", "/publications/"+publication.OperationID.String(), nil)
	if w.Code != 200 {
		t.Fatalf("publication receipt: %d %s", w.Code, w.Body)
	}
	if err = auth.Revoke(ctx, user.ID, token.DeviceID); err != nil {
		t.Fatal(err)
	}
	if w = call("POST", op+"/commit", nil, true); w.Code != 401 {
		t.Fatalf("revoked mutation: %d %s", w.Code, w.Body)
	}
}

type unreadUpload struct{ read bool }

func (r *unreadUpload) Read([]byte) (int, error) { r.read = true; return 0, io.EOF }
func TestDeveloperUploadAdmissionPrecedesBodyDecode(t *testing.T) {
	h := NewHandler(nil, nil, nil)
	router := chi.NewRouter()
	api := humachi.New(router, huma.DefaultConfig("test", "1"))
	h.registerUploads(api)
	for range cap(h.uploadBodies) {
		h.uploadBodies <- struct{}{}
	}
	body := &unreadUpload{}
	req := httptest.NewRequest("PUT", "/api/v1/developer/uploads/"+uuid.NewString()+"/blobs/"+strings.Repeat("a", 64), body)
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	router.ServeHTTP(w, req)
	// Admission authenticates first; either refusal leaves the body unread.
	if w.Code != 401 || body.read {
		t.Fatalf("body decoded before admission: %d read=%v", w.Code, body.read)
	}
}

// Large upload bodies take one of the few global slots only after the bearer
// token is checked (theme.write), and one store holds at most
// uploadSlotsPerStore of them; refused requests are never read.
func TestUploadSlotTakenOnlyAfterAuthentication(t *testing.T) {
	ctx := context.Background()
	db := pgtest.Pool(t)
	store := pgtest.Store(t, db)
	user := uuid.New()
	if _, err := db.Exec(ctx, `INSERT INTO users(id,email,name,password_hash,email_verified_at) VALUES($1,$2,'Upload slots','x',now())`, user, user.String()+"@example.test"); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Exec(ctx, "DELETE FROM users WHERE id=$1", user) })
	if _, err := db.Exec(ctx, "INSERT INTO memberships(user_id,role) VALUES($1,'owner')", user); err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	auth := module.New(module.Deps{DB: db, Now: func() time.Time { return now }})
	attempt, err := auth.Start(ctx, "Slots", []string{"theme.read", "theme.write"})
	if err != nil {
		t.Fatal(err)
	}
	if err = auth.Decide(ctx, user, store, attempt.UserCode, true); err != nil {
		t.Fatal(err)
	}
	now = now.Add(6 * time.Second)
	token, err := auth.Poll(ctx, attempt.DeviceCode)
	if err != nil {
		t.Fatal(err)
	}
	h := NewHandler(auth, nil, nil)
	router := chi.NewRouter()
	h.registerUploads(humachi.New(router, huma.DefaultConfig("test", "1")))
	put := func(authorization string) (int, bool) {
		t.Helper()
		body := &unreadUpload{}
		req := httptest.NewRequest("PUT", "/api/v1/developer/uploads/"+uuid.NewString()+"/blobs/"+strings.Repeat("a", 64), body)
		req.Header.Set("Content-Type", "application/json")
		if authorization != "" {
			req.Header.Set("Authorization", authorization)
		}
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)
		return w.Code, body.read
	}
	// Every global slot is busy: anonymous and forged requests still get 401,
	// so they could not have been holding one.
	for range cap(h.uploadBodies) {
		h.uploadBodies <- struct{}{}
	}
	for _, authorization := range []string{"", "Bearer " + strings.Repeat("x", 43)} {
		if code, read := put(authorization); code != http.StatusUnauthorized || read {
			t.Fatalf("unauthenticated upload %q: %d read=%v", authorization, code, read)
		}
	}
	if code, read := put("Bearer " + token.AccessToken); code != http.StatusTooManyRequests || read {
		t.Fatalf("authenticated upload with no free slot: %d read=%v", code, read)
	}
	for range cap(h.uploadBodies) {
		<-h.uploadBodies
	}
	// The store already holds its share of slots.
	for range uploadSlotsPerStore {
		if !h.takeStoreUpload(store) {
			t.Fatal("store slot refused")
		}
	}
	if code, read := put("Bearer " + token.AccessToken); code != http.StatusTooManyRequests || read {
		t.Fatalf("a store past its slots: %d read=%v", code, read)
	}
	if len(h.uploadBodies) != 0 {
		t.Fatalf("a refused upload kept %d global slots", len(h.uploadBodies))
	}
}
