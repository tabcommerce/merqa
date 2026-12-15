package storefront

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"

	"tabcommerce.io/domain/platformevents"
	"tabcommerce.io/platform/eventbus"
	cartroutes "tabcommerce.io/storefront/internal/http/routes/cart"
	"tabcommerce.io/storefront/internal/modules/events"
	"tabcommerce.io/storefront/internal/modules/lastgood"
	"tabcommerce.io/storefront/internal/storeapi"

	"tabcommerce.io/domain/storefront/account"
	"tabcommerce.io/platform/pgtest"
	"tabcommerce.io/storefront/internal/modules/pages"
	"tabcommerce.io/storefront/internal/modules/sessions"
	"tabcommerce.io/storefront/internal/modules/sites"
)

// Exercise the actual collector, private tag frame and anonymous counters through their handlers.
func TestConsentAtPrivateIngress(t *testing.T) {
	db := pgtest.IsolatedPool(t)
	ctx := context.Background()
	id := pgtest.Store(t, db)
	for _, q := range []string{
		"UPDATE stores SET edge_paused=false WHERE singleton",
		"INSERT INTO domains(host,kind) VALUES('shop.test','custom')",
		`INSERT INTO store_markets(markets) VALUES('[{"id":"de","name":"Deutschland","primary":true,"countries":["DE"],"currency":"EUR","languages":["de_DE"]},{"id":"us","name":"United States","countries":["US"],"currency":"USD","languages":["en_US"]}]') ON CONFLICT (singleton) DO UPDATE SET markets=excluded.markets`,
		"INSERT INTO google_tag_containers(container_id) VALUES('GTM-TEST123') ON CONFLICT (singleton) DO UPDATE SET container_id=excluded.container_id",
	} {
		if _, err := db.Exec(ctx, q); err != nil {
			t.Fatal(err)
		}
	}
	h := NewHandler(Deps{Secure: true, Sites: sites.New(sites.Deps{DB: db}), Sessions: sessions.New(sessions.Deps{DB: db})})
	choice := func(bits string) string {
		return fmt.Sprintf("__Host-merqa_consent=v1.%s.%s.%d", id, bits, time.Now().Unix())
	}
	var total int
	for _, c := range []struct {
		name, market, cookie, gpc string
		measure, frame            bool
	}{
		{"no choice", "de", "", "", false, false}, {"old grant", "de", "merqa_tracking=granted", "", false, false},
		{"marketing", "de", choice("01"), "", false, false}, {"analytics", "de", choice("10"), "", true, false},
		{"both", "de", choice("11"), "", true, true}, {"withdraw", "de", choice("00"), "", false, false},
		{"GPC", "de", choice("11"), "1", false, false},
		// The market that does not ask: measured and tagged until the shopper opts out.
		// There an opt-out has no end date; where the market asks, a grant ends 180 days after the decision.
		{"no-ask opt-out from two years ago", "us", fmt.Sprintf("__Host-merqa_consent=v1.%s.00.%d", id, time.Now().AddDate(-2, 0, 0).Unix()), "", false, false},
		{"no-ask marketing opt-out from two years ago", "us", fmt.Sprintf("__Host-merqa_consent=v1.%s.10.%d", id, time.Now().AddDate(-2, 0, 0).Unix()), "", true, false},
		{"asking grant from 181 days ago", "de", fmt.Sprintf("__Host-merqa_consent=v1.%s.11.%d", id, time.Now().AddDate(0, 0, -181).Unix()), "", false, false},
		{"no-ask default", "us", "", "", true, true}, {"no-ask opt-out", "us", choice("00"), "", false, false},
		{"no-ask marketing opt-out", "us", choice("10"), "", true, false}, {"no-ask old denial", "us", "merqa_tracking=denied", "", false, false},
		{"no-ask GPC", "us", "", "1", true, false}, {"no-ask choice over GPC", "us", choice("11"), "1", true, true},
		{"old mixed page", "", "merqa_tracking=granted", "", false, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			r := httptest.NewRequest("POST", "https://shop.test/__merqa/v?market="+c.market, strings.NewReader(`{"e":"s","p":"/","r":"","us":"","um":"","uc":""}`))
			r.Header.Set("Cookie", c.cookie)
			r.Header.Set("Sec-GPC", c.gpc)
			r.Header.Set("Origin", "https://shop.test")
			r.Header.Set("User-Agent", "Mozilla/5.0 (X11; Linux x86_64) AppleWebKit/537.36 Chrome/122.0 Safari/537.36")
			w := httptest.NewRecorder()
			h.visit(w, r)
			if err := h.deps.Sessions.Flush(ctx); err != nil {
				t.Fatal(err)
			}
			var n int
			if err := db.QueryRow(ctx, "SELECT COALESCE(sum(sessions),0) FROM session_buffer").Scan(&n); err != nil {
				t.Fatal(err)
			}
			if c.measure {
				total++
			}
			if w.Code != 204 || n != total {
				t.Fatalf("beacon %d, rows %d want %d", w.Code, n, total)
			}
			r.Header.Set("Sec-Fetch-Dest", "iframe")
			w = httptest.NewRecorder()
			h.googleTagFrame(w, r)
			if strings.Contains(w.Body.String(), "gtm.js?id=") != c.frame || w.Header().Get("Cache-Control") != "private, no-store" {
				t.Errorf("frame %d: %s", w.Code, w.Body.String())
			}
		})
	}
	for _, origin := range []string{"https://other.test", "https://shop.test"} {
		r := httptest.NewRequest("POST", "https://shop.test/__merqa/consent-count?market=de&event=shown", nil)
		r.Header.Set("Origin", origin)
		w := httptest.NewRecorder()
		h.consentCount(w, r)
		if (w.Code == 204) != (origin == "https://shop.test") {
			t.Fatal(w.Code)
		}
	}
	var shown int
	if err := db.QueryRow(ctx, "SELECT shown FROM consent_daily WHERE market='de'").Scan(&shown); err != nil || shown != 1 {
		t.Fatal(err, shown)
	}
	// The choice is stored again by the server: a cookie a script wrote is cut to seven days by some
	// browsers, one the server sets keeps its period. Every page's bootstrap does it, and the keep endpoint
	// does it right after a choice. The value is the visitor's own record, unchanged.
	now := time.Now().Unix()
	record := func(bits string, age time.Duration) string {
		return fmt.Sprintf("v1.%s.%s.%d", id, bits, time.Now().Add(-age).Unix())
	}
	const day = 24 * time.Hour
	old, fresh, lapsed := record("00", 500*day), record("11", 10*day), record("11", 181*day)
	for _, c := range []struct {
		name, method, target, referer, cookie string
		want                                  []string
		// The consent record's Max-Age, within a few seconds.
		age int64
	}{
		{"bootstrap on a no-ask page renews an old opt-out", "GET", "/__merqa/consent.js", "https://shop.test/us/", "__Host-merqa_consent=" + old, []string{"__Host-merqa_consent=" + old}, 400 * 86400},
		{"with the older answer beside it", "GET", "/__merqa/consent.js", "https://shop.test/us/products/a", "__Host-merqa_consent=" + old + "; merqa_tracking=denied", []string{"__Host-merqa_consent=" + old, "merqa_tracking=denied"}, 400 * 86400},
		{"the older answer alone", "GET", "/__merqa/consent.js?view=1&market=us", "https://shop.test/us/", "merqa_tracking=denied", []string{"merqa_tracking=denied"}, 400 * 86400},
		{"a page that asks keeps what is left of 180 days", "GET", "/__merqa/consent.js", "https://shop.test/", "__Host-merqa_consent=" + fresh, []string{"__Host-merqa_consent=" + fresh}, 170 * 86400},
		{"and nothing once they are over", "GET", "/__merqa/consent.js", "https://shop.test/", "__Host-merqa_consent=" + lapsed, nil, 0},
		{"nor the older answer alone", "GET", "/__merqa/consent.js", "https://shop.test/", "merqa_tracking=denied", nil, 0},
		{"no referrer in a store with a market that asks: the stricter period", "GET", "/__merqa/consent.js", "", "__Host-merqa_consent=" + fresh, []string{"__Host-merqa_consent=" + fresh}, 170 * 86400},
		{"no referrer and an old record: left alone", "GET", "/__merqa/consent.js", "", "__Host-merqa_consent=" + old, nil, 0},
		{"a foreign referrer does not pick the market", "GET", "/__merqa/consent.js", "https://other.test/us/", "__Host-merqa_consent=" + old, nil, 0},
		{"no choice, no cookie", "GET", "/__merqa/consent.js", "https://shop.test/us/", "", nil, 0},
		{"another store's record", "GET", "/__merqa/consent.js", "https://shop.test/us/", "__Host-merqa_consent=v1.9ff62b48-2ba3-4dc7-9c47-d2fedbf2cee1.00." + fmt.Sprint(now), nil, 0},
		{"a duplicated record", "GET", "/__merqa/consent.js", "https://shop.test/us/", "__Host-merqa_consent=" + old + "; __Host-merqa_consent=" + fresh, nil, 0},
		{"a record dated ahead", "GET", "/__merqa/consent.js", "https://shop.test/us/", fmt.Sprintf("__Host-merqa_consent=v1.%s.00.%d", id, now+3600), nil, 0},
		{"the unprefixed name is not this origin's", "GET", "/__merqa/consent.js", "https://shop.test/us/", "merqa_consent=" + old, nil, 0},
		{"keep after a choice, no-ask market", "POST", "/__merqa/consent-keep?market=us", "", "__Host-merqa_consent=" + fresh + "; merqa_tracking=granted", []string{"__Host-merqa_consent=" + fresh, "merqa_tracking=granted"}, 400 * 86400},
		{"keep after a choice, asking market", "POST", "/__merqa/consent-keep?market=de", "", "__Host-merqa_consent=" + fresh + "; merqa_tracking=granted", []string{"__Host-merqa_consent=" + fresh, "merqa_tracking=granted"}, 170 * 86400},
		{"keep with an unknown market: the stricter period", "POST", "/__merqa/consent-keep?market=zz", "", "__Host-merqa_consent=" + old, nil, 0},
	} {
		t.Run(c.name, func(t *testing.T) {
			r := httptest.NewRequest(c.method, "https://shop.test"+c.target, nil)
			r.Header.Set("Cookie", c.cookie)
			r.Header.Set("Origin", "https://shop.test")
			if c.referer != "" {
				r.Header.Set("Referer", c.referer)
			}
			w := httptest.NewRecorder()
			router := chi.NewRouter()
			h.Register(router)
			router.ServeHTTP(w, r)
			if (c.method == "GET" && (w.Code != 200 || !strings.Contains(w.Body.String(), "MerqaConsent"))) || (c.method == "POST" && w.Code != 204) || w.Header().Get("Cache-Control") != "private, no-store" {
				t.Fatalf("%d %q", w.Code, w.Header().Get("Cache-Control"))
			}
			got := w.Result().Cookies()
			if len(got) != len(c.want) {
				t.Fatalf("cookies %v, want %v", w.Header().Values("Set-Cookie"), c.want)
			}
			for i, k := range got {
				if k.Name+"="+k.Value != c.want[i] || k.Path != "/" || k.SameSite != http.SameSiteLaxMode || !k.Secure || k.HttpOnly || k.Domain != "" || !k.Expires.IsZero() ||
					int64(k.MaxAge) > c.age || int64(k.MaxAge) < c.age-10 {
					t.Errorf("cookie %q, want %s for about %d seconds", w.Header().Values("Set-Cookie")[i], c.want[i], c.age)
				}
			}
		})
	}
	// Only the storefront's own pages can ask for it.
	for origin, code := range map[string]int{"https://other.test": 403, "": 403, "https://shop.test": 204} {
		r := httptest.NewRequest("POST", "https://shop.test/__merqa/consent-keep?market=us", nil)
		r.Header.Set("Cookie", "__Host-merqa_consent="+old)
		if origin != "" {
			r.Header.Set("Origin", origin)
		}
		w := httptest.NewRecorder()
		h.consentKeep(w, r)
		if w.Code != code || (code != 204 && len(w.Result().Cookies()) != 0) {
			t.Errorf("origin %q: %d %v", origin, w.Code, w.Header().Values("Set-Cookie"))
		}
	}
	r := httptest.NewRequest("POST", "https://shop.test/__merqa/consent-keep?market=us", nil)
	r.Header.Set("Cookie", "__Host-merqa_consent="+old)
	r.Header.Set("Origin", "https://shop.test")
	r.Header.Set("Sec-Fetch-Site", "cross-site")
	w := httptest.NewRecorder()
	if h.consentKeep(w, r); w.Code != 403 || len(w.Result().Cookies()) != 0 {
		t.Errorf("cross-site: %d", w.Code)
	}
}

