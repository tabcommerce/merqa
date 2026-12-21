package imports

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"tabcommerce.io/platform/pgtest/roletest"
)

type shopTransport func(*http.Request) (*http.Response, error)

func (f shopTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func shopReply(body string) *http.Response {
	return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body))}
}

const shopURL = "https://sample.myshopify.com"
const shopToken = "test-read-only-token"
const shopClientID = "test-client-id"
const shopSecret = "test&secret+never-log"
const shopScopes = "read_products,read_inventory,read_orders,read_customers,read_content,read_online_store_navigation"

func TestShopifySession(t *testing.T) {
	m := newMigration(t, 0)
	ctx := t.Context()
	apiDB := roletest.Committed(t, m.db, "../../../../../db/roles/api.sql", "shopify_reader_")
	m.service.db = apiDB
	m.service.deps.DB = apiDB
	pages, grants := 0, 0
	currency := "CAD"
	m.service.deps.SourceHTTP.Transport = shopTransport(func(req *http.Request) (*http.Response, error) {
		if req.URL.Path == "/admin/oauth/access_token" {
			if req.URL.String() != shopURL+"/admin/oauth/access_token" || req.Method != "POST" || req.Header.Get("X-Shopify-Access-Token") != "" || req.ParseForm() != nil || len(req.PostForm) != 3 || req.PostForm.Get("client_id") != shopClientID || req.PostForm.Get("client_secret") != shopSecret || req.PostForm.Get("grant_type") != "client_credentials" {
				t.Fatal("invalid client credentials grant")
			}
			grants++
			return shopReply(`{"access_token":"` + shopToken + `","expires_in":86399,"scope":"` + shopScopes + `"}`), nil
		}
		var p struct {
			Query     string
			Variables struct{ After *string }
		}
		if req.URL.String() != shopURL+"/admin/api/2026-04/graphql.json" || req.Header.Get("X-Shopify-Access-Token") != shopToken || req.Method != "POST" || json.NewDecoder(req.Body).Decode(&p) != nil || !strings.HasPrefix(p.Query, "query ") {
			t.Fatal("unexpected outgoing request")
		}
		rows, info := "", `{"hasNextPage":false}`
		switch {
		case strings.Contains(p.Query, "currentAppInstallation"):
			return shopReply(`{"data":{"shop":{"myshopifyDomain":"sample.myshopify.com","currencyCode":"` + currency + `"},"currentAppInstallation":{"accessScopes":[{"handle":"read_products"},{"handle":"read_inventory"},{"handle":"read_customers"},{"handle":"read_orders"},{"handle":"read_content"},{"handle":"read_online_store_navigation"}]}}}`), nil
		case strings.Contains(p.Query, "items: collections("):
			rows = `{"id":"gid://shopify/Collection/9","title":"Wool","handle":"wool"}`
		case strings.Contains(p.Query, "items: products("):
			pages++
			if p.Variables.After == nil {
				rows = `{"id":"gid://shopify/Product/7","title":"Hat","handle":"hat","status":"ACTIVE","onlineStoreUrl":"https://example.org/products/hat","hasOnlyDefaultVariant":true,"variants":{"nodes":[{"price":"9.99","sku":"HAT","inventoryQuantity":4,"inventoryItem":{"tracked":true,"requiresShipping":true}}]},"collections":{"nodes":[{"id":"gid://shopify/Collection/9"}],"pageInfo":{"hasNextPage":false}},"media":{"nodes":[],"pageInfo":{"hasNextPage":false}}}`
				info = `{"hasNextPage":true,"endCursor":"opaque+/="}`
			} else if *p.Variables.After != "opaque+/=" {
				t.Fatal("cursor lost")
			} else {
				rows = `{"id":"gid://shopify/Product/8","title":"Coat","handle":"coat","status":"DRAFT","options":[{"name":"Size","optionValues":[{"name":"Small"},{"name":"Large"}]}],"collections":{"nodes":[],"pageInfo":{"hasNextPage":false}},"media":{"nodes":[],"pageInfo":{"hasNextPage":false}}}`
			}
		case strings.Contains(p.Query, "items: productVariants("):
			rows = `{"id":"gid://shopify/ProductVariant/12","product":{"id":"gid://shopify/Product/8"},"title":"Small","sku":"COAT-S","price":"42.00","selectedOptions":[{"name":"Size","value":"Small"}],"inventoryItem":{"tracked":false,"requiresShipping":true}}`
		case strings.Contains(p.Query, "items: customers("):
			rows = `{"id":"gid://shopify/Customer/3","firstName":"Sample","createdAt":"2020-01-01T00:00:00Z","defaultEmailAddress":{"emailAddress":"sample@example.test","marketingState":"SUBSCRIBED"}}`
		case strings.Contains(p.Query, "items: orders("):
			rows = `{"id":"gid://shopify/Order/1","customer":{"id":"gid://shopify/Customer/3"},"createdAt":"2024-01-01T00:00:00Z","name":"#1001","displayFinancialStatus":"PARTIALLY_REFUNDED","refunds":[{"totalRefundedSet":{"shopMoney":{"amount":"1.00"}},"createdAt":"2024-01-02T00:00:00Z"}],"displayFulfillmentStatus":"FULFILLED","totalPriceSet":{"shopMoney":{"amount":"9.99","currencyCode":"USD"}},"lineItems":{"nodes":[{"name":"Hat","quantity":1,"product":{"id":"gid://shopify/Product/7"},"originalTotalSet":{"shopMoney":{"amount":"9.99"}},"discountedTotalSet":{"shopMoney":{"amount":"9.99"}}}],"pageInfo":{"hasNextPage":true,"endCursor":"line2"}}}`
		case strings.Contains(p.Query, "query MerqaOrderLines"):
			if p.Variables.After == nil || *p.Variables.After != "line2" {
				t.Fatal("line cursor lost")
			}
			return shopReply(`{"data":{"order":{"lineItems":{"nodes":[{"name":"Free","quantity":1,"originalTotalSet":{"shopMoney":{"amount":"0"}},"discountedTotalSet":{"shopMoney":{"amount":"0"}}}],"pageInfo":{"hasNextPage":false}}}}}`), nil
		case strings.Contains(p.Query, "items: pages("):
			rows = `{"id":"gid://shopify/Page/5","handle":"about","title":"About","body":"Hello","isPublished":true}`
		case strings.Contains(p.Query, "items: blogs("):
			rows = `{"id":"gid://shopify/Blog/5","title":"Stories","handle":"stories"}`
		case strings.Contains(p.Query, "items: articles("):
			rows = `{"id":"gid://shopify/Article/5","title":"New","handle":"new","isPublished":true,"body":"News","blog":{"id":"gid://shopify/Blog/5","handle":"stories"}}`
		case strings.Contains(p.Query, "items: menus("):
			rows = `{"id":"gid://shopify/Menu/21","title":"Catalog","handle":"sample-links","items":[{"title":"Shop","url":"https://sample.myshopify.com/products/hat","items":[{"title":"Guide","url":"/pages/about","items":[]}]}]},{"id":"gid://shopify/Menu/22","title":"Invalid","handle":"invalid-links","items":[{"title":"Bad","url":"javascript:alert(1)","items":[]}]}`
		case strings.Contains(p.Query, "items: urlRedirects("):
			rows = `{"id":"gid://shopify/UrlRedirect/11","path":"/old-hat","target":"/products/hat"}`
		default:
			t.Fatal(p.Query)
		}
		return shopReply(`{"data":{"items":{"nodes":[` + rows + `],"pageInfo":` + info + `}}}`), nil
	})
	s := m.must(m.service.OpenSession(ctx, m.actor))
	if _, err := m.service.ConnectShopify(ctx, m.actor, s.ID, s.Revision, shopURL, shopClientID, shopSecret); !errors.Is(err, ErrCurrencyMismatch) {
		t.Fatal("accepted prices denominated in a different currency")
	}
	currency = "USD"
	s = m.must(m.service.ConnectShopify(ctx, m.actor, s.ID, s.Revision, shopURL, shopClientID, shopSecret))
	if s.SourceKind != "shopify" || s.AuthorizationURL != "" {
		t.Fatal(s)
	}
	if _, err := m.service.StartWrite(ctx, m.actor, s.ID, s.Revision); !errors.Is(err, ErrJobState) {
		t.Fatal("preview bypass")
	}
	for run := range 2 {
		if run == 1 {
			m.clock = m.clock.Add(24 * time.Hour)
		}
		s = m.preview(s)
		if s.Job.State != JobCompleted {
			t.Fatal(s.Job)
		}
		_, _, sealed, job, _ := m.row()
		if bytes.Contains(sealed, []byte(shopSecret)) || bytes.Contains(job, []byte(shopSecret)) || bytes.Contains(sealed, []byte(shopToken)) || bytes.Contains(job, []byte(shopToken)) || bytes.Contains(job, []byte("sample@example.test")) {
			t.Fatal("secret or PII persisted in preview")
		}
		currency = "CAD"
		if _, err := m.service.StartWrite(ctx, m.actor, s.ID, s.Revision); !errors.Is(err, ErrCurrencyMismatch) {
			t.Fatal("currency changed after preview")
		}
		currency = "USD"
		s = m.must(m.service.StartWrite(ctx, m.actor, s.ID, s.Revision))
		for i := 0; i < 30 && (s.Job.State == "queued" || s.Job.State == JobRunning); i++ {
			s = m.must(m.service.AdvanceJob(ctx, m.actor, s.ID, s.Job.ID, s.Revision))
		}
		if s.Job.State != JobCompleted || s.Job.Report.Amounts["USD"] != "9.99" || s.Job.Report.Counts["variations"] != 1 || s.Job.Report.Counts["collections"] != 1 || s.Job.Report.Counts["redirects"] != 1 || s.Job.Report.Counts["content"] != 3 || s.Job.Report.Counts["menus"] != 1 || s.Job.Report.Counts["menus_skipped"] != 1 {
			t.Fatal(s.Job, s.Job.Report)
		}
	}
	var ok bool
	if err := m.db.QueryRow(ctx, `SELECT EXISTS(SELECT FROM commerce.menus WHERE handle='sample-links' AND items->0->>'url'='/products/hat' AND items->1->>'parent_key'=items->0->>'key') AND EXISTS(SELECT FROM commerce.migrator_receipts WHERE source_kind='shopify' AND target_type='orders') AND (SELECT count(*) FROM commerce.orders WHERE source='shopify_import' AND number='#1001' AND customer_id IS NOT NULL AND total_amount=9.99 AND refunded_total=1)=1 AND (SELECT count(*) FROM commerce.order_refunds WHERE kind='shopify_import')=1 AND (SELECT count(*) FROM commerce.content_entries a JOIN commerce.content_entries b ON a.blog_id=b.id WHERE a.slug='new' AND b.slug='stories')=1 AND (SELECT sum(quantity) FROM commerce.stock_balances WHERE owner_id IN (SELECT id FROM commerce.products WHERE sku='HAT'))=4`).Scan(&ok); err != nil || !ok || pages != 8 {
		t.Fatal(ok, err, pages)
	}
	if grants != 3 {
		t.Fatalf("expected two connections and one renewal, got %d", grants)
	}
	if err := m.service.EndSession(ctx, m.actor, s.ID); err != nil {
		t.Fatal(err)
	}
	if _, _, _, _, found := m.row(); found {
		t.Fatal("pairing survived")
	}
}

