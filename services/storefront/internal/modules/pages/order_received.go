package pages

import (
	"context"
	"fmt"
	"net/http"
	"net/url"

	"golang.org/x/sync/errgroup"

	"tabcommerce.io/domain/storefront/data"
	"tabcommerce.io/themeproto/client"
)

// Receipt shells never load customer or order data. The same-origin receipt API
// performs the order lookup once the buyer opens the page or verifies email.
func (s *Service) orderReceived(ctx context.Context, req Request, loc located) (Result, error) {
	if loc.route.Key == "" {
		return Result{Status: http.StatusNotFound, Private: true, Dynamic: true}, nil
	}

	const template = "thank-you"
	presentation := s.checkoutPresentation(ctx, req.Theme)
	takeover := presentation.Templates && hasTemplate(ctx, req.Theme, template)
	var group errgroup.Group
	var page *CheckoutPage
	var data *data.PageData
	group.Go(func() (err error) {
		page, err = s.checkoutShell(ctx, req, loc, presentation)
		return err
	})
	if takeover {
		group.Go(func() (err error) {
			data, err = s.fetch(ctx, req, loc.sel.Context(), "", Route{Kind: "index", Page: 1}, true, []string{template}, nil)
			return err
		})
	}
	if err := group.Wait(); err != nil {
		return Result{}, err
	}
	page.ReceiptKey = true
	page.Analytics = false
	if takeover {
		var err error
		renderer, globals, _ := s.render(ctx, req, loc, data, template)
		if req.HeaderContent != nil {
			renderer.Header = req.HeaderContent(template)
		}
		// No order id reaches the theme: its script sends the page's key to the key-only receipt API.
		if req.GoogleTagEnabled {
			renderer.Header += `<meta name="merqa-receipt" content="1"><script src="/__merqa/google-tag.js" defer></script>`
		}
		globals["receipt"] = map[string]any{"id": "", "market": page.Market, "locale": page.LocaleCode, "api_url": "/api/storefront/v1/orders/receipt"}
		page.Takeover, err = client.RenderPage(ctx, req.Theme, template, globals, renderer)
		if err != nil {
			return Result{}, fmt.Errorf("render thank-you: %w", err)
		}
	}
	return Result{Status: http.StatusOK, Checkout: page, Private: true, Dynamic: true}, nil
}

// ReceiptAddress and PayAddress are the shopper's key-only order addresses in a market.
func ReceiptAddress(prefix, key string) string {
	return prefix + "/checkouts/thank-you?key=" + url.QueryEscape(key)
}

func PayAddress(prefix, key string) string {
	return prefix + "/checkouts/pay?key=" + url.QueryEscape(key)
}
