package bootstrap

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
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
	"tabcommerce.io/themeproto/settings"
)

// Manual opt-in fixture: real local theme API/persistence and session; static
// market languages and Custom Data capability only. No real Woo site is used.
func TestThemeTranslationBrowserFixture(t *testing.T) {
	if os.Getenv("PW_THEME_REVIEW_BROWSER") != "1" {
		t.Skip("manual local browser fixture")
	}
	ctx := context.Background()
	db := pgtest.IsolatedPool(t)
	key, _ := sealedbox.GenerateKey()
	origin, _ := stores.ParseOrigin("http://{handle}.localhost:18811")
	sc := &svc.ServiceContext{Config: svc.Config{Environment: "development", SetupToken: "theme-review-local", PreviewOrigin: "http://{token}.localhost:18811"}, DB: db, Now: time.Now, Logger: slog.New(slog.NewTextHandler(io.Discard, nil)), Assets: assetstore.Dir{Root: t.TempDir()}, SealingKey: key, StorefrontPublicKey: key.Public(), StorefrontOrigin: origin}
	m := NewModules(sc)
	// The Starter may contain dynamic sources. This fixture exercises theme
	// translation writes, not Bridge compatibility or dynamic-source resolution.
	m.Themes = themes.New(themes.Deps{DB: db, Assets: sc.Assets})
	user, session, err := signUpVerified(ctx, m, db, "Theme review", uuid.NewString()+"@example.test", "theme review password", "theme-review-local")
	if err != nil {
		t.Fatal(err)
	}
	store, err := m.Stores.Create(ctx, user.ID, "Translation review")
	if err != nil {
		t.Fatal(err)
	}
	list, err := m.Themes.List(ctx, store.ID)
	if err != nil || len(list) == 0 {
		t.Fatalf("theme: %v", err)
	}
	id := list[0].ID
	content, err := m.Themes.Content(ctx, store.ID, id, "fr_FR")
	if err != nil {
		t.Fatal(err)
	}
	var heading themes.ContentField
	for _, f := range content.Fields {
		if f.File == "templates/product.json" && f.Setting == "heading" && f.Block == "" {
			heading = f
		}
	}
	legacy, _ := json.Marshal(settings.ContentTranslations{heading.File: {heading.Section: settings.SectionTranslation{Settings: map[string]string{heading.Setting: "Vous aimerez aussi"}}}})
	if _, _, err = m.Themes.Save(ctx, store.ID, id, []themes.Change{{Path: settings.ContentPath("fr_FR"), Content: legacy}}); err != nil {
		t.Fatal(err)
	}
	router := chi.NewRouter()
	router.Use(http.NewCrossOriginProtection().Handler)
	router.Use(identity.Middleware(m.Accounts.Resolve, false))
	NewRegistry(sc, m).Register(openapi.NewAPI(router, "development", sc.Logger))
	destination := "/store/" + store.ID.String() + "/markets/translations?type=theme&locale=fr_FR&section=" + heading.File + "%23" + heading.Section
	done := make(chan struct{}, 1)
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/theme-review-fixture/login":
			http.SetCookie(w, &http.Cookie{Name: identity.CookieName, Value: session.Token, Path: "/", HttpOnly: true, SameSite: http.SameSiteLaxMode})
			http.Redirect(w, r, destination, 303)
		case "/api/v1/theme-review-fixture/source":
			_, docs, e := m.Themes.Documents(ctx, store.ID, id)
			if e != nil {
				http.Error(w, e.Error(), 500)
				return
			}
			for _, d := range docs {
				if d.Path == heading.File {
					// The fixture changes only the known original heading in its own theme.
					replacement := []byte("You may also like — updated " + r.URL.Query().Get("revision"))
					start := bytes.Index(d.Content, []byte("You may also like"))
					if start < 0 {
						http.Error(w, "missing source", 500)
						return
					}
					end := bytes.IndexByte(d.Content[start:], '"')
					body := append(append(append([]byte{}, d.Content[:start]...), replacement...), d.Content[start+end:]...)
					_, _, e = m.Themes.Save(ctx, store.ID, id, []themes.Change{{Path: d.Path, Content: body, ExpectedSHA256: d.SHA256}})
					if e != nil {
						http.Error(w, e.Error(), 500)
						return
					}
				}
			}
			w.WriteHeader(204)
		case "/api/v1/theme-review-fixture/stop":
			select {
			case done <- struct{}{}:
			default:
			}
			w.WriteHeader(204)
		case "/api/v1/markets":
			// The workbench only needs available languages, unrelated to theme storage.
			w.Header().Set("Content-Type", "application/json")
			io.WriteString(w, `{"data":{"version":"local","shop_currency":"USD","source_locale":"en_US","markets":[{"id":"us","name":"United States","primary":true,"countries":["US"],"currency":"USD","currency_decimals":2,"rate":"1","price_adjustment_percent":0,"rounding":"none","languages":["en_US","fr_FR"]}],"conflicts":[],"options":{"countries":[],"currencies":[],"languages":[{"locale":"en_US","name":"English"},{"locale":"fr_FR","name":"French"}]}}}`)
		default:
			router.ServeHTTP(w, r)
		}
	})
	listener, err := net.Listen("tcp", "127.0.0.1:18810")
	if err != nil {
		t.Fatal(err)
	}
	server := &http.Server{Handler: handler, ReadHeaderTimeout: 5 * time.Second}
	defer server.Close()
	go server.Serve(listener)
	fmt.Println("THEME_REVIEW_BROWSER_READY http://localhost:15183/api/v1/theme-review-fixture/login")
	select {
	case <-done:
	case <-time.After(90 * time.Minute):
		t.Fatal("fixture timed out")
	}
}
