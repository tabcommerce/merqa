package pages

import (
	"context"
	"strconv"
	"strings"

	"tabcommerce.io/domain/storefront/data"
)

// wishlistLimit: a wishlist holds at most 50 products, what a theme's {% for %} renders.
const wishlistLimit = 50

type wishlistPage struct {
	ids      []int64
	signedIn bool
}

// wishlist serves a guest's /account/wishlist (customer-account-pages.md
// "Wishlist"): the products the theme script sends from the browser in
// ?products=, read with the page's data so an unpublished one drops out at once.
func (s *Service) wishlist(ctx context.Context, req Request, loc located, change *SessionChange) (Result, error) {
	list := wishlistPage{ids: guestWishlistIDs(req.Query.Get("products"))}
	for _, id := range list.ids {
		loc.refs = append(loc.refs, data.Ref{Kind: "product", ID: strconv.FormatInt(id, 10)})
	}
	result, err := s.renderAccount(ctx, req, loc, accountPage{template: "customers/wishlist", wishlist: &list}, nil)
	result.Session = change
	return result, err
}

// guestWishlistIDs reads ?products=: comma-separated product ids, newest
// first. Anything that is not an id is skipped; repeats and ids past the
// limit are dropped.
func guestWishlistIDs(raw string) []int64 {
	ids := []int64{}
	seen := map[int64]bool{}
	for _, part := range strings.SplitN(raw, ",", 4*wishlistLimit) {
		id, err := strconv.ParseInt(part, 10, 64)
		if err != nil || id < 1 || seen[id] || part != strconv.FormatInt(id, 10) {
			continue
		}
		seen[id] = true
		if ids = append(ids, id); len(ids) == wishlistLimit {
			break
		}
	}
	return ids
}

// wishlistDrop is the theme's `wishlist`: the listed products that are still
// published, in wishlist order.
func wishlistDrop(page *data.PageData, list wishlistPage) map[string]interface{} {
	byID := map[string]data.Product{}
	for _, p := range page.Resources.Products {
		byID[p.ID] = p
	}
	products, ids := []interface{}{}, []interface{}{}
	for _, id := range list.ids {
		if p, ok := byID[strconv.FormatInt(id, 10)]; ok {
			products = append(products, productDrop(p, ""))
			ids = append(ids, id)
		}
	}
	return map[string]interface{}{"products": products, "product_ids": ids, "count": len(products), "signed_in": list.signedIn}
}
