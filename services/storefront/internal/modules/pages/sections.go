package pages

import (
	"context"
	"fmt"
	"net/http"

	"tabcommerce.io/domain/storefront"
	"tabcommerce.io/platform/renderworker"
	"tabcommerce.io/themeproto/client"
)

// Sections renders some sections of the page at req.Path — the Section
// Rendering API (packages/contracts/section-rendering.md). It walks the same
// market, redirect and route guards as Page, so a section request redirects
// where the page does and never renders a page Page would not serve publicly;
// the result carries the page's cache tags and dynamic flag.
func (s *Service) Sections(ctx context.Context, req Request, ids []string) (Result, error) {
	ctx = client.WithTenant(ctx, req.StoreID.String())
	loc, redirect, err := s.locate(ctx, req)
	if err != nil {
		return Result{}, err
	}
	req.Theme = loc.marketTheme(ctx, req.Theme)
	if redirect != "" {
		return Result{Status: http.StatusMovedPermanently, Redirect: redirect, Dynamic: loc.dynamic}, nil
	}
	if loc.ok && storefront.PrivateSectionKind(loc.route.Kind) {
		return Result{Status: http.StatusNotFound, Dynamic: true}, nil
	}
	if req.Post {
		return Result{Status: http.StatusMethodNotAllowed}, nil
	}
	if err := s.selectBuyerCatalog(ctx, &req); err != nil {
		return Result{}, err
	}
	data, template, err := s.resolve(ctx, req, loc)
	if err != nil {
		return Result{}, err
	}
	if data.Route.Redirect != "" {
		target, ok := redirectTarget(data.Route.Redirect, req.Path, req.Query)
		if !ok {
			return Result{}, ErrUpstream
		}
		return req.protectCatalog(Result{Status: http.StatusMovedPermanently, Redirect: target, Dynamic: true}), nil
	}
	r, globals, tags := s.render(ctx, req, loc, data, template)
	r.AppExtensions = s.appExtensions(ctx, renderworker.Runtime().AppExtensionsVersion, req, loc.route, template)
	if template == "404" || template == "cart" {
		return req.protectCatalog(Result{Status: http.StatusNotFound, Dynamic: true, Tags: storeTags(req.StoreID, tags)}), nil
	}
	dynamic, cacheTags := pageCache(loc.route, req, data.Live, tags, http.StatusOK)
	parts, err := client.RenderSections(sharedWorker(ctx, req, loc), req.Theme, template, ids, globals, r)
	if err != nil && r.AppExtensions != nil && ctx.Err() == nil {
		r.AppExtensions = nil
		dynamic = true
		parts, err = client.RenderSections(sharedWorker(ctx, req, loc), req.Theme, template, ids, globals, r)
	}
	if err != nil {
		return Result{}, fmt.Errorf("render sections of %s: %w", template, err)
	}
	return req.protectCatalog(Result{Status: http.StatusOK, Sections: parts, PriceValidUntil: data.PriceValidUntil, Dynamic: dynamic || r.AppExtensions != nil, Tags: cacheTags}), nil
}