func TestShopifyRejectedSourcePreservesPairing(t *testing.T) {
	m := newMigration(t, 0)
	ctx := t.Context()
	s := m.must(m.service.OpenSession(ctx, m.actor))
	calls := 0
	m.service.deps.SourceHTTP = &http.Client{Transport: shopTransport(func(req *http.Request) (*http.Response, error) {
		calls++
		if req.URL.Host != "sample.myshopify.com" {
			t.Fatal("sent token outside original shop")
		}
		if calls == 1 {
			return &http.Response{StatusCode: 302, Header: http.Header{"Location": []string{"https://other.myshopify.com/"}}, Body: http.NoBody}, nil
		}
		if calls == 2 {
			return shopReply(`{"access_token":"test","expires_in":86399,"scope":"` + shopScopes + `,write_products"}`), nil
		}
		return shopReply(`{"access_token":"test","expires_in":86399,"scope":"read_orders"}`), nil
	})}
	for _, base := range []string{"http://sample.myshopify.com", "https://sample.myshopify.com/evil", "https://sample.myshopify.com@example.org", "https://sample.myshopify.com:443", "https://127.0.0.1", "https://sample.myshopify.com?query"} {
		if _, err := m.service.ConnectShopify(ctx, m.actor, s.ID, s.Revision, base, shopClientID, shopSecret); sourceClass(err) != SourceURLInvalid {
			t.Fatal(base, err)
		}
	}
	for _, class := range []string{SourceRedirected, SourcePairingRejected, SourcePairingRejected} {
		if _, err := m.service.ConnectShopify(ctx, m.actor, s.ID, s.Revision, shopURL, shopClientID, shopSecret); sourceClass(err) != class {
			t.Fatal(err)
		}
	}
	saved := m.must(m.service.CurrentSession(ctx, m.actor.StoreID))
	if saved.Revision != s.Revision || saved.AuthorizationURL != s.AuthorizationURL || calls != 3 {
		t.Fatal("pairing changed")
	}
}

