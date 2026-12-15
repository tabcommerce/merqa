package sessions

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"tabcommerce.io/platform/pgtest"
)

func TestFunnelIdentityAndWire(t *testing.T) {
	s := uuid.New()
	b := beacon(s, "")
	data := FunnelInput{Name: "ViewContent", IDs: []string{"51"}}
	now := time.Now()
	x, ok := funnelEvent(b, data, self+"/product/shirt/?email=shopper@example.test#private", "fb.1.1790000000000.12", "", now)
	if !ok {
		t.Fatal("dropped")
	}
	y, _ := funnelEvent(b, data, self+"/product/shirt/", "fb.1.1790000000000.12", "", now)
	raw, err := json.Marshal(x)
	if err != nil || strings.Contains(string(raw), "shopper") || strings.Contains(string(raw), "private") || x.Source != self+"/product/shirt/" || x.Time != now.Unix() || x.Action != "website" || len(x.User) != 3 || x.User["client_ip_address"] != b.ClientIP || x.User["client_user_agent"] != b.UserAgent || x.Custom.Type != "product" {
		t.Fatal(string(raw), err)
	}
	for _, source := range []string{"https://other.test/product/shirt/", self + "/checkout/order-received/12/", self + "/account/", self + "/product/../private"} {
		if _, ok := funnelEvent(b, data, source, "fb.1.1790000000000.12", "", now); ok {
			t.Fatal(source)
		}
	}
	if x.ID != y.ID || x.Custom.IDs[0] != "51" {
		t.Fatal(x)
	}
}
func TestFunnelPressureAndWithdrawal(t *testing.T) {
	db := pgtest.IsolatedPool(t)
	ctx := context.Background()
	store := pgtest.Store(t, db)
	if _, err := db.Exec(ctx, "INSERT INTO meta_conversion_settings(pixel_id,sealed_token,enabled,state) VALUES('42','x',true,'active')"); err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{
		"SELECT meta_funnel_enqueue(i::text,'a',1,'{}') FROM generate_series(1,2048)i",
		"SELECT meta_funnel_enqueue('cart','b',3,'{}')", "SELECT meta_funnel_enqueue('checkout','c',4,'{}')", "SELECT meta_funnel_enqueue('low','b',1,'{}')",
	} {
		if _, err := db.Exec(ctx, q); err != nil {
			t.Fatal(err)
		}
	}
	var n, p int
	if err := db.QueryRow(ctx, "SELECT count(*),count(*) FILTER(WHERE priority>1) FROM meta_funnel_events").Scan(&n, &p); err != nil || n != 2048 || p != 2 {
		t.Fatal(n, p, err)
	}
	// With no page views left, a checkout displaces a product view first, then a cart addition.
	for _, rank := range []int{2, 3} {
		if _, err := db.Exec(ctx, "UPDATE meta_funnel_events SET priority=$1 WHERE priority<$1", rank); err != nil {
			t.Fatal(err)
		}
		var accepted bool
		if err := db.QueryRow(ctx, "SELECT meta_funnel_enqueue($1,'c',4,'{}')", fmt.Sprintf("checkout-%d", rank)).Scan(&accepted); err != nil || !accepted {
			t.Fatal(rank, accepted, err)
		}
		if err := db.QueryRow(ctx, "SELECT meta_funnel_enqueue('page-late','d',1,'{}')").Scan(&accepted); err != nil || accepted {
			t.Fatal(rank, accepted, err)
		}
	}

	c := New(Deps{DB: db})
	if err := c.WithdrawFunnel(ctx, store, "a"); err != nil {
		t.Fatal(err)
	}
	if err := db.QueryRow(ctx, "SELECT count(*) FROM meta_funnel_events WHERE visitor='a'").Scan(&n); err != nil || n != 0 {
		t.Fatal(n, err)
	}
}
