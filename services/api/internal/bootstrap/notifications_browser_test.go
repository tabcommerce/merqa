package bootstrap

import (
	"context"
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
	"tabcommerce.io/api/internal/svc"
	"tabcommerce.io/platform/assetstore"
	"tabcommerce.io/platform/pgtest"
	"tabcommerce.io/platform/riverqueue"
	"tabcommerce.io/platform/sealedbox"
)

// Opt-in UI fixture uses an isolated PG schema, synthetic account and no Woo connection.
func TestNotificationsBrowserFixture(t *testing.T) {
	if os.Getenv("PW_NOTIFICATIONS_BROWSER_TEST") != "1" {
		t.Skip("manual notification UI fixture")
	}
	ctx := context.Background()
	db := pgtest.IsolatedPool(t)
	key, _ := sealedbox.GenerateKey()
	origin, _ := stores.ParseOrigin("http://{handle}.localhost:8086")
	sc := &svc.ServiceContext{DB: db, Now: time.Now, Config: svc.Config{Environment: "development", SetupToken: "notifications-fixture", PreviewOrigin: "http://{token}.preview.localhost:8086"}, Logger: slog.New(slog.NewTextHandler(io.Discard, nil)), Assets: assetstore.Dir{Root: t.TempDir()}, SealingKey: key, StorefrontPublicKey: key.Public(), StorefrontOrigin: origin}
	if err := riverqueue.Migrate(ctx, db, sc.Logger); err != nil {
		t.Fatal(err)
	}
	m := NewModules(sc)
	user, session, err := signUpVerified(ctx, m, db, "Email acceptance", uuid.NewString()+"@example.test", "fixture password 123", "notifications-fixture")
	if err != nil {
		t.Fatal(err)
	}
	store := pgtest.Store(t, db)
	if _, err = db.Exec(ctx, `INSERT INTO memberships(user_id,role)VALUES($1,'owner')`, user.ID); err != nil {
		t.Fatal(err)
	}
	for _, state := range []string{"failed", "unknown"} {
		if _, err = db.Exec(ctx, `INSERT INTO notification_deliveries(event_id,template,state,provider)VALUES($1,'customer_processing_order',$2,'smtp')`, uuid.New(), state); err != nil {
			t.Fatal(err)
		}
	}
	router := chi.NewRouter()
	router.Use(identity.Middleware(m.Accounts.Resolve, false))
	NewRegistry(sc, m).Register(openapi.NewAPI(router, "development", sc.Logger))
	stop := make(chan struct{}, 1)
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/notification-fixture/login":
			http.SetCookie(w, &http.Cookie{Name: identity.CookieName, Value: session.Token, Path: "/api", HttpOnly: true, SameSite: http.SameSiteLaxMode})
			http.Redirect(w, r, "/store/"+store.String()+"/settings/notifications", 303)
		case "/api/notification-fixture/stop":
			select {
			case stop <- struct{}{}:
			default:
			}
			w.WriteHeader(204)
		default:
			router.ServeHTTP(w, r)
		}
	})
	listener, err := net.Listen("tcp", "127.0.0.1:8087")
	if err != nil {
		t.Fatal(err)
	}
	server := &http.Server{Handler: handler, ReadHeaderTimeout: 5 * time.Second}
	defer server.Close()
	go server.Serve(listener)
	t.Log("Ready: http://localhost:5173/api/notification-fixture/login")
	select {
	case <-stop:
	case <-time.After(30 * time.Minute):
	}
}
