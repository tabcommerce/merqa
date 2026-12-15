// Package forms exposes native same-origin contact, subscription and article submissions.
package forms

import (
	"bytes"
	"context"
	_ "embed"
	"errors"
	"html/template"
	"log/slog"
	"net/http"
	"strings"

	"github.com/danielgtaylor/huma/v2"
	"github.com/danielgtaylor/huma/v2/adapters/humachi"
	"github.com/go-chi/chi/v5"

	platformhttp "tabcommerce.io/platform/http"
	cartroutes "tabcommerce.io/storefront/internal/http/routes/cart"
	"tabcommerce.io/storefront/internal/modules/forms"
	"tabcommerce.io/storefront/internal/modules/pages"
	"tabcommerce.io/storefront/internal/modules/sites"
	"tabcommerce.io/storefront/internal/storeapi"
	"tabcommerce.io/storefront/internal/words"
)

//go:embed subscriptions.html
var subscriptionPage string

var subscriptionTemplate = template.Must(template.New("subscriptions").Parse(subscriptionPage))

//go:embed withdrawal.js
var withdrawalJS string

//go:embed subscriptions.js
var subscriptionScript string

//go:embed subscriptions.css
var subscriptionStyles string

type requestKey struct{}
type request struct {
	host    string
	shopper storeapi.Shopper
}
type subscriptionOutput struct {
	Cookie string `header:"Set-Cookie"`
	Body   platformhttp.Envelope[storeapi.FormReceipt]
}
type output[T any] struct{ Body platformhttp.Envelope[T] }

func Register(r chi.Router, s *forms.Service, logger *slog.Logger, secure bool, clientIPHeader string) {
	RegisterWithShell(r, s, logger, secure, clientIPHeader, nil)
}

