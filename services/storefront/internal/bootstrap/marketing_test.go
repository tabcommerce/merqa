package bootstrap

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"tabcommerce.io/domain/platformevents"
	"tabcommerce.io/platform/pgtest"
	"tabcommerce.io/platform/sealedbox"
	"tabcommerce.io/storefront/internal/svc"
)

// A confirmed guest may have neither a customer session nor a cart. Exercise the
// same subscription, consent bootstrap and observation routes used by their browser.
func TestConfirmedGuestMarketingOnStorefront(t *testing.T) {
	// Consumer interests hold store-specific callbacks installed at server startup.
	previous := platformevents.Consumers
	platformevents.Consumers = []platformevents.Consumer{platformevents.Notifications, platformevents.MarketDirectory}
	t.Cleanup(func() { platformevents.Consumers = previous })
	db := pgtest.Pool(t)
	store, _ := seedStore(t, db, "mail.test", "Marketing")
	seedMarkets(t, db, store, `[{"id":"de","name":"Deutschland","primary":true,"countries":["DE"],"currency":"EUR","languages":["de_DE"]}]`)
	if _, err := db.Exec(t.Context(), `INSERT INTO klaviyo_settings(sealed_api_key,sealing_key_id,enabled,verified_at) VALUES('fixture','test',true,now())`); err != nil {
		t.Fatal(err)
	}
	key, err := sealedbox.GenerateKey()
	if err != nil {
		t.Fatal(err)
	}
	var confirmation, leave string
	var delivered int
	sc := &svc.ServiceContext{Config: svc.Config{Environment: "development", Secure: true}, DB: db, Now: time.Now, SealingKey: key, Logger: slog.Default(), Marketing: svc.Marketing{
		ConfirmationSender: func(_ context.Context, id uuid.UUID, to, origin, c, l string) error {
			if id != store || to != "guest@example.test" || origin != "https://mail.test" {
				return fmt.Errorf("incorrect confirmation destination")
			}
			confirmation, leave = c, l
			return nil
		},
		CustomerHook: func(_ context.Context, _ pgx.Tx, id uuid.UUID, raw []byte) error {
			var event struct {
				Type      string
				Evaluated bool `json:"klaviyo_evaluated"`
			}
			if err := json.Unmarshal(raw, &event); err != nil {
				return err
			}
			if id != store || event.Type != "product.viewed" || !event.Evaluated {
				return fmt.Errorf("unexpected visitor event")
			}
			delivered++
			return nil
		},
	}}
	router := NewRouter(sc, NewModules(sc))
	const host = "https://mail.test"
	var proof string
	call := func(method, path, body, cookies string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, host+path, strings.NewReader(body))
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("Origin", host)
		r.Header.Set("Referer", host+"/products/chair")
		r.Header.Set("Cookie", cookies)
		if path == "/api/storefront/v1/forms/subscribe" {
			r.Header.Set("X-Merqa-PoW-Proof", proof)
		}
		w := httptest.NewRecorder()
		router.ServeHTTP(w, r)
		if w.Code < 200 || w.Code >= 300 {
			t.Fatalf("%s: HTTP %d %s", path, w.Code, w.Body.String())
		}
		return w
	}
	proof = solveProof(t, call("POST", "/__merqa/challenge/form", "", "").Body)
	call("POST", "/api/storefront/v1/forms/subscribe", `{"email":"guest@example.test","consent":true,"idempotency_key":"guest-subscribe-test"}`, "")
	if confirmation == "" || leave == "" {
		t.Fatal("missing confirmation")
	}
	confirm := call("POST", "/api/storefront/v1/forms/subscription", fmt.Sprintf(`{"action":"confirm","token":%q}`, confirmation), "")
	var cookie *http.Cookie
	for _, c := range confirm.Result().Cookies() {
		if c.Name == "__Host-merqa_subscriber" {
			cookie = c
		}
	}
	if cookie == nil || !cookie.HttpOnly || !cookie.Secure || cookie.Domain != "" {
		t.Fatal("missing host-only secure subscriber cookie")
	}
	guest := cookie.Name + "=" + cookie.Value
	grant := guest + fmt.Sprintf("; __Host-merqa_consent=v1.%s.01.%d", store, time.Now().Unix())
	if !strings.Contains(call("GET", "/__merqa/consent.js", "", guest).Body.String(), "window.__merqaEmailSession=true;") {
		t.Fatal("confirmed guest browser will not fetch the consented shopper status")
	}
	if got := call("GET", "/__merqa/consent.js?shopper=1", "", guest).Body.String(); got != "false" {
		t.Fatalf("unconsented shopper = %s", got)
	}
	if got := call("GET", "/__merqa/consent.js?shopper=1", "", grant).Body.String(); got != "true" {
		t.Fatalf("consented shopper = %s", got)
	}
	call("POST", "/__merqa/marketing?market=de", `{"topic":"product.viewed","product":19}`, grant)
	if delivered != 1 {
		t.Fatalf("visitor admissions = %d, want 1", delivered)
	}
	call("POST", "/api/storefront/v1/forms/subscription", fmt.Sprintf(`{"action":"unsubscribe","token":%q}`, leave), guest)
	if got := call("GET", "/__merqa/consent.js?shopper=1", "", grant).Body.String(); got != "false" {
		t.Fatalf("withdrawn shopper = %s", got)
	}
}