func TestBootstrapPropagatesHeaderOnlyGPCWithoutCaching(t *testing.T) {
	for _, value := range []string{"", "1"} {
		r := httptest.NewRequest("GET", "https://shop.test/__merqa/consent.js", nil)
		r.Header.Set("Sec-GPC", value)
		w := httptest.NewRecorder()
		NewHandler(Deps{}).serveConsentScript(w, r)
		if w.Header().Get("Cache-Control") != "private, no-store" || strings.HasPrefix(w.Body.String(), "window.__merqaGPC=true;") != (value == "1") {
			t.Fatalf("GPC %q cache %q", value, w.Header().Get("Cache-Control"))
		}
	}
}

func TestPrivateShopperShellsCarryTheSameConsentConfiguration(t *testing.T) {
	const head = `<meta name="merqa-consent" content="required" data-store="shop" data-market="de"><script src="/__merqa/consent.js"></script>`
	for _, view := range []string{"checkout", "receipt", "account"} {
		w := httptest.NewRecorder()
		var err error
		if view == "account" {
			err = writeAccount(w, &account.Page{ConsentHead: head}, nil, true, false)
		} else {
			err = writeCheckout(w, &pages.CheckoutPage{ConsentHead: head, ReceiptKey: view == "receipt"}, nil, true, false, false)
		}
		if err != nil || !strings.Contains(w.Body.String(), head) || !strings.Contains(w.Body.String(), "data-merqa-consent-controls") || !strings.Contains(w.Header().Get("Cache-Control"), "no-store") {
			t.Fatalf("%s: missing configuration or private cache marker: %v", view, err)
		}
	}
}

