// Package seo builds the files crawlers read: robots.txt, the sitemap index
// and per-market language sitemaps (contract storefront-seo.md).
package seo

import (
	"bytes"
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/hashicorp/golang-lru/v2/expirable"
	"golang.org/x/sync/errgroup"
	"golang.org/x/sync/singleflight"

	"tabcommerce.io/domain/storefront/data"
	"tabcommerce.io/storefront/internal/modules/markets"
	"tabcommerce.io/storefront/internal/storeapi"
)

var (
	// ErrNotFound: no such sitemap page.
	ErrNotFound = errors.New("seo: not found")
	// ErrUpstream: the catalog could not be read.
	ErrUpstream = errors.New("seo: store catalog unavailable")
)

// Kinds in index order.
var kinds = []string{"pages", "products", "collections", "articles", "objects"}

const (
	sitemapNS = "http://www.sitemaps.org/schemas/sitemap/0.9"
	// Concurrent summary calls for the index, one per market language.
	indexConcurrency = 4
)

type Deps struct {
	// CatalogSitemap answers a market language's summary (kind "") or one page of a kind.
	CatalogSitemap func(context.Context, uuid.UUID, markets.Selection, string, int) (*storeapi.SitemapSummary, []storeapi.SitemapEntry, error)
	Markets        func(ctx context.Context, storeID uuid.UUID) (*data.MarketDirectory, error)
	// Generation is the store's cache generation. Nil, or a store without
	// one, fetches summaries on every request.
	Generation func(ctx context.Context, storeID uuid.UUID) (int64, error)
}

type summarySet struct {
	sels      []markets.Selection
	summaries []*storeapi.SitemapSummary
}

type Service struct {
	deps Deps
	// cached holds each store's summaries for a minute per generation, so
	// robots.txt and the index ask every market language once (SF1-12).
	cached  *expirable.LRU[string, summarySet]
	fetches singleflight.Group
}

func New(deps Deps) *Service {
	return &Service{deps: deps, cached: expirable.NewLRU[string, summarySet](2000, nil, time.Minute)}
}

// File is a sitemap page of one market language.
type File struct {
	Kind      string
	Page      int
	Selection markets.Selection
}

var sitemapName = regexp.MustCompile(`^/sitemap_(pages|products|collections|articles|objects)_([1-9][0-9]{0,6})\.xml$`)

// IsSitemapPage reports whether a path ends in a generated sitemap page name.
func IsSitemapPage(path string) bool {
	return sitemapName.MatchString("/" + path[strings.LastIndex(path, "/")+1:])
}

// Locate reports whether path (with its market prefix) names a sitemap page.
// Anything else is an ordinary page.
func (s *Service) Locate(ctx context.Context, storeID uuid.UUID, path string) (File, bool, error) {
	if !strings.HasSuffix(path, ".xml") {
		return File{}, false, nil
	}
	dir, err := s.directory(ctx, storeID)
	if err != nil {
		return File{}, false, err
	}
	sel, rest, _ := markets.Resolve(dir, path)
	m := sitemapName.FindStringSubmatch(rest)
	if m == nil {
		return File{}, false, nil
	}
	page, _ := strconv.Atoi(m[2])
	return File{Kind: m[1], Page: page, Selection: sel}, true, nil
}

// Robots is robots.txt: each market language's own cart, checkout and
// account pages and search are disallowed. Hosts that must not be indexed
// (protected stores, aliases and previews) disallow everything.
func (s *Service) Robots(ctx context.Context, storeID uuid.UUID, origin string, indexable bool) ([]byte, error) {
	if !indexable {
		return []byte("User-agent: *\nDisallow: /\n"), nil
	}
	dir, err := s.directory(ctx, storeID)
	if err != nil {
		return nil, err
	}
	sels := selections(dir)
	on := servedOn(sels, hostname(origin))
	var b strings.Builder
	b.WriteString("User-agent: *\n")
	for _, sel := range sels {
		if !on(sel) {
			continue
		}
		for _, p := range []string{"/cart", "/checkout", "/checkouts/", "/account", "/search"} {
			fmt.Fprintf(&b, "Disallow: %s%s\n", sel.Prefix, p)
		}
	}
	fmt.Fprintf(&b, "Disallow: /__merqa/\n\nSitemap: %s/sitemap.xml\n", origin)
	return []byte(b.String()), nil
}

// Index is the sitemap index of every market language's non-empty kinds.
func (s *Service) Index(ctx context.Context, storeID uuid.UUID, origin string) ([]byte, error) {
	sels, summaries, err := s.summaries(ctx, storeID)
	if err != nil {
		return nil, err
	}
	on := servedOn(sels, hostname(origin))
	var b bytes.Buffer
	b.WriteString(xml.Header)
	fmt.Fprintf(&b, "<sitemapindex xmlns=%q>\n", sitemapNS)
	for i, sel := range sels {
		if !on(sel) {
			continue
		}
		size := max(1, summaries[i].PageSize)
		for _, kind := range kinds {
			pages := (summaries[i].Counts[kind] + size - 1) / size
			for n := 1; n <= pages; n++ {
				b.WriteString("<sitemap><loc>")
				xmlText(&b, fmt.Sprintf("%s%s/sitemap_%s_%d.xml", marketOrigin(origin, sel), sel.Prefix, kind, n))
				b.WriteString("</loc></sitemap>\n")
			}
		}
	}
	b.WriteString("</sitemapindex>\n")
	return b.Bytes(), nil
}

