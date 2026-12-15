package publicapi_test

import (
	"context"
	"encoding/json"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"tabcommerce.io/api/internal/http/routes/publicapi"
	"tabcommerce.io/api/internal/modules/integrations"
)

func TestRestrictedMarketsOperationNeedsItsGrant(t *testing.T) {
	var asked []uuid.UUID
	reader := func(_ context.Context, store uuid.UUID) ([]publicapi.Market, error) {
		asked = append(asked, store)
		return []publicapi.Market{
			{ID: "primary", Name: "Japan", Currency: "JPY", Languages: []string{"ja"}, Primary: true},
			{ID: "us", Name: "United States", Currency: "USD", Languages: []string{"en_US", "es_ES"}},
		}, nil
	}
	h := newPublicHarness(t, reader)

	// An owner's credential, with every scope an owner can choose, does not reach it.
	made, e := h.tokens.Create(context.Background(), h.user, h.store, integrations.CreateRequest{ID: uuid.New(), Name: "Every owner scope", Scopes: integrations.Scopes, ExpiresAt: time.Now().Add(48 * time.Hour)})
	if e != nil {
		t.Fatal(e)
	}
	owner := made.Token
	if w := h.call("GET", "/markets", "", owner); w.Code != 403 || errorCode(w) != "forbidden" {
		t.Errorf("owner credential: %d %s", w.Code, w.Body.String())
	}
	// Nor does an installation that was not granted the scope.
	plain := h.token("discounts.read", "discounts.write")
	if w := h.call("GET", "/markets", "", plain); w.Code != 403 || errorCode(w) != "forbidden" {
		t.Errorf("installation without the grant: %d %s", w.Code, w.Body.String())
	}
	if w := h.call("GET", "/markets", "", ""); w.Code != 401 {
		t.Errorf("no credential: %d", w.Code)
	}
	if len(asked) != 0 {
		t.Fatalf("markets were read for a refused request: %v", asked)
	}

	granted, id := h.credential("discounts.read", "markets.read")
	w := h.call("GET", "/markets", "", granted)
	if w.Code != 200 || len(asked) != 1 || asked[0] != h.store {
		t.Fatalf("granted installation: %d %s (asked %v)", w.Code, w.Body.String(), asked)
	}
	var body struct {
		Data []map[string]any `json:"data"`
	}
	if e := json.Unmarshal(w.Body.Bytes(), &body); e != nil || len(body.Data) != 2 {
		t.Fatalf("markets: %s %v", w.Body.String(), e)
	}
	keys := make([]string, 0, 5)
	for k := range body.Data[1] {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	if strings.Join(keys, ",") != "currency,id,languages,name,primary" {
		t.Errorf("market fields: %v", keys)
	}
	if m := body.Data[1]; m["id"] != "us" || m["currency"] != "USD" || m["primary"] != false || body.Data[0]["primary"] != true {
		t.Errorf("market values: %+v", body.Data)
	}
	// The grant gives nothing beyond its scopes.
	if w := h.call("GET", "/products", "", granted); w.Code != 403 {
		t.Errorf("an installation reached a scope it was not granted: %d", w.Code)
	}

	// The use is on record like any other request, under the app's name.
	var receipts int
	if e := h.db.QueryRow(context.Background(), `SELECT count(*) FROM integration_requests r JOIN integration_tokens t ON t.id=r.token_id WHERE t.id=$1 AND r.operation='integrationListMarkets' AND r.status=200`, id).Scan(&receipts); e != nil || receipts != 1 {
		t.Errorf("request receipts of the restricted use: %d %v", receipts, e)
	}

	// An edition without Markets has the operation and nothing behind it.
	oss := newPublicHarness(t, nil)
	token := oss.token("markets.read")
	if w := oss.call("GET", "/markets", "", token); w.Code != 404 || errorCode(w) != "markets_unavailable" {
		t.Errorf("without Markets: %d %s", w.Code, w.Body.String())
	}
}