func TestMarketingObservationRequiresVisitorGrant(t *testing.T) {
	db := pgtest.IsolatedPool(t)
	ctx := context.Background()
	store := pgtest.Store(t, db)
	for _, q := range []string{
		"UPDATE stores SET edge_paused=false WHERE singleton",
		"INSERT INTO klaviyo_settings(sealed_api_key,sealing_key_id,enabled,verified_at) VALUES('fixture','test',true,now())",
		"INSERT INTO domains(host,kind) VALUES('mail.test','custom')",
		`INSERT INTO store_markets(markets) VALUES('[{"id":"de","name":"Deutschland","primary":true,"countries":["DE"],"currency":"EUR","languages":["de_DE"]},{"id":"us","name":"United States","countries":["US"],"currency":"USD","languages":["en_US"]}]') ON CONFLICT (singleton) DO UPDATE SET markets=excluded.markets`,
	} {
		if _, err := db.Exec(ctx, q); err != nil {
			t.Fatal(err)
		}
	}
	if err := eventbus.Initialize(ctx, db, eventbus.Topic); err != nil {
		t.Fatal(err)
	}
	previous := platformevents.Consumers
	platformevents.Consumers = []platformevents.Consumer{platformevents.Apps}
	t.Cleanup(func() { platformevents.Consumers = previous })
	h := NewHandler(Deps{Secure: true, Sites: sites.New(sites.Deps{DB: db}), CartCookies: cartroutes.Cookies{Secure: true}, MarketingShopper: func(_ context.Context, id uuid.UUID, session, cart string) (storeapi.MarketingShopper, error) {
		if id != store || session != "123" {
			t.Fatalf("unexpected shopper")
		}
		return storeapi.MarketingShopper{Known: true, SubscriptionID: 77}, nil
	}, Events: events.New(events.Deps{DB: db, Logger: slog.Default()})})
	choice := func(bits string) string {
		return fmt.Sprintf("__Host-merqa_consent=v1.%s.%s.%d", store, bits, time.Now().Unix())
	}
	// Browser-submitted identity or address is discarded before resolving a real credential.
	for _, extra := range []string{`"visitor":"77"`, `"subscription_id":77`, `"email":"private@example.test"`} {
		r := httptest.NewRequest("POST", "https://mail.test/__merqa/marketing?market=de", strings.NewReader(`{"topic":"product.viewed","product":19,`+extra+`}`))
		r.Header.Set("Cookie", "__Host-merqa_customer=MTIz; "+choice("01"))
		r.Header.Set("Origin", "https://mail.test")
		r.Header.Set("Referer", "https://mail.test/products/tee")
		h.marketingObservation(httptest.NewRecorder(), r)
	}
	// No shopper credential, even with a marketing grant: no private hint and no receipt.
	for _, method := range []string{"GET", "POST"} {
		r := httptest.NewRequest(method, "https://mail.test/__merqa/marketing?market=de", strings.NewReader(`{"topic":"product.viewed","product":19}`))
		r.Header.Set("Cookie", choice("01"))
		r.Header.Set("Origin", "https://mail.test")
		r.Header.Set("Referer", "https://mail.test/products/tee")
		w := httptest.NewRecorder()
		if method == "GET" {
			h.serveConsentScript(w, r)
			if strings.Contains(w.Body.String(), "window.__merqaEmailShopper=true") {
				t.Fatal("anonymous hint")
			}
		} else {
			h.marketingObservation(w, r)
		}
	}
	total := 0
	for i, c := range []struct {
		market, cookie, gpc, origin string
		want                        bool
	}{
		{"de", "", "", "https://mail.test", false}, {"de", "merqa_tracking=granted", "", "https://mail.test", false},
		{"de", choice("10"), "", "https://mail.test", false}, {"de", choice("01"), "", "https://mail.test", true},
		{"de", choice("11"), "1", "https://mail.test", false}, {"de", choice("01"), "", "https://foreign.test", false},
		// The market that does not ask: allowed until the shopper opts out or sends Global Privacy Control.
		{"us", "", "", "https://mail.test", true}, {"us", "merqa_tracking=granted", "", "https://mail.test", true},
		{"us", choice("00"), "", "https://mail.test", false}, {"us", choice("01"), "", "https://mail.test", true},
		{"us", "", "1", "https://mail.test", false}, {"us", "merqa_tracking=denied", "", "https://mail.test", false},
	} {
		for _, topic := range []string{"product.viewed", "cart.added"} {
			r := httptest.NewRequest("POST", "https://mail.test/__merqa/marketing?market="+c.market, strings.NewReader(fmt.Sprintf(`{"topic":"%s","product":%d}`, topic, i+1)))
			r.Header.Set("Cookie", "__Host-merqa_customer=MTIz; "+c.cookie)
			r.Header.Set("Sec-GPC", c.gpc)
			r.Header.Set("Origin", c.origin)
			path := "/products/tee"
			if c.market == "us" {
				path = "/us" + path
			}
			r.Header.Set("Referer", "https://mail.test"+path)
			w := httptest.NewRecorder()
			h.marketingObservation(w, r)
			if c.want {
				total++
			}
			var count int
			if err := db.QueryRow(ctx, "SELECT count(*) FROM event_receipts").Scan(&count); err != nil || count != total || w.Code != 204 {
				t.Fatalf("%s case %d: count=%d want=%d status=%d err=%v", topic, i, count, total, w.Code, err)
			}
		}
	}
}

