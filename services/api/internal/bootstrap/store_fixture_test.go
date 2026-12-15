package bootstrap

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"tabcommerce.io/api/internal/http/identity"
	"tabcommerce.io/api/internal/modules"
	"tabcommerce.io/api/internal/modules/accounts"
	"tabcommerce.io/api/internal/svc"
	"tabcommerce.io/platform/pgtest"
	"tabcommerce.io/platform/sealedbox"
)

// storeFixture serves authenticated Admin routes against the test store database.
type storeFixture struct {
	t       *testing.T
	db      *pgxpool.Pool
	sc      *svc.ServiceContext
	m       *modules.Services
	router  http.Handler
	session accounts.Session
	store   uuid.UUID
}

type fixtureTransport func(*http.Request) (*http.Response, error)

func (f fixtureTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func newStoreFixture(t *testing.T) *storeFixture {
	t.Helper()
	return storeFixtureWithPool(t, pgtest.PristinePool(t))
}

func storeFixtureWithPool(t *testing.T, db *pgxpool.Pool) *storeFixture {
	t.Helper()
	key, _ := sealedbox.GenerateKey()
	return storeFixtureWithServiceContext(t, &svc.ServiceContext{DB: db, Now: time.Now, Logger: slog.New(slog.NewTextHandler(io.Discard, nil)), SealingKey: key, StorefrontPublicKey: key.Public(), Config: svc.Config{Environment: "development", PreviewOrigin: "https://{token}.preview.test"}})
}

// storeFixtureWithServiceContext serves the Admin from a prepared service context.
func storeFixtureWithServiceContext(t *testing.T, sc *svc.ServiceContext) *storeFixture {
	t.Helper()
	w := &storeFixture{t: t, db: sc.DB, sc: sc}
	w.router = newRouter(w.sc)
	// The same wiring the router uses, for what the test does as an operator or reads directly.
	w.m = NewModules(w.sc)
	_, w.session, w.store = w.shop()
	return w
}

// shop seeds an owner and source record so the tests can also exercise source replacement.
func (w *storeFixture) shop() (accounts.User, accounts.Session, uuid.UUID) {
	w.t.Helper()
	ctx := context.Background()
	user, session, err := signUpVerified(ctx, w.m, w.db, "Store owner", uuid.NewString()+"@example.test", "test-password-with-length")
	if err != nil {
		w.t.Fatal(err)
	}
	store := pgtest.Store(w.t, w.db)
	if _, err := w.db.Exec(ctx, `INSERT INTO memberships(user_id,role) VALUES($1,'owner')`, user.ID); err != nil {
		w.t.Fatal(err)
	}

	return user, session, store
}

// admin is a request to the Admin API in the owner's session.
func (w *storeFixture) admin(method, path, body string) *httptest.ResponseRecorder {
	return w.adminAs(w.session.Token, w.store, method, path, body)
}

func (w *storeFixture) adminAs(session string, store uuid.UUID, method, path, body string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	req.Header.Set(identity.StoreHeader, store.String())
	if session != "" {
		req.AddCookie(&http.Cookie{Name: identity.CookieName, Value: session})
	}
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	rec := httptest.NewRecorder()
	w.router.ServeHTTP(rec, req)
	return rec
}
