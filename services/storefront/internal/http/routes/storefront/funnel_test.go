package storefront

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"tabcommerce.io/platform/pgtest"
	"tabcommerce.io/storefront/internal/modules/sessions"
	"tabcommerce.io/storefront/internal/modules/sites"
)

func TestFunnelConsentMatrix(t *testing.T) {
	db := pgtest.IsolatedPool(t)
	ctx := context.Background()
	id := pgtest.Store(t, db)
	for _, q := range []string{
		"UPDATE stores SET edge_paused=false WHERE singleton",
		"INSERT INTO domains(host,kind) VALUES('shop.test','custom')",
		`INSERT INTO store_markets(markets) VALUES('[{"id":"de","name":"Deutschland","primary":true,"countries":["DE"],"currency":"EUR","languages":["de_DE"]},{"id":"us","name":"United States","countries":["US"],"currency":"USD","languages":["en_US"]}]') ON CONFLICT (singleton) DO UPDATE SET markets=excluded.markets`,
		"INSERT INTO meta_conversion_settings(pixel_id,sealed_token,enabled,state) VALUES('45','x',true,'active')",
	} {
		if _, err := db.Exec(ctx, q); err != nil {
			t.Fatal(err)
		}
	}
	h := NewHandler(Deps{Secure: true, Sites: sites.New(sites.Deps{DB: db}), Sessions: sessions.New(sessions.Deps{DB: db})})
	choice := func(bits string) string {
		return fmt.Sprintf("__Host-merqa_consent=v1.%s.%s.%d", id, bits, time.Now().Unix())
	}
	for _, c := range []struct {
		market, path, choice, gpc string
		want                      int
	}{{"de", "/", choice("01"), "", 4}, {"us", "/us/", choice("01"), "", 4}, {"de", "/", "", "", 0}, {"us", "/us/", "", "", 4}, {"us", "/us/", "", "1", 0}, {"us", "/us/", choice("11"), "1", 4}, {"us", "/us/", "merqa_tracking=denied", "", 0}, {"us", "/us/", "merqa_tracking=granted", "", 4}, {"de", "/", "merqa_tracking=granted", "", 0}, {"de", "/", choice("11"), "1", 0}, {"de", "/", choice("10"), "", 0}, {"us", "/us/", choice("00"), "", 0}, {"us", "/", "merqa_tracking=granted", "", 0}} {
		var ticket *http.Cookie
		post := func(path, body string, bootstrap bool) {
			method := "POST"
			if bootstrap {
				method = "GET"
			}
			r := httptest.NewRequest(method, "https://shop.test"+path, strings.NewReader(body))
			r.Header.Set("Origin", "https://shop.test")
			r.Header.Set("Referer", "https://shop.test"+c.path+"product/test/?key=secret")
			r.Header.Set("Cookie", c.choice+"; _fbp=fb.1.1790000000000.12")
			r.Header.Set("User-Agent", "Mozilla/5.0 Firefox/113")
			r.Header.Set("Sec-GPC", c.gpc)
			r.Header.Set("Sec-Fetch-Site", "same-origin")
			r.Header.Set("Sec-Fetch-Dest", "script")
			w := httptest.NewRecorder()
			if bootstrap {
				h.funnelBootstrap(w, r)
			} else {
				h.visit(w, r)
			}
			for _, cookie := range w.Result().Cookies() {
				if cookie.Name == funnelWithdrawal {
					ticket = cookie
				}
			}
		}
		// Replaying the page/bootstrap, checkout and the original add operation keeps one of each.
		for range 2 {
			post("/__merqa/consent.js?view=1&item=51&market="+c.market, "", true)
			for _, name := range []string{"AddToCart", "InitiateCheckout"} {
				post("/__merqa/v?funnel=1&market="+c.market, `{"name":"`+name+`","ids":["51"],"action":"a8ce891e-5469-4634-afc6-000000000001"}`, false)
			}
		}
		var n int
		if err := db.QueryRow(ctx, "SELECT count(*) FROM meta_funnel_events").Scan(&n); err != nil || n != c.want {
			t.Fatalf("%+v => %d, %v", c, n, err)
		}
		if ticket != nil {
			r := httptest.NewRequest("POST", "https://shop.test/__merqa/consent-withdraw", nil)
			r.Header.Set("Origin", "https://shop.test")
			r.AddCookie(ticket)
			w := httptest.NewRecorder()
			h.withdrawRecovery(w, r)
			if err := db.QueryRow(ctx, "SELECT count(*) FROM meta_funnel_events").Scan(&n); err != nil || n != 0 || w.Code != 204 {
				t.Fatalf("withdraw %d %v %d", n, err, w.Code)
			}
		}
	}
}