func TestShopifyRejectsPartialResults(t *testing.T) {
	for _, body := range []string{
		`{"data":{"items":{"nodes":[],"pageInfo":{"hasNextPage":false}}},"errors":[{"message":"secret"}]}`,
		`{"data":{"items":{"nodes":[{"id":"gid://shopify/Page/1"}],"pageInfo":{"hasNextPage":true,"endCursor":"previous"}}}}`,
		`{"data":{"items":{"nodes":[],"pageInfo":{}}}}`,
	} {
		client := &http.Client{Transport: shopTransport(func(*http.Request) (*http.Response, error) { return shopReply(body), nil })}
		reader := sourceReader{base: shopURL, http: client, shopToken: shopToken}
		if _, err := reader.shopPage(t.Context(), JobResource{Resource: "content", After: "previous"}); sourceClass(err) != SourceInvalid {
			t.Fatal(err)
		}
	}
}

func TestShopifyMediaIsSeparateFromShopCredentials(t *testing.T) {
	var keys []string
	svc := New(Deps{ImportMedia: func(ctx context.Context, store uuid.UUID, src, key string) (int64, error) {
		keys = append(keys, key)
		return 32, nil
	}})
	for _, src := range []string{"https://cdn.shopify.com/s/files/hat.png", "https://cdn.shopify.com/s/files/hat.png", "https://cdn.shopify.com.example.org/hat.png"} {
		raw, _ := json.Marshal(shopItem{"images": []string{src}})
		page := sourcePage{Items: []json.RawMessage{raw}}
		err := svc.shopImages(t.Context(), uuid.Nil, shopURL, page)
		if strings.Contains(src, "example.org") {
			if sourceClass(err) != SourceInvalid {
				t.Fatal(err)
			}
		} else if err != nil || !bytes.Contains(page.Items[0], []byte(`"image_ids":[32]`)) {
			t.Fatal(err)
		}
	}
	if len(keys) != 2 || keys[0] != keys[1] {
		t.Fatal("unexpected image download or unstable key")
	}
}