func TestEmailMarketingLookupFailureMarksPage(t *testing.T) {
	db := pgtest.IsolatedPool(t)
	store := pgtest.Store(t, db)
	if _, err := db.Exec(context.Background(), "ALTER TABLE klaviyo_settings RENAME COLUMN enabled TO unavailable"); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if _, err := db.Exec(context.Background(), "ALTER TABLE klaviyo_settings RENAME COLUMN unavailable TO enabled"); err != nil {
			t.Error(err)
		}
	})
	h := NewHandler(Deps{Sites: sites.New(sites.Deps{DB: db})})
	w := httptest.NewRecorder()
	lastgood.Middleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if h.marketingEnabled(r, store) || !lastgood.Marked(r.Context()) {
			t.Fatal("expected degraded render")
		}
		w.Header().Set("Cache-Control", "public")
		w.Header().Set("Cache-Tag", "store")
		w.WriteHeader(200)
	})).ServeHTTP(w, httptest.NewRequest("GET", "https://mail.test", nil))
	if w.Header().Get("Cache-Control") != "no-store" || w.Header().Get("Cache-Tag") != "" {
		t.Fatal(w.Header())
	}
}

func TestLazyShopperOriginTraffic(t *testing.T) {
	db := pgtest.IsolatedPool(t)
	store := pgtest.Store(t, db)
	ctx := context.Background()
	for _, q := range []string{
		"UPDATE stores SET edge_paused=false WHERE singleton",
		"INSERT INTO domains(host,kind) VALUES('mail.test','custom')",
		`INSERT INTO store_markets(markets) VALUES('[{"id":"de","name":"Deutschland","primary":true,"countries":["DE"],"currency":"EUR","languages":["de_DE"]}]') ON CONFLICT (singleton) DO UPDATE SET markets=excluded.markets`,
		"INSERT INTO klaviyo_settings(sealed_api_key,sealing_key_id,enabled,verified_at) VALUES('fixture','test',false,now())",
	} {
		if _, err := db.Exec(ctx, q); err != nil {
			t.Fatal(err)
		}
	}
	hang := make(chan struct{})
	entered := make(chan struct{}, 1)
	var calls atomic.Int32
	h := NewHandler(Deps{Secure: true, Sites: sites.New(sites.Deps{DB: db}),
		CartCookies: cartroutes.Cookies{Secure: true},
		MarketingShopper: func(ctx context.Context, _ uuid.UUID, _, cart string) (storeapi.MarketingShopper, error) {
			calls.Add(1)
			if cart == "hang" {
				entered <- struct{}{}
				select {
				case <-ctx.Done():
					return storeapi.MarketingShopper{}, ctx.Err()
				case <-hang:
				}
			}
			if cart == "confirmed" {
				return storeapi.MarketingShopper{Known: true, SubscriptionID: 19}, nil
			}
			return storeapi.MarketingShopper{}, nil
		}})
	router := chi.NewRouter()
	h.Register(router)
	read := func(query, cart, bits string) string {
		r := httptest.NewRequest("GET", "https://mail.test/__merqa/consent.js"+query, nil)
		r.Header.Set("Cookie", fmt.Sprintf("__Host-merqa_cart=%s; __Host-merqa_consent=v1.%s.%s.%d", cart, store, bits, time.Now().Unix()))
		r.Header.Set("Referer", "https://mail.test/products/tee")
		w := httptest.NewRecorder()
		router.ServeHTTP(w, r)
		return w.Body.String()
	}
	if read("?shopper=1", "off", "01") != "false" {
		t.Fatal("disabled store")
	}
	if _, err := db.Exec(ctx, "UPDATE klaviyo_settings SET enabled=true"); err != nil {
		t.Fatal(err)
	}
	if read("?shopper=1", "denied", "00") != "false" || calls.Load() != 0 {
		t.Fatal("lookup before store flag and permission")
	}
	done := make(chan string, 1)
	go func() { done <- read("", "hang", "01") }()
	select {
	case <-entered:
		close(hang)
		<-done
		t.Fatal("consent bootstrap waited on the subscriber origin")
	case script := <-done:
		close(hang)
		if !strings.Contains(script, "window.__merqaEmailSession=true") {
			t.Fatal("missing request-local cookie hint")
		}
	case <-time.After(2 * time.Second):
		close(hang)
		<-done
		t.Fatal("consent bootstrap stalled")
	}
	for range 12 {
		read("", "anonymous-cart", "01")
		if read("?shopper=1", "anonymous-cart", "01") != "false" {
			t.Fatal("unidentified cart")
		}
	}
	if n := calls.Load(); n != 1 {
		t.Fatalf("12 page views made %d subscriber reads", n)
	}
	// The private hint and observation path resolve the same cached Woo reference.
	if read("?shopper=1", "confirmed", "01") != "true" {
		t.Fatal("confirmed hint")
	}
	r := httptest.NewRequest("POST", "https://mail.test/__merqa/marketing?market=de", nil)
	r.Header.Set("Referer", "https://mail.test/products/tee")
	r.Header.Set("Cookie", fmt.Sprintf("__Host-merqa_cart=confirmed; __Host-merqa_consent=v1.%s.01.%d", store, time.Now().Unix()))
	if _, shopper := h.marketingShopper(r, true); shopper.SubscriptionID != 19 || calls.Load() != 2 {
		t.Fatal("collector reread origin")
	}

	for _, change := range []struct {
		method, path string
		status       int
		invalidate   bool
	}{
		{"POST", "/forms/subscribe", 200, true}, {"POST", "/forms/subscription", 200, true},
		{"PUT", "/checkout/customer", 200, true}, {"POST", "/checkout", 200, true},
		{"POST", "/account/email", 200, true}, {"POST", "/account/logout", 200, true},
		{"POST", "/forms/subscription", 422, false}, {"POST", "/cart/items", 200, false},
	} {
		before := calls.Load()
		mutate := httptest.NewRequest(change.method, "https://mail.test/api/storefront/v1"+change.path, nil)
		mutate.Header.Set("Cookie", "__Host-merqa_cart=confirmed")
		h.InvalidateSubscriberOnChange(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(change.status) })).ServeHTTP(httptest.NewRecorder(), mutate)
		read("?shopper=1", "confirmed", "01")
		if (calls.Load() > before) != change.invalidate {
			t.Errorf("invalidation after %s %s %d", change.method, change.path, change.status)
		}
	}

}

