package paymentledger

import (
	"crypto/ed25519"
	"encoding/base64"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/danielgtaylor/huma/v2"
	"github.com/danielgtaylor/huma/v2/adapters/humachi"
	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"tabcommerce.io/api/internal/http/identity"
	"tabcommerce.io/api/internal/modules/accounts"
	ledger "tabcommerce.io/api/internal/modules/paymentledger"
	"tabcommerce.io/platform/pgtest"
)

func TestAdminRefundAuthority(t *testing.T) {
	db := pgtest.Pool(t)
	ctx := t.Context()
	store := pgtest.Store(t, db)
	receipt, actor, command := uuid.New(), uuid.New(), uuid.New()
	_, err := db.Exec(ctx, `INSERT INTO commerce.payment_captures(id,source,checkout_id,quote_revision,attempt_id,provider,mode,merchant,connection_generation,payment_reference,currency,captured_minor,woo_order_id,original_lines) VALUES($1,'original','checkout',1,1,'stripe','test',$2,1,'pi_a','USD',1088,57,'{"42":{"quantity":2,"net":1000,"taxes":{"7":88}}}')`, receipt, "acct_"+store.String())
	if err != nil {
		t.Fatal(err)
	}
	// Refund authority belongs to the receipt, not the subscription: a downgraded store keeps it.
	if _, err := db.Exec(ctx, `INSERT INTO store_exit(requested_at) VALUES(to_timestamp(0.000002))`); err != nil {
		t.Fatal(err)
	}
	public, key, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	peer := http.NewServeMux()
	peer.Handle("POST /internal/admin/refund", RefundIntent(db, public))
	peer.Handle("POST "+ledger.AdminResolutionPath, ResolutionIntent(db, public))
	p := httptest.NewServer(peer)
	defer p.Close()
	client, err := ledger.NewAdminClient(strings.TrimPrefix(p.URL, "http://"), base64.StdEncoding.EncodeToString(key.Seed()))
	if err != nil {
		t.Fatal(err)
	}
	router := chi.NewRouter()
	RegisterAdmin(humachi.New(router, huma.DefaultConfig("test", "1")), client)
	path := "/api/v1/payment-receipts/" + receipt.String() + "/refunds"
	body := fmt.Sprintf(`{"command_id":%q,"kind":"external","external_reference":"bank-1","currency":"USD","lines":{"42":{"quantity":1,"net":500,"taxes":{"7":44}}}}`, command)
	request := func(access accounts.Access, raw string, want int) {
		t.Helper()
		req := httptest.NewRequest("POST", path, strings.NewReader(raw))
		req.Header.Set("Content-Type", "application/json")
		if access.UserID != uuid.Nil {
			req = req.WithContext(identity.WithAccess(req.Context(), access))
		}
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)
		if w.Code != want {
			t.Fatalf("status %d, want %d: %s", w.Code, want, w.Body.String())
		}
		if w.Code == 200 && !strings.Contains(w.Body.String(), `"state":"confirmed"`) {
			t.Fatalf("missing external receipt state: %s", w.Body.String())
		}
	}
	request(accounts.Access{}, body, 401)
	access := accounts.Access{StoreID: store, UserID: actor, Role: "staff", Permissions: []string{"orders.write"}}
	request(access, body, 403)
	access.Permissions = append(access.Permissions, "orders.refund")
	access.StoreID = uuid.New()
	request(access, body, 409)
	access.StoreID = store
	request(access, strings.Replace(body, `"bank-1"`, `""`, 1), 422)
	for range 2 {
		request(access, body, 200)
	}
	request(access, strings.Replace(body, `"bank-1"`, `"bank-2"`, 1), 409)
	var bound uuid.UUID
	var amount int64
	var kind string
	if err := db.QueryRow(ctx, `SELECT actor_id,amount_minor,kind FROM commerce.payment_refunds WHERE command_id=$1`, command).Scan(&bound, &amount, &kind); err != nil || bound != actor || amount != 544 || kind != "external" {
		t.Fatalf("wrong accounting: %v %d %s", err, amount, kind)
	}
	body = fmt.Sprintf(`{"command_id":%q,"expected_version":8,"expected_woo_version":3,"expected_holds":["manual_review"],"reason":"Reviewed original receipt"}`, uuid.New())
	for _, op := range []string{"approve-discrepancy", "replenish"} {
		path = "/api/v1/payment-receipts/" + receipt.String() + "/" + op
		request(accounts.Access{}, body, 401)
		access.Permissions = []string{"orders.read"}
		request(access, body, 403)
		access.Permissions = []string{"orders.write"}
		// A signed command cannot turn this already refunded, pre-journal receipt into a review.
		request(access, body, 409)
	}

}
