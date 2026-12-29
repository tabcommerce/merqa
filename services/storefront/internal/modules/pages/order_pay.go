package pages

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"

	"tabcommerce.io/storefront/internal/storeapi"
	"tabcommerce.io/themeproto/client"
)

// orderPay serves an order's pay address on the store domain
// (/checkouts/pay?key=…): the platform's checkout page in pay mode when the
// visit may pay; sign-in for someone else's customer order; the
// order-received page once paid. A form post is the email check of an older
// guest order.
func (s *Service) orderPay(ctx context.Context, req Request, loc located) (Result, error) {
	if loc.route.Key == "" {
		return s.privateNotFound(ctx, req, loc)
	}

	email := ""
	if req.Post {
		email = limit(strings.TrimSpace(req.Form.Get("email")), 254)
	}
	pay, err := s.deps.OrderPay(ctx, req.StoreID, loc.sel, req.AccountSession, loc.route.Key, email)
	var rejected *storeapi.Error
	switch {
	case errors.As(err, &rejected) && rejected.Status == http.StatusNotFound:
		return s.privateNotFound(ctx, req, loc)
	case err != nil:
		return Result{}, fmt.Errorf("%w: %w", ErrUpstream, err)
	}
	address := PayAddress(loc.sel.Prefix, loc.route.Key)
	switch pay.State {
	case "login_required":
		return Result{Status: http.StatusSeeOther, Redirect: loc.sel.Prefix + "/account/login?return_to=" + url.QueryEscape(address), Private: true}, nil
	case "paid", "awaiting_payment":
		return Result{Status: http.StatusSeeOther, Redirect: ReceiptAddress(loc.sel.Prefix, loc.route.Key), Private: true}, nil
	case "pay", "verify_email":
	default:
		return Result{}, fmt.Errorf("%w: unknown order-pay state %q", ErrUpstream, pay.State)
	}
	page, err := s.checkoutPage(ctx, req, loc, s.checkoutPresentation(ctx, req.Theme))
	if err != nil {
		return Result{}, err
	}
	if pay.Order != nil {
		// The browser never learns the internal id; the pay page names the order by its number and key.
		order := *pay.Order
		order.ID = ""
		pay.Order = &order
	}
	page.Pay = &PayPage{PaymentPart: pay.PaymentPart, AmountDue: pay.AmountDue, Acknowledgements: pay.Acknowledgements, Key: loc.route.Key, State: pay.State, Failed: pay.Failed, Email: email,
		Order: pay.Order, PaymentMethods: pay.PaymentMethods, MollieMethods: pay.MollieMethods}
	if pay.State == "pay" {
		// The methods an existing order can be paid with.
		page.Form.PaymentMethods = pay.PaymentMethods
	}
	return Result{Status: http.StatusOK, Dynamic: true, Private: true, Checkout: page}, nil
}

// privateNotFound renders the theme's 404 for a private address (a wrong order key).
func (s *Service) privateNotFound(ctx context.Context, req Request, loc located) (Result, error) {
	data, err := s.fetch(ctx, req, loc.sel.Context(), "", Route{Kind: "index", Page: 1}, true, []string{"404"}, nil)
	if err != nil {
		return Result{}, err
	}
	r, globals, _ := s.render(ctx, req, loc, data, "404")
	if req.HeaderContent != nil {
		r.Header = req.HeaderContent("404")
	}
	html, err := client.RenderPage(ctx, req.Theme, "404", globals, r)
	if err != nil {
		return Result{}, fmt.Errorf("render 404: %w", err)
	}
	return Result{Status: http.StatusNotFound, HTML: html, Dynamic: true, Private: true}, nil
}
