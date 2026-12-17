package imports

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"regexp"
	"strings"
	"time"

	"github.com/google/uuid"
	"tabcommerce.io/api/internal/modules/audit"
	"tabcommerce.io/api/internal/persistence/postgres/sqlc"
)

const SourceShopify = "shopify"

var shopOrigin = regexp.MustCompile(`^https://[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?\.myshopify\.com$`)

func validShopURL(base string) bool { return shopOrigin.MatchString(base) }

func shopResources() []JobResource {
	var resources []JobResource
	for _, name := range []string{"terms", "products", "variations", "customers", "orders", "content", "menus", "redirection"} {
		resources = append(resources, JobResource{Resource: name, State: ResourcePending, Breakdown: map[string]int64{}, Samples: []PreviewSample{}})
	}
	return resources
}

// ConnectShopify verifies the destination and scopes before replacing the sealed key.
// A rejected connection or a competing revision leaves the old pairing intact.
func (s *Service) ConnectShopify(ctx context.Context, actor audit.Actor, id uuid.UUID, revision int64, rawURL, clientID, clientSecret string) (Session, error) {
	row, session, err := s.usable(ctx, actor.StoreID, id, revision)
	if err != nil {
		return Session{}, err
	}
	if j := session.Job; j != nil && (j.State == JobRunning || j.State == "queued") {
		return Session{}, ErrJobState
	}
	base := strings.TrimSuffix(strings.ToLower(strings.TrimSpace(rawURL)), "/")
	if !validShopURL(base) {
		return Session{}, sourceFailure(SourceURLInvalid)
	}
	reader, err := s.grantShopify(ctx, &row, shopCredentials{Base: base, ClientID: clientID, ClientSecret: clientSecret})
	if err != nil {
		return Session{}, err
	}
	if err := s.verifyShop(ctx, reader); err != nil {
		return Session{}, err
	}
	row.SourcePlugin = SourceShopify
	if session.SourceURL != base || session.SourceKind != SourceShopify {
		session.SourceID = uuid.New()
	}
	session.State, session.SourceURL, session.Job = SessionConnected, base, nil
	return s.saveSession(ctx, actor, row, session, "import_session.source_connected")
}

var ErrCurrencyMismatch = errors.New("Shopify and Merqa store currencies differ")

// Prices have no currency field in the native catalog. Check both at pairing
// and again before queuing a write, since either store can change after preview.
func (s *Service) verifyShop(ctx context.Context, reader sourceReader) error {
	var result struct {
		Shop                   struct{ MyshopifyDomain, CurrencyCode string }
		CurrentAppInstallation struct{ AccessScopes []struct{ Handle string } }
	}
	if err := reader.shopQuery(ctx, "query MerqaShop { shop { myshopifyDomain currencyCode } currentAppInstallation { accessScopes { handle } } }", nil, &result); err != nil {
		return err
	}
	if "https://"+result.Shop.MyshopifyDomain != reader.base {
		return sourceFailure(SourcePairingRejected)
	}
	var scopes []string
	for _, scope := range result.CurrentAppInstallation.AccessScopes {
		scopes = append(scopes, scope.Handle)
	}
	if !readOnlyScopes(scopes) {
		return sourceFailure(SourcePairingRejected)
	}
	if result.Shop.CurrencyCode == "" {
		return sourceFailure(SourceInvalid)
	}
	facts, err := sqlc.New(s.db).NativeShopFacts(ctx)
	if err != nil {
		return err
	}
	if facts.Currency != result.Shop.CurrencyCode {
		return ErrCurrencyMismatch
	}
	return nil
}

var errShopThrottled = errors.New("Shopify read throttled")

// Large catalogs can exhaust the GraphQL cost bucket. Back off outside the
// transaction, then stop on the last committed cursor if still throttled.
func (m sourceReader) shopQuery(ctx context.Context, query string, variables map[string]any, out any) error {
	for attempt := 0; ; attempt++ {
		err := m.shopRequest(ctx, query, variables, out)
		if !errors.Is(err, errShopThrottled) {
			return err
		}
		if attempt == 3 {
			return sourceFailure(SourceUnavailable)
		}
		select {
		case <-ctx.Done():
			return sourceFailure(SourceTimeout)
		case <-time.After(time.Second << attempt):
		}
	}
}

