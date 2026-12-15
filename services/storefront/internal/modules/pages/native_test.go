package pages

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"testing"

	"github.com/google/uuid"

	"tabcommerce.io/domain/storefront/data"
	"tabcommerce.io/platform/pgtest"
	"tabcommerce.io/platform/sealedbox"
	"tabcommerce.io/starter"
	customeraccount "tabcommerce.io/storefront/internal/modules/account"
	"tabcommerce.io/storefront/internal/modules/commerceread"
	"tabcommerce.io/storefront/internal/modules/markets"
	"tabcommerce.io/storefront/internal/storeapi"
	"tabcommerce.io/storefront/internal/testutil/nativefixture"
	"tabcommerce.io/themeproto"
	"tabcommerce.io/themeproto/client"
	"tabcommerce.io/themeproto/rendertest"
)

// shopPages renders the starter theme for a store kept in PostgreSQL alone: no
// other service answers a page.
type shopPages struct {
	nativefixture.Store
	svc   *Service
	ctx   context.Context
	theme themeproto.Reader
	// pay is what the order-pay hook answers; asked records what it was asked.
	pay   *storeapi.OrderPay
	asked []string
}

func newShopPages(t *testing.T) *shopPages {
	t.Helper()
	db := pgtest.Pool(t)
	files, err := starter.Files()
	if err != nil {
		t.Fatal(err)
	}
	key, err := sealedbox.GenerateKey()
	if err != nil {
		t.Fatal(err)
	}
	s := &shopPages{Store: nativefixture.New(t, db), theme: themeproto.OverlayReader{Base: themeproto.NoopReader{}, Files: files}}
	s.Markets(nativefixture.USMarket)
	s.svc = New(Deps{
		CatalogReader: commerceread.Reader{DB: db}, Consumer: &customeraccount.Native{DB: db, Key: key},
		Logger: slog.New(slog.NewTextHandler(io.Discard, nil)),
		Markets: func(context.Context, uuid.UUID) (*data.MarketDirectory, error) {
			return markets.BuildDirectory([]byte(nativefixture.USMarket))
		},
		CheckoutForm: func(_ context.Context, _ uuid.UUID, sel markets.Selection) (*storeapi.CheckoutForm, error) {
			form := &storeapi.CheckoutForm{Countries: []storeapi.Country{{Code: "US", Name: "United States"}}, ShippingCountries: []string{"US"}, PaymentMethods: []storeapi.PaymentMethod{{ID: "cod", Title: sel.Market.ID}}}
			return form, nil
		},
		OrderPay: func(_ context.Context, _ uuid.UUID, _ markets.Selection, session, key, email string) (*storeapi.OrderPay, error) {
			s.asked = []string{session, key, email}
			if s.pay == nil {
				return nil, &storeapi.Error{Status: http.StatusNotFound, Code: "no_order", Message: "Order not found."}
			}
			return s.pay, nil
		},
	})
	return s
}

func (s *shopPages) page(t *testing.T, address string, edit ...func(*Request)) Result {
	t.Helper()
	u, err := url.Parse(address)
	if err != nil {
		t.Fatal(err)
	}
	req := Request{StoreID: s.ID, Origin: "https://shop.test", Path: u.Path, Query: u.Query(), Theme: s.theme}
	for _, e := range edit {
		e(&req)
	}
	if s.ctx == nil {
		s.ctx = client.WithExecutor(t.Context(), rendertest.New(t).Run)
	}
	res, err := s.svc.Page(s.ctx, req)
	if err != nil {
		t.Fatalf("%s: %v", address, err)
	}
	return res
}