// summaries asks every market language for its sitemap summary, once per
// store and generation within a minute.
func (s *Service) summaries(ctx context.Context, storeID uuid.UUID) ([]markets.Selection, []*storeapi.SitemapSummary, error) {
	generation := int64(0)
	if s.deps.Generation != nil {
		generation, _ = s.deps.Generation(ctx, storeID)
	}
	if generation <= 0 {
		return s.fetchSummaries(ctx, storeID)
	}
	key := fmt.Sprintf("%s/%d", storeID, generation)
	if set, ok := s.cached.Get(key); ok {
		return set.sels, set.summaries, nil
	}
	ch := s.fetches.DoChan(key, func() (any, error) {
		flightCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 15*time.Second)
		defer cancel()
		sels, summaries, err := s.fetchSummaries(flightCtx, storeID)
		if err != nil {
			return nil, err
		}
		set := summarySet{sels: sels, summaries: summaries}
		s.cached.Add(key, set)
		return set, nil
	})
	select {
	case <-ctx.Done():
		return nil, nil, ctx.Err()
	case res := <-ch:
		if res.Err != nil {
			return nil, nil, res.Err
		}
		set := res.Val.(summarySet)
		return set.sels, set.summaries, nil
	}
}

func (s *Service) fetchSummaries(ctx context.Context, storeID uuid.UUID) ([]markets.Selection, []*storeapi.SitemapSummary, error) {
	dir, err := s.directory(ctx, storeID)
	if err != nil {
		return nil, nil, err
	}
	sels := selections(dir)
	summaries := make([]*storeapi.SitemapSummary, len(sels))
	g, gctx := errgroup.WithContext(ctx)
	g.SetLimit(indexConcurrency)
	for i, sel := range sels {
		g.Go(func() error {
			summary, _, err := s.deps.CatalogSitemap(gctx, storeID, sel, "", 0)
			if err != nil {
				return classify(err)
			}
			summaries[i] = summary
			return nil
		})
	}
	return sels, summaries, g.Wait()
}

// Sitemap is one sitemap page. A page of a market language that lives on
// another host is not found here.
func (s *Service) Sitemap(ctx context.Context, storeID uuid.UUID, origin string, f File) ([]byte, error) {
	dir, err := s.directory(ctx, storeID)
	if err != nil {
		return nil, err
	}
	if !servedOn(selections(dir), hostname(origin))(f.Selection) {
		return nil, fmt.Errorf("%w: %s%s is listed on another host", ErrNotFound, f.Selection.Market.ID, f.Selection.Prefix)
	}
	_, entries, err := s.deps.CatalogSitemap(ctx, storeID, f.Selection, f.Kind, f.Page)
	if errors.Is(err, ErrNotFound) {
		return nil, err
	}
	if err != nil {
		return nil, classify(err)
	}
	var b bytes.Buffer
	b.WriteString(xml.Header)
	fmt.Fprintf(&b, "<urlset xmlns=%q>\n", sitemapNS)
	for _, e := range entries {
		b.WriteString("<url><loc>")
		xmlText(&b, absolute(marketOrigin(origin, f.Selection), e.URL))
		b.WriteString("</loc>")
		if e.UpdatedAt != nil && *e.UpdatedAt != "" {
			b.WriteString("<lastmod>")
			xmlText(&b, *e.UpdatedAt)
			b.WriteString("</lastmod>")
		}
		b.WriteString("</url>\n")
	}
	b.WriteString("</urlset>\n")
	return b.Bytes(), nil
}

// absolute makes a site path absolute on the storefront's origin.
func absolute(origin, u string) string {
	if strings.HasPrefix(u, "/") && !strings.HasPrefix(u, "//") {
		return origin + u
	}
	return u
}

func xmlText(b *bytes.Buffer, s string) {
	_ = xml.EscapeText(b, []byte(s))
}

// selections lists every market language; a store without markets has one.
func selections(dir *data.MarketDirectory) []markets.Selection {
	var out []markets.Selection
	for _, m := range dir.Markets {
		for _, p := range m.Paths {
			out = append(out, markets.Selection{Market: m, Locale: p.Locale, Prefix: p.Prefix})
		}
	}
	if len(out) == 0 {
		out = append(out, markets.Selection{})
	}
	return out
}

func (s *Service) directory(ctx context.Context, storeID uuid.UUID) (*data.MarketDirectory, error) {
	if s.deps.Markets == nil {
		return &data.MarketDirectory{}, nil
	}
	dir, err := s.deps.Markets(ctx, storeID)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrUpstream, err)
	}
	return dir, nil
}

// classify: a missing page is not found; anything else is the catalog failing.
func classify(err error) error {
	var rejected *storeapi.Error
	if errors.As(err, &rejected) && rejected.Status == 404 {
		return fmt.Errorf("%w: %v", ErrNotFound, err)
	}
	return fmt.Errorf("%w: %w", ErrUpstream, err)
}

// servedOn reports which market languages live on host, so each host lists
// and disallows only its own (contract "Hosts"). A market on a verified
// domain lives there. The others live with the primary market: on its domain
// when it has one, else on every host that is no market's domain (the
// store's primary domain; other hosts redirect to it before reaching here).
func servedOn(sels []markets.Selection, host string) func(markets.Selection) bool {
	main := true
	for _, sel := range sels {
		if sel.Market.Primary && sel.Market.Domain != "" {
			main = sel.Market.Domain == host
			break
		}
		if sel.Market.Domain == host {
			main = false
		}
	}
	return func(sel markets.Selection) bool {
		if sel.Market.Domain != "" {
			return sel.Market.Domain == host
		}
		return main
	}
}

// hostname is the host of a request origin, without a port.
func hostname(origin string) string {
	u, err := url.Parse(origin)
	if err != nil {
		return ""
	}
	return u.Hostname()
}

func marketOrigin(origin string, sel markets.Selection) string {
	if sel.Market.Domain != "" {
		return "https://" + sel.Market.Domain
	}
	return origin
}
