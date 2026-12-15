package bootstrap

import (
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"tabcommerce.io/platform/pgtest"
	"tabcommerce.io/platform/sealedbox"
	"tabcommerce.io/storefront/internal/modules/challenge"
	"tabcommerce.io/storefront/internal/svc"
)

func TestStorefrontRouterIssuesChallengeForCurrentHost(t *testing.T) {
	t.Setenv("EDGE_ORIGIN_SECRET", "")
	ctx := t.Context()
	db := pgtest.PristinePool(t)
	pgtest.Store(t, db)
	if _, err := db.Exec(ctx, `INSERT INTO domains (host,kind,is_primary) VALUES ('proof.shop.test','platform',true)`); err != nil {
		t.Fatal(err)
	}
	key, err := sealedbox.GenerateKey()
	if err != nil {
		t.Fatal(err)
	}
	sc := &svc.ServiceContext{Config: svc.Config{Environment: "development"}, DB: db, SealingKey: key, Now: time.Now, Logger: slog.New(slog.NewTextHandler(io.Discard, nil))}
	router := NewRouter(sc, NewModules(sc))
	w := httptest.NewRecorder()
	r := httptest.NewRequest(http.MethodPost, "http://proof.shop.test/__merqa/challenge/account_code", nil)
	r.Header.Set("Origin", "http://proof.shop.test")
	router.ServeHTTP(w, r)
	var proof challenge.Challenge
	if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &proof) != nil || proof.Token == "" {
		t.Fatalf("issue status=%d body=%s", w.Code, w.Body.String())
	}
	w = httptest.NewRecorder()
	r = httptest.NewRequest(http.MethodPost, "http://proof.shop.test/api/storefront/v1/account/code", nil)
	r.Header.Set("Origin", "http://proof.shop.test")
	router.ServeHTTP(w, r)
	if w.Code != http.StatusForbidden {
		t.Fatalf("missing proof reached the account handler, status=%d", w.Code)
	}
	w = httptest.NewRecorder()
	r = httptest.NewRequest(http.MethodPost, "http://proof.shop.test/api/storefront/v1/account/code", nil)
	r.Header.Set("Origin", "http://proof.shop.test")
	r.Header.Set("X-Merqa-PoW-Proof", "invalid:1")
	router.ServeHTTP(w, r)
	if w.Code != http.StatusForbidden {
		t.Fatalf("invalid proof reached the account handler, status=%d", w.Code)
	}
}