// Only fixed queries go to the verified shop. Even a redirect to another Shopify
// origin must not receive the custom access-token header.
func (m sourceReader) shopRequest(ctx context.Context, query string, variables map[string]any, out any) error {
	if !validShopURL(m.base) {
		return sourceFailure(SourceURLInvalid)
	}
	body, err := json.Marshal(map[string]any{"query": query, "variables": variables})
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, m.base+"/admin/api/2026-04/graphql.json", bytes.NewReader(body))
	if err != nil {
		return sourceFailure(SourceURLInvalid)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Shopify-Access-Token", m.shopToken)
	client := *m.http
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	res, err := client.Do(req)
	if err != nil {
		return sourceFailure(transportClass(err))
	}
	defer res.Body.Close()
	if res.StatusCode == http.StatusTooManyRequests {
		return errShopThrottled
	}
	if res.StatusCode != http.StatusOK {
		return sourceFailure(statusClass(res.StatusCode, nil))
	}
	raw, err := io.ReadAll(io.LimitReader(res.Body, sourcePageBytes+1))
	if err != nil {
		return sourceFailure(transportClass(err))
	}
	var envelope struct {
		Data   json.RawMessage
		Errors []struct{ Extensions struct{ Code string } }
	}
	if len(raw) > sourcePageBytes || json.Unmarshal(raw, &envelope) != nil {
		return sourceFailure(SourceInvalid)
	}
	for _, problem := range envelope.Errors {
		switch problem.Extensions.Code {
		case "ACCESS_DENIED":
			return sourceFailure(SourcePairingRejected)
		case "THROTTLED":
			return errShopThrottled
		case "INTERNAL_SERVER_ERROR":
			return sourceFailure(SourceUnavailable)
		default:
			return sourceFailure(SourceInvalid)
		}
	}
	if len(envelope.Data) == 0 || envelope.Data[0] != '{' || json.Unmarshal(envelope.Data, out) != nil {
		return sourceFailure(SourceInvalid)
	}
	return nil
}

type shopPageInfo struct {
	HasNextPage *bool
	EndCursor   string
}

type shopConnection[T any] struct {
	Nodes    []T
	PageInfo shopPageInfo
}

func (c shopConnection[T]) complete() bool {
	return c.Nodes != nil && c.PageInfo.HasNextPage != nil && !*c.PageInfo.HasNextPage
}

func (m sourceReader) shopPage(ctx context.Context, progress JobResource) (sourcePage, error) {
	stage := progress.Resource
	if stage == "content" {
		if prefix, cursor, ok := strings.Cut(progress.After, ":"); ok {
			if prefix != "content" && prefix != "blogs" && prefix != "articles" {
				return sourcePage{}, sourceFailure(SourceInvalid)
			}
			stage, progress.After = prefix, cursor
		}
	}
	spec, ok := shopQueries[stage]
	if !ok {
		return sourcePage{}, sourceFailure(SourceInvalid)
	}
	var after any
	if progress.After != "" {
		after = progress.After
	}
	var data struct {
		Shop  struct{ PrimaryDomain struct{ Host string } }
		Items shopConnection[json.RawMessage]
	}
	extra := ""
	if stage == "menus" {
		extra = "shop { primaryDomain { host } } "
	}
	query := "query MerqaPage($first: Int!, $after: String) { " + extra + "items: " + spec.root + "(first: $first, after: $after) { pageInfo { hasNextPage endCursor } nodes { id " + spec.fields + " } } }"
	err := m.shopQuery(ctx, query, map[string]any{"first": spec.limit, "after": after}, &data)
	if err != nil {
		return sourcePage{}, err
	}
	info := data.Items.PageInfo
	nodes := data.Items.Nodes
	if nodes == nil || len(nodes) > spec.limit || info.HasNextPage == nil {
		return sourcePage{}, sourceFailure(SourceInvalid)
	}
	page := sourcePage{Done: !*info.HasNextPage}
	if !page.Done {
		if len(nodes) == 0 || info.EndCursor == "" || info.EndCursor == progress.After || len(info.EndCursor) > 4096 {
			return sourcePage{}, sourceFailure(SourceInvalid)
		}
		page.After = info.EndCursor
	}
	if progress.Resource == "content" {
		if !page.Done {
			page.After = stage + ":" + page.After
		} else if stage != "articles" {
			page.Done = false
			page.After = "blogs:"
			if stage == "blogs" {
				page.After = "articles:"
			}
		}
	}
	for _, node := range nodes {
		if stage == "orders" {
			node, err = m.completeOrder(ctx, node)
			if err != nil {
				return sourcePage{}, err
			}
		}
		var item shopItem
		if stage == "menus" {
			item, err = shopMenu(node, data.Shop.PrimaryDomain.Host, strings.TrimPrefix(m.base, "https://"))
		} else {
			item, err = spec.convert(node)
		}
		if err != nil {
			return sourcePage{}, sourceFailure(SourceInvalid)
		}
		if item == nil {
			continue
		}
		raw, err := json.Marshal(item)
		if err != nil {
			return sourcePage{}, sourceFailure(SourceInvalid)
		}
		if _, ok := sourceID(raw); !ok {
			return sourcePage{}, sourceFailure(SourceInvalid)
		}
		page.Items = append(page.Items, raw)
	}
	return page, nil
}
