package cart

import (
	"context"
	"errors"
	"log/slog"
	"net/http"

	"github.com/danielgtaylor/huma/v2"

	platformhttp "tabcommerce.io/platform/http"
	"tabcommerce.io/storefront/internal/modules/cart"
	"tabcommerce.io/storefront/internal/modules/sites"
	"tabcommerce.io/storefront/internal/storeapi"
)

// The wishlist API (storefront-api "Wishlist"): the signed-in customer's
// list in their account. A guest's list is the theme script's, in the
// browser; the script merges it in after sign-in with an ordinary add.

type wishlistData struct {
	SignedIn   bool    `json:"signed_in"`
	ProductIDs []int64 `json:"product_ids"`
	Full       bool    `json:"full"`
}
type wishlistOutput struct {
	Body platformhttp.Envelope[wishlistData]
}
type wishlistAddInput struct {
	Body struct {
		ProductIDs []int64 `json:"product_ids" minItems:"1" maxItems:"50" doc:"Newest first"`
	}
}
type wishlistItemInput struct {
	ProductID int64 `path:"product_id" minimum:"1"`
}

func registerWishlist(api huma.API, svc *cart.Service, logger *slog.Logger) {
	op := func(id, method, path string) huma.Operation {
		return huma.Operation{OperationID: id, Method: method, Path: "/api/storefront/v1/" + path, MaxBodyBytes: 4096}
	}
	guest := func() *wishlistOutput {
		return &wishlistOutput{Body: platformhttp.Data(wishlistData{ProductIDs: []int64{}})}
	}
	signIn := func() error {
		return platformhttp.NewHumaError(http.StatusUnauthorized, "sign_in_required", "Sign in to keep your wishlist in your account.")
	}
	visit := func(ctx context.Context) (request, cart.Visit) {
		req := ctx.Value(requestKey{}).(request)
		return req, cart.Visit{Host: req.host, Customer: req.customer}
	}
	answer := func(ctx context.Context, req request, list *storeapi.Wishlist, err error) (*wishlistOutput, error) {
		switch {
		case err == nil:
			return &wishlistOutput{Body: platformhttp.Data(wishlistData{SignedIn: true, ProductIDs: list.ProductIDs, Full: list.Full})}, nil
		case errors.Is(err, cart.ErrSignedOut):
			// Signed out elsewhere: the customer cookie and the customer's cart cookie go.
			req.clear(true)
			return nil, signIn()
		case errors.Is(err, sites.ErrUnknownHost) || errors.Is(err, sites.ErrPreviewExpired):
			return nil, huma.Error404NotFound("Store not found")
		}
		var e *storeapi.Error
		if errors.As(err, &e) && e.Status == http.StatusBadRequest {
			return nil, platformhttp.NewHumaError(http.StatusBadRequest, "invalid_wishlist", e.Message)
		}
		logger.WarnContext(ctx, "wishlist unavailable")
		return nil, platformhttp.NewHumaError(http.StatusServiceUnavailable, "wishlist_unavailable", "Your wishlist is temporarily unavailable. Please try again.")
	}

	huma.Register(api, op("getWishlist", "GET", "wishlist"), func(ctx context.Context, _ *struct{}) (*wishlistOutput, error) {
		req, v := visit(ctx)
		if req.customer == "" {
			return guest(), nil
		}
		list, err := svc.Wishlist(ctx, v)
		if errors.Is(err, cart.ErrSignedOut) {
			req.clear(true)
			return guest(), nil
		}
		return answer(ctx, req, list, err)
	})
	huma.Register(api, op("addWishlistItems", "POST", "wishlist/items"), func(ctx context.Context, in *wishlistAddInput) (*wishlistOutput, error) {
		req, v := visit(ctx)
		if req.customer == "" {
			return nil, signIn()
		}
		for _, id := range in.Body.ProductIDs {
			if id < 1 {
				return nil, platformhttp.NewHumaError(http.StatusBadRequest, "invalid_wishlist", "Product ids are positive integers.")
			}
		}
		list, err := svc.SaveWishlist(ctx, v, in.Body.ProductIDs, nil)
		return answer(ctx, req, list, err)
	})
	huma.Register(api, op("removeWishlistItem", "DELETE", "wishlist/items/{product_id}"), func(ctx context.Context, in *wishlistItemInput) (*wishlistOutput, error) {
		req, v := visit(ctx)
		if req.customer == "" {
			return nil, signIn()
		}
		list, err := svc.SaveWishlist(ctx, v, nil, []int64{in.ProductID})
		return answer(ctx, req, list, err)
	})
}
