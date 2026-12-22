package cart

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/danielgtaylor/huma/v2"
	"github.com/danielgtaylor/huma/v2/adapters/humachi"
	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5/pgconn"

	platformhttp "tabcommerce.io/platform/http"
	"tabcommerce.io/platform/publichttp"
	"tabcommerce.io/storefront/internal/modules/cart"
	"tabcommerce.io/storefront/internal/modules/sites"
	"tabcommerce.io/storefront/internal/storeapi"
	"tabcommerce.io/storefront/internal/words"
)

type requestKey struct{}
type request struct {
	country               string
	host, token, customer string
	shopper               storeapi.Shopper
	// tracking holds the consent and Meta cookies and Sec-GPC: an order's conversion context reads them.
	tracking *http.Request
	// clear drops the cart cookie, and the customer cookie too when the
	// customer's session has ended.
	clear func(sessionEnded bool)
	// header sets a response header (Retry-After on a refused payment).
	header func(name, value string)
}
type Selection struct {
	Market string `query:"market" pattern:"^[a-z][a-z0-9-]{0,31}$"`
	Locale string `query:"locale" pattern:"^[A-Za-z_]{2,20}$"`
	// Capabilities is what the client can render beyond plain rates: "pickup_points" (pickup-points.md "Clients"),
	// sent on every cart and checkout call, so every recalculation offers the same rates.
	Capabilities string `header:"X-Merqa-Checkout-Capabilities" maxLength:"200" doc:"pickup_points: this client renders a pickup point picker"`
}

// pickup says whether the client renders a pickup point picker.
func (s Selection) pickup() bool {
	for _, v := range strings.Split(s.Capabilities, ",") {
		if strings.TrimSpace(v) == "pickup_points" {
			return true
		}
	}
	return false
}

type addInput struct {
	Selection
	Body struct {
		Customization map[string]string `json:"customization,omitempty" maxProperties:"20"`
		// Properties are line item properties from theme fields (Shopify's properties[Name]):
		// shopper text kept with the cart item.
		Properties map[string]string `json:"properties,omitempty" maxProperties:"10"`
		ID         int64             `json:"id" minimum:"1"`
		Quantity   int               `json:"quantity" minimum:"1" maximum:"999"`
	}
}
type ItemInput struct {
	Selection
	Key string `path:"key" pattern:"^[a-f0-9]{32}$"`
}
type updateInput struct {
	ItemInput
	Body struct {
		Quantity int `json:"quantity" minimum:"1" maximum:"999"`
	}
}
type recoverInput struct {
	Selection
	Body struct {
		ID    int64  `json:"id" minimum:"1"`
		Token string `json:"token" pattern:"^[a-f0-9]{64}$" minLength:"64" maxLength:"64"`
	}
}

type couponInput struct {
	Selection
	Body struct {
		Code string `json:"code" minLength:"1" maxLength:"200"`
	}
}
type noteInput struct {
	Selection
	Body struct {
		Note string `json:"note" maxLength:"2000"`
	}
}
type removeCouponInput struct {
	Selection
	Code string `path:"code" minLength:"1" maxLength:"200"`
}
type output struct {
	Cookie string `header:"Set-Cookie"`
	Body   platformhttp.Envelope[storeapi.Cart]
}