func RegisterWithShell(r chi.Router, s *forms.Service, logger *slog.Logger, secure bool, clientIPHeader string, shellLoader func(*http.Request) *pages.BrandShell) {
	cfg := huma.DefaultConfig("Native storefront forms", "1.0.0")
	cfg.CreateHooks = nil
	cfg.Transformers = append(cfg.Transformers, words.Errors)
	cfg.OpenAPIPath = ""
	cfg.DocsPath = ""
	cfg.SchemasPath = ""
	api := humachi.New(r, cfg)
	scheme := "http"
	if secure {
		scheme = "https"
	}
	cookies := cartroutes.Cookies{Secure: secure, ClientIPHeader: clientIPHeader}
	api.UseMiddleware(func(c huma.Context, next func(huma.Context)) {
		c.SetHeader("Cache-Control", "private, no-store")
		c.SetHeader("Referrer-Policy", "no-referrer")
		if c.Header("Sec-Fetch-Site") == "cross-site" || c.Header("Origin") != scheme+"://"+c.Host() {
			_ = huma.WriteErr(api, c, 403, "Same-origin request required")
			return
		}
		if strings.TrimSpace(strings.Split(c.Header("Content-Type"), ";")[0]) != "application/json" {
			_ = huma.WriteErr(api, c, 415, "JSON request required")
			return
		}
		req := &http.Request{Header: http.Header{}, RemoteAddr: c.RemoteAddr()}
		req.Header.Set("User-Agent", c.Header("User-Agent"))
		if clientIPHeader != "" {
			req.Header.Set(clientIPHeader, c.Header(clientIPHeader))
		}
		shopper := cookies.Shopper(req)
		next(huma.WithValue(c, requestKey{}, request{c.Host(), storeapi.Shopper{IP: shopper.IP, UserAgent: shopper.UserAgent}}))
	})
	failure := func(err error) error {
		if errors.Is(err, sites.ErrUnknownHost) || errors.Is(err, sites.ErrPreviewExpired) {
			return huma.Error404NotFound("Store not found")
		}
		var upstream *storeapi.Error
		if errors.As(err, &upstream) && upstream.Status >= 400 && upstream.Status < 500 {
			return huma.NewError(upstream.Status, upstream.Message)
		}
		logger.Warn("native form request unavailable")
		return huma.Error503ServiceUnavailable("Submission is temporarily unavailable. Retry with the same request.")
	}
	op := func(id, path string) huma.Operation {
		return huma.Operation{OperationID: id, Method: "POST", Path: "/api/storefront/v1/forms/" + path, MaxBodyBytes: 32768}
	}
	registerIntake(r, api, s, failure)
	registerWithdrawal(api, s, op, failure)
	huma.Register(api, op("storefrontComments", "comments"), func(ctx context.Context, in *struct{ Body storeapi.CommentQuery }) (*output[storeapi.CommentList], error) {
		q := ctx.Value(requestKey{}).(request)
		out, err := s.Comments(ctx, q.host, in.Body)
		if err != nil {
			return nil, failure(err)
		}
		return &output[storeapi.CommentList]{Body: platformhttp.Data(out)}, nil
	})
	huma.Register(api, op("storefrontComment", "comment"), func(ctx context.Context, in *struct{ Body storeapi.CommentInput }) (*output[storeapi.FormReceipt], error) {
		q := ctx.Value(requestKey{}).(request)
		out, err := s.Comment(ctx, q.host, q.shopper, in.Body)
		if err != nil {
			return nil, failure(err)
		}
		return &output[storeapi.FormReceipt]{Body: platformhttp.Data(out)}, nil
	})

	huma.Register(api, op("storefrontSubscribe", "subscribe"), func(ctx context.Context, in *struct {
		Body struct {
			Email   string `json:"email" format:"email" maxLength:"254"`
			Consent bool   `json:"consent"`
			Key     string `json:"idempotency_key" pattern:"^[A-Za-z0-9_-]{16,100}$"`
		}
	}) (*output[storeapi.FormReceipt], error) {
		if !in.Body.Consent {
			return nil, huma.Error422UnprocessableEntity("Explicit consent is required")
		}
		q := ctx.Value(requestKey{}).(request)
		out, err := s.Subscribe(ctx, q.host, q.shopper, storeapi.SubscribeInput{Email: in.Body.Email, Consent: true, Key: in.Body.Key, Origin: scheme + "://" + q.host})
		if err != nil {
			return nil, failure(err)
		}
		return &output[storeapi.FormReceipt]{Body: platformhttp.Data(out)}, nil
	})
	huma.Register(api, op("storefrontSubscription", "subscription"), func(ctx context.Context, in *struct{ Body storeapi.SubscriptionInput }) (*subscriptionOutput, error) {
		q := ctx.Value(requestKey{}).(request)
		out, err := s.Subscription(ctx, q.host, q.shopper, in.Body)
		if err != nil {
			return nil, failure(err)
		}
		return &subscriptionOutput{Cookie: cookies.SubscriptionCookie(out.BrowserToken).String(), Body: platformhttp.Data(out)}, nil
	})
	r.Get("/subscriptions/", func(w http.ResponseWriter, r *http.Request) {
		var shell *pages.BrandShell
		if shellLoader != nil {
			shell = shellLoader(r)
		}
		nonce := pages.RandomNonce()
		var body bytes.Buffer
		if err := subscriptionTemplate.Execute(&body, pages.BrandShellView(shell, nonce)); err != nil {
			http.Error(w, "Unable to render subscription page.", http.StatusInternalServerError)
			return
		}
		imgSrc := "'self' https: data:"
		fontSrc := "'self' https: data:"
		if !secure {
			imgSrc = "'self' https: http: data:"
			fontSrc = "'self' https: http: data:"
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Cache-Control", "private, no-store")
		w.Header().Set("Referrer-Policy", "no-referrer")
		w.Header().Set("X-Robots-Tag", "noindex")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Content-Security-Policy", "default-src 'self'; script-src 'self'; style-src 'self' 'nonce-"+nonce+"'; img-src "+imgSrc+"; font-src "+fontSrc+"; frame-ancestors 'none'; base-uri 'none'; form-action 'self'")
		_, _ = w.Write(body.Bytes())
	})
	r.Get("/__merqa/withdrawal.js", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/javascript; charset=utf-8")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		_, _ = w.Write([]byte(withdrawalJS))
	})
	r.Get("/__merqa/subscriptions.js", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/javascript; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		w.Write([]byte(subscriptionScript))
	})
	r.Get("/__merqa/subscriptions.css", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/css; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		w.Write([]byte(subscriptionStyles))
	})

}
