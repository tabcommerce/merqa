package storefront

import (
	"context"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/google/uuid"

	shared "tabcommerce.io/domain/storefront/data"
	"tabcommerce.io/platform/pgtest"
	"tabcommerce.io/storefront/internal/modules/pages"
	"tabcommerce.io/storefront/internal/modules/sites"
)

func TestMarketRecommendationHTTPBoundary(t *testing.T) {
	db := pgtest.IsolatedPool(t)
	ctx := context.Background()
	pgtest.Store(t, db)
	if _, e := db.Exec(ctx, `UPDATE stores SET edge_paused=false WHERE singleton`); e != nil {
		t.Fatal(e)
	}
	if _, e := db.Exec(ctx, `INSERT INTO domains(host,kind) VALUES('shop.test','custom')`); e != nil {
		t.Fatal(e)
	}
	dir := &shared.MarketDirectory{Markets: []shared.Market{
		{ID: "us", Name: "United States", Primary: true, Countries: []string{"US"}, Paths: []shared.MarketPath{{Locale: "en_US", Prefix: ""}}},
		{ID: "fr", Name: "France", Countries: []string{"FR"}, Paths: []shared.MarketPath{{Locale: "fr_FR", Prefix: "/fr"}}},
	}}
	if _, err := db.Exec(ctx, `INSERT INTO store_markets(markets) VALUES('[{"id":"us","name":"United States","primary":true,"countries":["US"],"currency":"USD","languages":["en_US"]},{"id":"fr","name":"France","countries":["FR"],"currency":"EUR","languages":["fr_FR"]}]') ON CONFLICT (singleton) DO UPDATE SET markets=excluded.markets`); err != nil {
		t.Fatal(err)
	}
	h := NewHandler(Deps{PreviewDomain: "preview.test", Sites: sites.New(sites.Deps{DB: db}), Pages: pages.New(pages.Deps{Markets: func(context.Context, uuid.UUID) (*shared.MarketDirectory, error) { return dir, nil }})})
	for _, tc := range []struct {
		name, host, body string
		trusted          bool
		status           int
		suggest          bool
	}{
		{"untrusted header", "shop.test", `{"path":"/"}`, false, 200, false},
		{"trusted country", "shop.test", `{"path":"/"}`, true, 200, true},
		{"explicit market", "shop.test", `{"path":"/fr/"}`, true, 200, false},
		{"private checkout", "shop.test", `{"path":"/checkout"}`, true, 200, false},
		{"preview", "token.preview.test", `{"path":"/"}`, true, 404, false},
		{"foreign host", "other.test", `{"path":"/"}`, true, 404, false},
		{"external path", "shop.test", `{"path":"https://evil.test/"}`, true, 400, false},
		{"unknown input", "shop.test", `{"path":"/","country":"FR"}`, true, 400, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h.deps.EdgeCountry = tc.trusted
			r := httptest.NewRequest("POST", "http://"+tc.host+"/api/storefront/v1/markets/recommendation", strings.NewReader(tc.body))
			r.Header.Set("X-Merqa-Edge-Country", "FR")
			w := httptest.NewRecorder()
			h.marketRecommendation(w, r)
			if w.Code != tc.status || w.Header().Get("Cache-Control") != "private, no-store" {
				t.Fatalf("%d %s", w.Code, w.Body.String())
			}
			if strings.Contains(w.Body.String(), `"France"`) != tc.suggest {
				t.Fatalf("suggestion %s", w.Body.String())
			}
		})
	}
}
