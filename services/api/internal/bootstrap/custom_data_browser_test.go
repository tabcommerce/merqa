package bootstrap

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"

	"tabcommerce.io/api/internal/http/identity"
	"tabcommerce.io/api/internal/http/openapi"
	"tabcommerce.io/api/internal/modules/stores"
	"tabcommerce.io/api/internal/modules/themes"
	"tabcommerce.io/api/internal/svc"
	"tabcommerce.io/platform/assetstore"
	"tabcommerce.io/platform/pgtest"
	"tabcommerce.io/platform/sealedbox"
)

var dataFixtureID = regexp.MustCompile(`^[1-9][0-9]*$`)

// Opt-in browser fixture against only the isolated pwbridge test stack. It
// restores the Bridge connection and removes its products/account/store on exit.
func TestCustomDataBrowserFixture(t *testing.T) {
	if os.Getenv("PW_CUSTOM_DATA_BROWSER_TEST") != "1" {
		t.Skip("manual local browser fixture")
	}
	ctx := context.Background()
	db := pgtest.IsolatedPool(t)
	key, _ := sealedbox.GenerateKey()
	assets := t.TempDir()
	origin, _ := stores.ParseOrigin("http://{handle}.localhost:8131")
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.DisableKeepAlives = true
	defer transport.CloseIdleConnections()
	sc := &svc.ServiceContext{Config: svc.Config{Environment: "development", SetupToken: "custom-data-fixture-setup", PreviewOrigin: "http://{token}.preview.localhost:8131"}, DB: db, Now: time.Now, Logger: slog.New(slog.NewTextHandler(io.Discard, nil)), Assets: assetstore.Dir{Root: assets}, SealingKey: key, StorefrontPublicKey: key.Public(), StorefrontOrigin: origin}
	m := NewModules(sc)
	user, session, err := signUpVerified(ctx, m, db, "Custom Data acceptance", uuid.NewString()+"@example.test", "custom data fixture password", "custom-data-fixture-setup")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Exec(ctx, `DELETE FROM users WHERE id=$1`, user.ID) })
	store, err := m.Stores.Create(ctx, user.ID, "Custom Data acceptance "+uuid.NewString()[:8])
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Exec(ctx, `DELETE FROM stores WHERE singleton`) })
	var product string
	if err := db.QueryRow(ctx, `INSERT INTO commerce.products(title,slug,product_kind,status) VALUES('Linen Studio Shirt','linen-studio-shirt','simple','active') RETURNING id::text`).Scan(&product); err != nil {
		t.Fatal(err)
	}
	if _, err = db.Exec(ctx, `UPDATE stores SET edge_paused=false WHERE singleton`); err != nil {
		t.Fatal(err)
	}

	library, err := m.Themes.List(ctx, store.ID)
	if err != nil || len(library) == 0 {
		t.Fatalf("theme library: %v", err)
	}
	th := library[0]
	_, documents, err := m.Themes.Documents(ctx, store.ID, th.ID)
	if err != nil {
		t.Fatal(err)
	}
	for _, doc := range documents {
		if doc.Path == "templates/product.json" {
			var tpl map[string]interface{}
			if err = json.Unmarshal(doc.Content, &tpl); err != nil {
				t.Fatal(err)
			}
			sections := tpl["sections"].(map[string]interface{})
			sections["custom_details"] = map[string]interface{}{"type": "rich-text", "blocks": map[string]interface{}{
				"material": map[string]interface{}{"type": "heading", "settings": map[string]interface{}{"heading": "Product details"}},
				"chart":    map[string]interface{}{"type": "text", "settings": map[string]interface{}{"text": "<p>Choose a size chart for this product.</p>"}},
			}, "block_order": []string{"material", "chart"}}
			tpl["order"] = append(tpl["order"].([]interface{}), "custom_details")
			body, _ := json.Marshal(tpl)
			if _, _, err = m.Themes.Save(ctx, store.ID, th.ID, []themes.Change{{Path: doc.Path, Content: body, ExpectedSHA256: doc.SHA256}}); err != nil {
				t.Fatal(err)
			}
		}
	}
	dir := os.Getenv("PW_CUSTOM_DATA_FIXTURE_DIR")
	if dir == "" {
		t.Fatal("PW_CUSTOM_DATA_FIXTURE_DIR required")
	}
	if err = os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	dsn := db.Config().ConnString()
	env := fmt.Sprintf("POSTGRES_DSN=%s\nSEALING_KEY=%s\nASSETS_BASE_URL=http://localhost:8131/assets\nASSETS_DIR=%s\nPREVIEW_DOMAIN=preview.localhost\nADMIN_ORIGIN=http://localhost:5177\nPUBLIC_SCHEME=http\nPORT=8131\nAPP_ENV=development\n", dsn, key.Encode(), assets)
	if err = os.WriteFile(filepath.Join(dir, "storefront.env"), []byte(env), 0600); err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(dir, "paths.txt"), []byte(fmt.Sprintf("store=%s\nproduct=%s\ntheme=%s\norigin=%s\n", store.ID, product, th.ID, store.Domains[0].URL)), 0600); err != nil {
		t.Fatal(err)
	}
	router := chi.NewRouter()
	router.Use(identity.Middleware(m.Accounts.Resolve, false))
	NewRegistry(sc, m).Register(openapi.NewAPI(router, "development", sc.Logger))
	done := make(chan struct{}, 1)
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/custom-data-fixture/login":
			http.SetCookie(w, &http.Cookie{Name: identity.CookieName, Value: session.Token, Path: "/api", HttpOnly: true, SameSite: http.SameSiteLaxMode})
			http.Redirect(w, r, "/store/"+store.ID.String()+"/themes/"+th.ID.String()+"/editor", 303)
		case "/api/v1/custom-data-fixture/stop":
			select {
			case done <- struct{}{}:
			default:
			}
			w.WriteHeader(204)
		default:
			router.ServeHTTP(w, r)
		}
	})
	listener, err := net.Listen("tcp", "127.0.0.1:8130")
	if err != nil {
		t.Fatal(err)
	}
	server := &http.Server{Handler: handler, ReadHeaderTimeout: 5 * time.Second}
	defer server.Close()
	go server.Serve(listener)
	t.Log("Ready: http://localhost:5177/api/v1/custom-data-fixture/login")
	select {
	case <-done:
	case <-time.After(3 * time.Hour):
	}
}