func TestShopifyThrottleDoesNotCommitPartialPage(t *testing.T) {
	calls := 0
	reader := sourceReader{base: shopURL, shopToken: shopToken, http: &http.Client{Transport: shopTransport(func(*http.Request) (*http.Response, error) {
		calls++
		if calls == 1 {
			return shopReply(`{"errors":[{"extensions":{"code":"THROTTLED"}}]}`), nil
		}
		return shopReply(`{"data":{"items":{"nodes":[],"pageInfo":{"hasNextPage":false}}}}`), nil
	})}}
	page, err := reader.shopPage(t.Context(), JobResource{Resource: "orders"})
	if err != nil || !page.Done || calls != 2 {
		t.Fatal(page, err, calls)
	}
}

func TestShopifyNavigationUsesLocalPaths(t *testing.T) {
	item, err := shopMenu(json.RawMessage(`{"id":"gid://shopify/Menu/7","title":"Help","handle":"help","items":[{"title":"Shipping","url":"https://shop.example/pages/shipping?from=nav","items":[]}]}`), "shop.example", "sample.myshopify.com")
	data, _ := json.Marshal(item)
	if err != nil || !bytes.Contains(data, []byte(`"url":"/pages/shipping?from=nav"`)) {
		t.Fatal(string(data), err)
	}
}