// Register mounts the cart and checkout API. clientIPHeader names the header
// that carries the shopper's address when an Edge proxies Storefront ("" uses
// the connection's address). edgeCountry trusts X-Merqa-Edge-Country, as the
// session beacon does.
func Register(r chi.Router, svc *cart.Service, logger *slog.Logger, secure bool, clientIPHeader string, edgeCountry bool) {
	platformhttp.InstallHumaErrorEnvelopeWithLogger(logger)
	cfg := huma.DefaultConfig("Project W cart", "1.0.0")
	cfg.CreateHooks = nil
	cfg.OpenAPIPath = ""
	cfg.DocsPath = ""
	cfg.SchemasPath = ""
	cfg.Transformers = append(cfg.Transformers, words.Errors)
	api := humachi.New(r, cfg)
	cookies := Cookies{Secure: secure, ClientIPHeader: clientIPHeader}
	scheme := "http"
	if secure {
		scheme = "https"
	}
	cookie := cookies.Cookie
	api.UseMiddleware(func(ctx huma.Context, next func(huma.Context)) {
		ctx.SetHeader("Cache-Control", "private, no-store")
		ctx.SetHeader("Referrer-Policy", "no-referrer")
		// Huma would read "+5" or "05" as order 5; only the canonical spelling names an order, so
		// every pay-route check (PaymentStart, OrderCall) sees what this API dispatches.
		if strings.Contains(ctx.Operation().Path, "{id}") && !CanonicalOrderID(ctx.Param("id")) {
			_ = huma.WriteErr(api, ctx, 404, "Not found")
			return
		}
		// GET may initialize a guest cart. Only an authenticated sandbox
		// resource request can read an empty cart from an opaque document.
		preview, scoped := sites.CurrentPreview(ctx.Context())
		guestRead := scoped && preview.Resources != "" && ctx.Operation().OperationID == "getCart" &&
			ctx.Method() == http.MethodGet && ctx.Header("Origin") == "null" && ctx.Header("Cookie") == ""
		if ctx.Header("Sec-Fetch-Site") == "cross-site" && !guestRead {
			_ = huma.WriteErr(api, ctx, 403, "Cross-origin request denied")
			return
		}
		if ctx.Method() != http.MethodGet {
			if ctx.Header("Origin") != scheme+"://"+ctx.Host() {
				_ = huma.WriteErr(api, ctx, 403, "Same-origin request required")
				return
			}
			if strings.TrimSpace(strings.Split(ctx.Header("Content-Type"), ";")[0]) != "application/json" {
				_ = huma.WriteErr(api, ctx, 415, "JSON request required")
				return
			}
		}
		jar := &http.Request{Header: http.Header{"Cookie": []string{ctx.Header("Cookie")}, "User-Agent": []string{ctx.Header("User-Agent")}}}
		country := ""
		if edgeCountry {
			country = ctx.Header("X-Merqa-Edge-Country")
		}
		clear := func(sessionEnded bool) {
			ctx.SetHeader("Set-Cookie", cookie(""))
			if sessionEnded {
				ctx.AppendHeader("Set-Cookie", cookies.CustomerCookie("", 0, false, time.Now()))
			}
		}
		shopper := shopperFrom(ctx.Header, ctx.RemoteAddr(), clientIPHeader)
		// The edge guard's challenge verdict, from the request context only (never a client header).
		shopper.Challenge = storeapi.ChallengeFrom(ctx.Context())
		jar.Header.Set("Sec-GPC", ctx.Header("Sec-GPC"))
		next(huma.WithValue(ctx, requestKey{}, request{country, ctx.Host(), cookies.Token(jar), cookies.AccountSession(jar), shopper, jar, clear, ctx.SetHeader}))
	})
	failure := func(ctx context.Context, err error) error {
		if errors.Is(err, publichttp.ErrHostBusy) {
			headers := ctx.Value(requestKey{}).(request).header
			headers("Retry-After", "1")
			headers("X-Merqa-Busy", "origin")
			return platformhttp.NewHumaError(503, "storefront_capacity_busy", "The storefront is busy. Try again in a moment.")
		}
		if errors.Is(err, sites.ErrUnknownHost) || errors.Is(err, sites.ErrPreviewExpired) {
			return huma.Error404NotFound("Store not found")
		}
		if errors.Is(err, cart.ErrMarket) {
			return huma.Error400BadRequest("Unknown market or language")
		}
		if errors.Is(err, cart.ErrSignedOut) {
			// The customer signed out elsewhere, changed their email or was removed.
			ctx.Value(requestKey{}).(request).clear(true)
			return huma.Error409Conflict("You have been signed out. Reload your cart before trying again.")
		}
		// A refusal keeps its status and its code: out_of_stock lets a theme mark the
		// variant sold out (storefront-shopping.md "Public stock").
		var e *storeapi.Error
		if errors.As(err, &e) && e.Status >= 400 && e.Status < 500 {
			return platformhttp.NewHumaError(e.Status, e.Code, e.Message)
		}
		var refusal *storeapi.CheckoutError
		if errors.As(err, &refusal) && refusal.Status >= 400 && refusal.Status < 500 {
			return platformhttp.NewHumaError(refusal.Status, refusal.Code, refusal.Message)
		}
		// Never log the error text: it can name cart contents. Its type and database code say why it failed.
		code := ""
		var dbError *pgconn.PgError
		if errors.As(err, &dbError) {
			code = dbError.Code
		}
		logger.WarnContext(ctx, "cart unavailable", "error_type", fmt.Sprintf("%T", err), "code", code)
		return huma.Error503ServiceUnavailable("Your cart is temporarily unavailable. Please try again.")
	}
	visit := func(ctx context.Context, s Selection) cart.Visit {
		req := ctx.Value(requestKey{}).(request)
		return cart.Visit{Pickup: s.pickup(), Host: req.host, Market: s.Market, Locale: s.Locale, Token: req.token, Customer: req.customer, Shopper: req.shopper, Country: req.country,
			Tracking: req.tracking, Secure: secure}
	}
	run := func(ctx context.Context, s Selection, change cart.Change) (*output, error) {
		data, token, err := svc.Cart(ctx, visit(ctx, s), change)
		if err != nil {
			return nil, failure(ctx, err)
		}
		for i := range data.Items {
			data.Items[i].Image = sites.MediaURL(ctx, data.Items[i].Image)
		}
		return &output{cookie(token), platformhttp.Data(*data)}, nil
	}
	op := func(id, method, path string) huma.Operation {
		return huma.Operation{OperationID: id, Method: method, Path: "/api/storefront/v1/" + path, MaxBodyBytes: 8192}
	}
	huma.Register(api, op("getCart", "GET", "cart"), func(ctx context.Context, in *Selection) (*output, error) { return run(ctx, *in, cart.Change{}) })
	addOperation := op("addCartItem", "POST", "cart/items")
	// Allow the full 20 × 500-character contract, including JSON Unicode escapes.
	addOperation.MaxBodyBytes = 131072
	huma.Register(api, addOperation, func(ctx context.Context, in *addInput) (*output, error) {
		// A customized product is not something this store sells: refuse rather than drop what the shopper asked for.
		if len(in.Body.Customization) > 0 {
			return nil, platformhttp.NewHumaError(http.StatusUnprocessableEntity, "customization_unavailable", "This product can't be customized.")
		}
		for name, value := range in.Body.Properties {
			if n := len([]rune(name)); n == 0 || n > 50 || strings.HasPrefix(name, "_") || len([]rune(value)) > 250 {
				return nil, huma.Error422UnprocessableEntity("Check the line item properties: names have 1–50 characters and can't start with _, values at most 250")
			}
		}
		return run(ctx, in.Selection, cart.Change{Add: in.Body.ID, Quantity: in.Body.Quantity, Properties: in.Body.Properties})
	})
	huma.Register(api, op("updateCartItem", "PUT", "cart/items/{key}"), func(ctx context.Context, in *updateInput) (*output, error) {
		return run(ctx, in.Selection, cart.Change{Update: in.Key, Quantity: in.Body.Quantity})
	})
	huma.Register(api, op("removeCartItem", "DELETE", "cart/items/{key}"), func(ctx context.Context, in *ItemInput) (*output, error) {
		return run(ctx, in.Selection, cart.Change{Remove: in.Key})
	})
	huma.Register(api, op("applyCartCoupon", "POST", "cart/coupons"), func(ctx context.Context, in *couponInput) (*output, error) {
		return run(ctx, in.Selection, cart.Change{ApplyCode: in.Body.Code})
	})
	huma.Register(api, op("removeCartCoupon", "DELETE", "cart/coupons/{code}"), func(ctx context.Context, in *removeCouponInput) (*output, error) {
		return run(ctx, in.Selection, cart.Change{RemoveCode: in.Code})
	})
	// The store sends no cart recovery links, so none can be redeemed.
	huma.Register(api, op("recoverCart", "POST", "cart/recover"), func(context.Context, *recoverInput) (*output, error) {
		return nil, platformhttp.NewHumaError(http.StatusGone, "recovery_unavailable", "This cart link is no longer valid.")
	})
	// The order note written in the cart: kept with the cart, used by the order
	// when the checkout sends no note of its own. An empty note clears it.
	noteOperation := op("setCartNote", "PUT", "cart/note")
	noteOperation.MaxBodyBytes = 16384
	huma.Register(api, noteOperation, func(ctx context.Context, in *noteInput) (*output, error) {
		return run(ctx, in.Selection, cart.Change{Note: in.Body.Note, SetNote: true})
	})
	registerPermalink(r, svc, logger, cookies, edgeCountry)
	registerCheckout(api, svc, logger, cookie, failure, visit)
	registerWishlist(api, svc, logger)
}