func TestPagesRenderTheStoresOwnCatalog(t *testing.T) {
	s := newShopPages(t)
	s.Product("Linen Tee", "linen-tee", "10")
	shirt := s.Variable("Oxford Shirt", "oxford-shirt", "Size", "Small", "Large")
	s.Variant(shirt, "Small", "30", "publish")
	s.Variant(shirt, "Large", "31", "private")

	product := s.page(t, "/products/linen-tee")
	if product.Status != http.StatusOK || !strings.Contains(string(product.HTML), "Linen Tee") || !strings.Contains(string(product.HTML), "10.00") {
		t.Fatalf("product page: status %d", product.Status)
	}
	if product.Dynamic {
		t.Fatal("an anonymous catalog product should be eligible for shared caching")
	}
	if french := s.page(t, "/fr/products/linen-tee"); french.Status != http.StatusOK || !strings.Contains(string(french.HTML), "5,00") && !strings.Contains(string(french.HTML), "5.00") {
		t.Fatalf("market page: status %d", french.Status)
	}
	// A private variant is not part of the product a shopper sees.
	variable := string(s.page(t, "/products/oxford-shirt").HTML)
	if !strings.Contains(variable, "Small") || strings.Contains(variable, "Large") || strings.Contains(variable, "31.00") {
		t.Fatal("the product page shows a private variant")
	}
	if missing := s.page(t, "/products/nothing-here"); missing.Status != http.StatusNotFound {
		t.Fatalf("unknown product: status %d", missing.Status)
	}
	s.Exec(`UPDATE commerce.products SET status = 'draft' WHERE slug = 'linen-tee'`)
	if gone := s.page(t, "/products/linen-tee"); gone.Status != http.StatusNotFound {
		t.Fatalf("a draft product is still served: status %d", gone.Status)
	}
	if home := s.page(t, "/"); home.Status != http.StatusOK || strings.Contains(string(home.HTML), "Linen Tee") {
		t.Fatalf("home page: status %d", home.Status)
	}
}

func TestPrivatePagesAskTheStoresOwnModules(t *testing.T) {
	s := newShopPages(t)
	tee := s.Product("Linen Tee", "linen-tee", "10")

	checkout := s.page(t, "/checkout")
	if checkout.Status != http.StatusOK || checkout.Checkout == nil || checkout.Checkout.Form == nil || len(checkout.Checkout.Form.PaymentMethods) != 1 || checkout.Checkout.Form.PaymentMethods[0].Title != "us" {
		t.Fatalf("checkout: %+v", checkout)
	}

	// A wrong key is the theme's 404; nothing about an order is shown.
	missing := s.page(t, "/checkouts/pay?key=order_nope", func(r *Request) { r.AccountSession = "pg1.session" })
	if missing.Status != http.StatusNotFound || !missing.Private || s.asked[0] != "pg1.session" || s.asked[1] != "order_nope" {
		t.Fatalf("pay page of an unknown order: status %d, asked %v", missing.Status, s.asked)
	}
	s.pay = &storeapi.OrderPay{State: "pay", Order: &storeapi.ReceivedOrder{ID: "7", Number: "7"}, PaymentMethods: []storeapi.PaymentMethod{{ID: "bacs"}}}
	pay := s.page(t, "/checkouts/pay?key=order_abc")
	if pay.Status != http.StatusOK || pay.Checkout == nil || pay.Checkout.Pay == nil || pay.Checkout.Pay.Order.ID != "" || pay.Checkout.Pay.Order.Number != "7" ||
		len(pay.Checkout.Form.PaymentMethods) != 1 || pay.Checkout.Form.PaymentMethods[0].ID != "bacs" {
		t.Fatalf("pay page: %+v", pay)
	}
	s.pay = &storeapi.OrderPay{State: "paid"}
	if paid := s.page(t, "/checkouts/pay?key=order_abc"); paid.Status != http.StatusSeeOther || paid.Redirect != "/checkouts/thank-you?key=order_abc" {
		t.Fatalf("paid order: %+v", paid)
	}
	s.pay = &storeapi.OrderPay{State: "login_required"}
	if other := s.page(t, "/checkouts/pay?key=order_abc"); other.Status != http.StatusSeeOther || !strings.HasPrefix(other.Redirect, "/account/login?return_to=") {
		t.Fatalf("another customer's order: %+v", other)
	}

	// The order-received page is a shell: the order arrives through the receipt API.
	if received := s.page(t, "/checkouts/thank-you?key=order_abc"); received.Status != http.StatusOK || received.Checkout == nil || !received.Checkout.ReceiptKey {
		t.Fatalf("order received: %+v", received)
	}

	// It says the order's status with the theme's account words in the page's language.
	if received := s.page(t, "/fr/checkouts/thank-you?key=order_abc"); received.Checkout == nil || received.Checkout.Strings["receipt_status_processing"] != "En cours de traitement" {
		t.Fatalf("French order received: %+v", received.Checkout)
	}

	// A guest's wishlist lists what the browser names and the store still sells.
	wishlist := s.page(t, "/account/wishlist?products="+strconv.FormatInt(tee, 10)+",999999")
	if wishlist.Status != http.StatusOK || !wishlist.Private || !strings.Contains(string(wishlist.HTML), "Linen Tee") {
		t.Fatalf("guest wishlist: status %d", wishlist.Status)
	}
	// An ended customer session is dropped and the page is the guest's.
	ended := s.page(t, "/account/wishlist", func(r *Request) { r.AccountSession = "pg1.ended" })
	if ended.Status != http.StatusOK || ended.Session == nil || !ended.Session.End {
		t.Fatalf("wishlist with an ended session: %+v", ended.Session)
	}
	if out := s.page(t, "/account/logout", func(r *Request) { r.AccountSession = "pg1.ended" }); out.Status != http.StatusSeeOther || out.Redirect != "/" || out.Session == nil || !out.Session.End {
		t.Fatalf("logout: %+v", out)
	}
	if account := s.page(t, "/account/orders"); account.Status != http.StatusOK || (account.Account == nil && len(account.HTML) == 0) {
		t.Fatalf("account page: %+v", account)
	}
}

