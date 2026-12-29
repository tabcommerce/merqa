package cart

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	cartmodule "tabcommerce.io/storefront/internal/modules/cart"
	"tabcommerce.io/storefront/internal/storeapi"
)

func TestCompanyCartUsesAccountCookie(t *testing.T) {
	const (
		cartPath   = "/api/storefront/v1/cart"
		changePath = "/api/storefront/v1/checkout/customer"
		choose     = `{"company_location_id":"91"}`
	)
	who := cartmodule.Customer{Email: "buyer@example.test"}
	a := newAPIWithCustomer(t, func(_ context.Context, _ uuid.UUID, session string) (cartmodule.Customer, error) {
		if session == "signed-in" {
			return who, nil
		}
		return cartmodule.Customer{}, nil
	})
	who.ID = a.Customer(who.Email)
	item := a.Product("Book", "book", "10")
	a.Exec(`INSERT INTO commerce.company_records(id,parent_id,name,purchasing) VALUES
        (90,NULL,'Business','{}'),
        (91,90,'Office',jsonb_build_object('buyers',jsonb_build_object($1::bigint::text,'ordering'),'flexible',true,'address','{"address_1":"Private street"}'::jsonb))`, who.ID)
	cookie, err := http.ParseSetCookie((Cookies{Secure: true}).CustomerCookie("signed-in", 0, false, time.Now()))
	if err != nil {
		t.Fatal(err)
	}
	b := browser{api: a, cookies: []*http.Cookie{cookie}}
	empty := b.cart(t, "GET", cartPath, "")
	if len(empty.Locations) != 1 || empty.LocationID != "" || b.cookie != nil {
		t.Fatal("the buyer should see locations before adding a product, without starting a cart")
	}
	b.refused(t, "PUT", changePath, `{"company_location_id":"91","billing_address":{"city":"Austin"}}`, 409, "cart_empty")
	b.refused(t, "PUT", changePath, `{"company_location_id":"92"}`, 409, "cart_changed")
	if got := b.do(t, "PUT", changePath, choose); got.Code != 200 || b.cookie == nil {
		t.Fatalf("could not start company shopping: %d %s", got.Code, got.Raw)
	}
	first := b.cart(t, "POST", cartPath+"/items", fmt.Sprintf(`{"id":%d,"quantity":1}`, item))
	if first.LocationID != "91" || len(first.Items) != 1 {
		t.Fatal("first product did not use the selected location")
	}
	b.cart(t, "DELETE", cartPath+"/items/"+first.Items[0].Key, "")
	if got := b.cart(t, "GET", cartPath, ""); got.LocationID != "91" || len(got.Items) != 0 {
		t.Fatal("removing the last product lost the company catalog")
	}
	if got := b.do(t, "PUT", changePath, `{"company_location_id":""}`); got.Code != 200 || b.cookie != nil {
		t.Fatal("personal shopping did not clear the empty company cart")
	}
	added := b.cart(t, "POST", cartPath+"/items", fmt.Sprintf(`{"id":%d,"quantity":1}`, item))
	if len(added.Locations) != 1 || added.Locations[0].ID != "91" || added.LocationID != "" {
		t.Fatalf("add did not use account cookie: %+v", added)
	}
	for _, id := range []string{"91", "", "91"} {
		got := b.do(t, "PUT", changePath, fmt.Sprintf(`{"company_location_id":%q}`, id))
		var out storeapi.Checkout
		if got.Code != http.StatusOK || json.Unmarshal(got.Data, &out) != nil || out.LocationID != id || out.Cart.LocationID != id || len(out.Cart.Locations) != 1 {
			t.Fatalf("choose %q: %d %s", id, got.Code, got.Raw)
		}
		if id != "" && out.ShippingAddress["address_1"] != "Private street" {
			t.Fatal("a flexible location did not start at its default destination")
		}
		read := b.do(t, "GET", cartPath, "")
		var cart storeapi.Cart
		if read.Code != http.StatusOK || json.Unmarshal(read.Data, &cart) != nil || cart.LocationID != id || len(cart.Locations) != 1 || strings.Contains(read.Raw, "Private street") || strings.Contains(read.Raw, `"revision"`) {
			t.Fatalf("cart after choosing %q: %d %s", id, read.Code, read.Raw)
		}
	}
	b.cookies = nil
	guest := b.do(t, "GET", cartPath, "")
	if guest.Code != http.StatusOK || strings.Contains(guest.Raw, "company_location") || strings.Contains(guest.Raw, "Office") {
		t.Fatalf("guest cart: %d %s", guest.Code, guest.Raw)
	}
	b.refused(t, "PUT", changePath, choose, http.StatusConflict, "cart_changed")
}
