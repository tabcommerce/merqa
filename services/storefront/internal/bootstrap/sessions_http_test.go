package bootstrap

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"tabcommerce.io/platform/pgtest"
	"tabcommerce.io/platform/sealedbox"
	"tabcommerce.io/storefront/internal/modules/sessions"
	"tabcommerce.io/storefront/internal/svc"
)

const browserUA = "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/120.0.0.0 Safari/537.36"

// bufferedSessions is the store's open session_buffer rows as "country:sessions".
func bufferedSessions(t *testing.T, pool *pgxpool.Pool, store uuid.UUID) []string {
	t.Helper()
	rows, err := pool.Query(context.Background(), `SELECT country || ':' || sessions FROM session_buffer ORDER BY country`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var s string
		if err := rows.Scan(&s); err != nil {
			t.Fatal(err)
		}
		out = append(out, s)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return out
}

// A newly seeded store has saved no markets. A US-only store uses the
// geographic legacy default without an explicit merchant override.
var sessionBeaconMarkets = []struct {
	name            string
	directory       string
	requiresConsent bool
}{
	{"required without markets", "", true},
	{"required DE", `[{"id":"de","name":"Germany","primary":true,"countries":["DE"],"currency":"EUR","languages":["de_DE"]}]`, true},
	{"legacy US", `[{"id":"us","name":"United States","primary":true,"countries":["US"],"currency":"USD","languages":["en_US"]}]`, false},
}

func grantBeaconAnalytics(r *http.Request, store uuid.UUID) {
	r.AddCookie(&http.Cookie{Name: "__Host-merqa_consent", Value: fmt.Sprintf("v1.%s.10.%d", store, time.Now().Unix())})
}

func assertBeaconBuffer(t *testing.T, collector *sessions.Collector, pool *pgxpool.Pool, store uuid.UUID, want ...string) {
	t.Helper()
	if err := collector.Flush(context.Background()); err != nil {
		t.Fatal(err)
	}
	if got := bufferedSessions(t, pool, store); !slices.Equal(got, want) {
		t.Fatalf("session buffer = %v, want %v", got, want)
	}
}

// TestSessionBeaconHTTP: POST /__merqa/v on a store host always answers 204
// no-store; a valid beacon reaches the buffer on flush, and without the Edge
// a client-sent country is ignored (packages/contracts/analytics.md).
func TestSessionBeaconHTTP(t *testing.T) {
	t.Setenv("EDGE_ORIGIN_SECRET", "")
	for _, market := range sessionBeaconMarkets {
		t.Run(market.name, func(t *testing.T) {
			pool := pgtest.Pool(t)
			key, _ := sealedbox.GenerateKey()
			host := "s-" + uuid.NewString()[:8] + ".test"
			store, _ := seedStore(t, pool, host, "Demo")
			if market.directory != "" {
				seedMarkets(t, pool, store, market.directory)
			}
			sc := &svc.ServiceContext{Config: svc.Config{Environment: "development", AssetsBaseURL: "https://assets.test", PreviewDomain: "preview.test", Secure: true},
				Logger: slog.New(slog.NewTextHandler(io.Discard, nil)), DB: pool, Now: time.Now, SealingKey: key}
			modules := NewModules(sc)
			router := withTestWorker(t, NewRouter(sc, modules))
			post := func(host, origin, body string, grant bool) *httptest.ResponseRecorder {
				r := httptest.NewRequest(http.MethodPost, "/__merqa/v", strings.NewReader(body))
				r.Host = host
				if grant {
					grantBeaconAnalytics(r, store)
				}
				r.Header.Set("Origin", origin)
				r.Header.Set("Content-Type", "text/plain;charset=UTF-8")
				r.Header.Set("User-Agent", browserUA)
				r.Header.Set("X-Merqa-Edge-Country", "FR")
				w := httptest.NewRecorder()
				router.ServeHTTP(w, r)
				return w
			}
			if market.requiresConsent {
				w := post(host, "https://"+host, `{"e":"s","p":"/","r":""}`, false)
				if w.Code != http.StatusNoContent || w.Header().Get("Cache-Control") != "no-store" {
					t.Fatalf("unconsented response: %d %q", w.Code, w.Header().Get("Cache-Control"))
				}
				assertBeaconBuffer(t, modules.Sessions, pool, store)
			}
			for name, w := range map[string]*httptest.ResponseRecorder{
				"valid":        post(host, "https://"+host, `{"e":"s","p":"/","r":""}`, market.requiresConsent),
				"foreign":      post(host, "https://evil.test", `{"e":"s","p":"/","r":""}`, market.requiresConsent),
				"malformed":    post(host, "https://"+host, `{"e":"s"`, market.requiresConsent),
				"unknown host": post("nobody-"+host, "https://nobody-"+host, `{"e":"s","p":"/"}`, market.requiresConsent),
				"preview host": post("tok.preview.test", "https://tok.preview.test", `{"e":"s","p":"/"}`, market.requiresConsent),
			} {
				if w.Code != http.StatusNoContent || w.Header().Get("Cache-Control") != "no-store" || w.Body.Len() != 0 {
					t.Errorf("%s: %d %q %q", name, w.Code, w.Header().Get("Cache-Control"), w.Body.String())
				}
			}
			assertBeaconBuffer(t, modules.Sessions, pool, store, ":1")
		})
	}
}