func TestProductPageWithApprovedReviewMedia(t *testing.T) {
	s := newShopPages(t)
	product := s.Product("Mug", "mug", "10")
	review := s.ID64(`INSERT INTO commerce.review_records(source_id,product_id,status,author,body,rating)
		VALUES($1,$2,'approved','Ada','Public words',5) RETURNING id`, s.ID, product)
	var ids []int64
	for _, mime := range []string{"image/png", "video/mp4"} {
		ids = append(ids, s.ID64(`INSERT INTO commerce.review_media_uploads(source_id,review_id,id,request_id,content_type,body_bytes,source_sha256,reserved_at,expires_at,state,actual_bytes,actual_sha256,approved_version)
			VALUES($1,$2,gen_random_uuid(),gen_random_uuid(),$3,6,$4,now(),now()+interval '5 minutes','ready',6,$4,1) RETURNING media_id`, s.ID, review, mime, make([]byte, 32)))
	}
	for _, host := range []string{"", "ugc.example"} {
		s.svc.deps.CatalogReader = commerceread.Reader{DB: s.DB, UGCHost: host}
		result := s.page(t, "/products/mug")
		html := string(result.HTML)
		if result.Status != http.StatusOK || !strings.Contains(html, "Public words") {
			t.Fatalf("host %q status %d, missing public review", host, result.Status)
		}
		for _, id := range ids {
			path := "/reviews/" + s.ID.String() + "/" + strconv.FormatInt(id, 10)
			if host == "" && strings.Contains(html, path) || host != "" && !strings.Contains(html, "https://"+host+path) {
				t.Errorf("host %q unexpected review media URL for %s", host, path)
			}
		}
	}
}

func TestProtectedWithdrawalUsesOnlyStockTemplate(t *testing.T) {
	s := newShopPages(t)
	ctx := client.WithExecutor(t.Context(), rendertest.New(t).Run)
	reader := themeproto.OverlayReader{Base: s.theme, Files: map[string][]byte{
		"layout/theme.liquid":         []byte("merchant-only layout"),
		"templates/withdrawal.liquid": []byte("merchant-only template"),
	}}
	res, err := s.svc.PublicWithdrawalPage(ctx, Request{StoreID: s.ID, Origin: "https://shop.test", Path: "/fr/withdrawal", Theme: reader})
	html := string(res.HTML)
	if err != nil || res.Status != 200 || !strings.Contains(html, "<!doctype html>") || strings.Contains(html, "merchant-only") {
		t.Fatalf("protected withdrawal: status %d, error %v, output %.180s", res.Status, err, html)
	}
}

func TestEditorSectionKeepsStaticAndMissingIDs(t *testing.T) {
	s := newShopPages(t)
	ctx := client.WithExecutor(t.Context(), rendertest.New(t).Run)
	reader := themeproto.OverlayReader{Base: s.theme, Files: map[string][]byte{
		"sections/saved-static.liquid": []byte(`Standalone{% schema %}{"name":"Static"}{% endschema %}`),
	}}
	for id, want := range map[string]int{"hero": 200, "saved-static": 200, "not-present": 404} {
		res, err := s.svc.Section(ctx, Request{StoreID: s.ID, Origin: "https://shop.test", Path: "/", Theme: reader, Fresh: true}, id)
		if err != nil || res.Status != want || want == 200 && len(res.HTML) == 0 {
			t.Errorf("%s: status %d, error %v", id, res.Status, err)
		}
	}
}
