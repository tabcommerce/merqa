package sessions

import (
	"fmt"
	"net/http"
	"net/url"
	"testing"
	"time"

	"tabcommerce.io/platform/pgtest"
	"tabcommerce.io/storefront/internal/persistence/postgres/sqlc"
)

func TestCheckoutVisit(t *testing.T) {
	now := time.Now()
	visit := func(ms int64, nonce, extra string) *http.Request {
		r := &http.Request{Header: http.Header{}}
		body := fmt.Sprintf(`{"v":1,"cur":{"s":%d,"n":"%s","d":{"p":"/products/mug?token=private","r":"google.com"}%s}}`, ms, nonce, extra)
		r.AddCookie(&http.Cookie{Name: "merqa_attribution", Value: url.PathEscape(body)})
		return r
	}
	const nonce = "0f8fad5b-d9cb-469f-a165-70867728950e"
	ms := now.Add(-time.Minute).UnixMilli()
	r := visit(ms, nonce, "")
	got, ok := CheckoutVisit(r, iphone, "GB", now)
	if !ok || len(got.SessionHash) != 32 || got.Device != "mobile" || got.Country != "GB" || got.Landing != "/products/mug" || got.Channel != "organic_search" {
		t.Fatalf("checkout: %+v", got)
	}
	if _, ok := CheckoutVisit(r, "Googlebot", "GB", now); ok {
		t.Fatal("bot")
	}
	r.AddCookie(r.Cookies()[0])
	for _, bad := range []*http.Request{r, visit(ms, "bad", ""), visit(ms, nonce, `,"extra":true`), visit(ms+120000, nonce, ""), visit(ms-30*86400000, nonce, "")} {
		if _, ok := CheckoutVisit(bad, iphone, "GB", now); ok {
			t.Fatal("accepted invalid session")
		}
	}
}

func TestCountPlacedSessionOnlyOnce(t *testing.T) {
	db := pgtest.Pool(t)
	pgtest.Store(t, db)
	ctx := t.Context()
	q := sqlc.New(db)
	order := func(state, method string, hash byte) int64 {
		var id int64
		if err := db.QueryRow(ctx, `INSERT INTO commerce.orders(order_state,payment_method) VALUES($1,$2) RETURNING id`, state, method).Scan(&id); err != nil {
			t.Fatal(err)
		}
		key := make([]byte, 32)
		key[0] = hash
		if err := q.SaveCheckoutVisit(ctx, sqlc.SaveCheckoutVisitParams{OrderID: id, SessionHash: key, StartedAt: time.Now().Add(-time.Hour), Channel: "direct", Device: "mobile", Landing: "/"}); err != nil {
			t.Fatal(err)
		}
		return id
	}
	check := func(want int) {
		var n int
		if err := db.QueryRow(ctx, `SELECT coalesce(sum(converted_sessions),0) FROM commerce.analytics_session_buckets WHERE device='mobile'`).Scan(&n); err != nil || n != want {
			t.Fatalf("converted %d want %d: %v", n, want, err)
		}
	}
	id := order("pending", "stripe", 1)
	order("processing", "merqa_test", 2)
	order("failed", "stripe", 3)
	check(1)
	for _, state := range []string{"processing", "completed"} {
		if _, err := db.Exec(ctx, `UPDATE commerce.orders SET order_state=$1 WHERE id=$2`, state, id); err != nil {
			t.Fatal(err)
		}
		check(2)
	}
	order("on-hold", "bacs", 1)
	check(2)
	order("on-hold", "bacs", 4)
	check(3)
}