func TestConsentStoreBudget(t *testing.T) {
	db := pgtest.IsolatedPool(t)
	pgtest.Store(t, db)
	ctx := t.Context()
	for _, q := range []string{
		"UPDATE stores SET edge_paused=false WHERE singleton",
		"INSERT INTO domains(host,kind) VALUES('consent.test','custom')",
		"INSERT INTO store_markets(markets) VALUES('[{\"id\":\"de\",\"name\":\"Deutschland\",\"primary\":true,\"currency\":\"EUR\",\"languages\":[\"de_DE\"]}]') ON CONFLICT (singleton) DO UPDATE SET markets=excluded.markets",
	} {
		if _, err := db.Exec(ctx, q); err != nil {
			t.Fatal(err)
		}
	}
	// Seed a nearly full minute without executing thousands of requests.
	if _, err := db.Exec(ctx, "INSERT INTO consent_minute_budget(window_start,used) VALUES(date_trunc('minute',clock_timestamp())+interval '1 minute',2399)"); err != nil {
		t.Fatal(err)
	}
	count := func(event string) int {
		h := NewHandler(Deps{Secure: true, Sites: sites.New(sites.Deps{DB: db}), Sessions: sessions.New(sessions.Deps{DB: db})})
		r := httptest.NewRequest("POST", "https://consent.test/__merqa/consent-count?market=de&event="+event, nil)
		r.Header.Set("Origin", "https://consent.test")
		w := httptest.NewRecorder()
		h.consentCount(w, r)
		return w.Code
	}
	ch := make(chan int, 2)
	go func() { ch <- count("shown") }()
	go func() { ch <- count("accepted") }()
	a, b := <-ch, <-ch
	if !(a == 204 && b == 429 || a == 429 && b == 204) {
		t.Fatalf("last slot: got %d, %d; want 204 and 429", a, b)
	}
	var total int
	if err := db.QueryRow(ctx, "SELECT sum(shown+accepted+rejected) FROM consent_daily").Scan(&total); err != nil || total != 1 {
		t.Fatal(total, err)
	}
	if _, err := db.Exec(ctx, "UPDATE consent_minute_budget SET window_start=date_trunc('minute',clock_timestamp())-interval '1 minute'"); err != nil {
		t.Fatal(err)
	}
	if got := count("rejected"); got != 204 {
		t.Fatalf("fresh minute: %d", got)
	}
}
