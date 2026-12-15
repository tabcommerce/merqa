// Package reviews exposes the same-origin review API and consumer composer.
package reviews

import (
	"bytes"
	"context"
	_ "embed"
	"errors"
	"fmt"
	"html/template"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/danielgtaylor/huma/v2"
	"github.com/danielgtaylor/huma/v2/adapters/humachi"
	"github.com/go-chi/chi/v5"

	model "tabcommerce.io/domain/reviews"
	platformhttp "tabcommerce.io/platform/http"
	cartroutes "tabcommerce.io/storefront/internal/http/routes/cart"
	"tabcommerce.io/storefront/internal/modules/pages"
	"tabcommerce.io/storefront/internal/modules/reviews"
	"tabcommerce.io/storefront/internal/modules/sites"
	"tabcommerce.io/storefront/internal/storeapi"
	"tabcommerce.io/storefront/internal/words"
)

//go:embed composer.html
var composer string

var composerTemplate = template.Must(template.New("composer").Parse(composer))

//go:embed composer.js
var script string

//go:embed composer.css
var styles string

type requestKey struct{}
type request struct {
	host, session, origin, locale string
	shopper                       storeapi.Shopper
}
type input struct{ Body Input }
type output[T any] struct{ Body platformhttp.Envelope[T] }

func Register(r chi.Router, s *reviews.Service, logger *slog.Logger, secure bool, clientIPHeader ...string) {
	header := ""
	if len(clientIPHeader) > 0 {
		header = clientIPHeader[0]
	}
	RegisterWithShell(r, s, logger, secure, header, nil)
}

// uploadSlots bounds review media uploads in flight per process: each holds
// up to 29 MiB of JSON while it is decoded and forwarded (SF1-06).
const uploadSlots = 8

// uploadTimeout lets a large photo arrive over a slow mobile network: the
// server's 15 s read timeout and Huma's 5 s body deadline are for small
// requests (SF1-07).
const uploadTimeout = 2 * time.Minute

func RegisterWithShell(r chi.Router, s *reviews.Service, logger *slog.Logger, secure bool, clientIPHeader string, shellLoader func(*http.Request) *pages.BrandShell) {
	registerReviews(r, s, logger, secure, clientIPHeader, shellLoader, uploadSlots)
}

func registerReviews(r chi.Router, s *reviews.Service, logger *slog.Logger, secure bool, clientIPHeader string, shellLoader func(*http.Request) *pages.BrandShell, slots int) {
	uploads := make(chan struct{}, slots)
	platformhttp.InstallHumaErrorEnvelopeWithLogger(logger)
	cfg := huma.DefaultConfig("Product reviews", "1.0.0")
	cfg.CreateHooks = nil
	cfg.Transformers = append(cfg.Transformers, words.Errors)
	cfg.OpenAPIPath = ""
	cfg.DocsPath = ""
	cfg.SchemasPath = ""
	api := humachi.New(r, cfg)
	cookies := cartroutes.Cookies{Secure: secure, ClientIPHeader: clientIPHeader}
	scheme := "http"
	if secure {
		scheme = "https"
	}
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
		jar := &http.Request{Header: http.Header{"Cookie": []string{c.Header("Cookie")}}}
		jar.RemoteAddr = c.RemoteAddr()
		jar.Header.Set("User-Agent", c.Header("User-Agent"))
		if cookies.ClientIPHeader != "" {
			jar.Header.Set(cookies.ClientIPHeader, c.Header(cookies.ClientIPHeader))
		}
		shopper := cookies.Shopper(jar)
		if c.Operation().OperationID == "uploadReviewMedia" {
			// A slot is taken before the body is read; none free is 429.
			select {
			case uploads <- struct{}{}:
				defer func() { <-uploads }()
			default:
				c.SetHeader("Retry-After", "10")
				_ = huma.WriteErr(api, c, http.StatusTooManyRequests, "Too many uploads right now. Try again in a moment.")
				return
			}
		}
		next(huma.WithValue(c, requestKey{}, request{c.Host(), cookies.AccountSession(jar), scheme + "://" + c.Host(), c.Query("locale"), storeapi.Shopper{IP: shopper.IP, UserAgent: shopper.UserAgent}}))
	})
	failure := func(err error) error {
		if errors.Is(err, reviews.ErrPreviewReadOnly) {
			return platformhttp.NewHumaError(http.StatusForbidden, "preview_read_only", "Theme previews cannot submit or manage reviews.")
		}
		if errors.Is(err, reviews.ErrIdentity) {
			return huma.Error401Unauthorized(err.Error())
		}
		if errors.Is(err, reviews.ErrPurchase) {
			return huma.Error403Forbidden(err.Error())
		}
		if errors.Is(err, sites.ErrUnknownHost) || errors.Is(err, sites.ErrPreviewExpired) {
			return huma.Error404NotFound("Store not found")
		}
		var e *storeapi.Error
		if errors.As(err, &e) {
			if e.Status >= 400 && e.Status < 500 {
				return platformhttp.NewHumaError(e.Status, e.Code, e.Message)
			}
			logger.Warn("review request unavailable", "upstream_status", e.Status, "upstream_code", e.Code)
			return huma.Error503ServiceUnavailable("Reviews are temporarily unavailable. Please try again.")
		}
		logger.Warn("review request unavailable", "error_type", fmt.Sprintf("%T", err))
		return huma.Error503ServiceUnavailable("Reviews are temporarily unavailable. Please try again.")
	}
	op := func(id, path string, max int64) huma.Operation {
		return huma.Operation{OperationID: id, Method: "POST", Path: "/api/storefront/v1/reviews" + path, MaxBodyBytes: max}
	}
	huma.Register(api, op("listReviews", "", 16384), func(ctx context.Context, in *struct{ Body Filter }) (*output[model.List], error) {
		q := ctx.Value(requestKey{}).(request)
		out, err := s.List(ctx, q.host, reviews.Filter(in.Body))
		if err != nil {
			return nil, failure(err)
		}
		return &output[model.List]{Body: platformhttp.Data(out)}, nil
	})
	huma.Register(api, op("reviewContext", "/context", 16384), func(ctx context.Context, in *input) (*output[Context], error) {
		q := ctx.Value(requestKey{}).(request)
		out, err := s.Context(ctx, q.host, q.session, in.Body.command())
		if err != nil {
			return nil, failure(err)
		}
		return &output[Context]{Body: platformhttp.Data(contextDTO(out))}, nil
	})
	huma.Register(api, op("submitReview", "/submit", 32768), func(ctx context.Context, in *input) (*output[model.Review], error) {
		q := ctx.Value(requestKey{}).(request)
		command := in.Body.command()
		command.Shopper = q.shopper
		out, err := s.Submit(ctx, q.host, q.session, command)
		if err != nil {
			return nil, failure(err)
		}
		return &output[model.Review]{Body: platformhttp.Data(out)}, nil
	})
	upload := op("uploadReviewMedia", "/upload", 29<<20)
	upload.BodyReadTimeout = uploadTimeout
	huma.Register(api, upload, func(ctx context.Context, in *input) (*output[model.Media], error) {
		q := ctx.Value(requestKey{}).(request)
		command := in.Body.command()
		command.Shopper = q.shopper
		out, err := s.Upload(ctx, q.host, q.session, command)
		if err != nil {
			return nil, failure(err)
		}
		return &output[model.Media]{Body: platformhttp.Data(out)}, nil
	})
	huma.Register(api, op("previewReviewMedia", "/media", 16384), func(ctx context.Context, in *input) (*output[PrivateMedia], error) {
		q := ctx.Value(requestKey{}).(request)
		out, err := s.Media(ctx, q.host, q.session, in.Body.command())
		if err != nil {
			return nil, failure(err)
		}
		return &output[PrivateMedia]{Body: platformhttp.Data(PrivateMedia(out))}, nil
	})
	huma.Register(api, op("requestReviewLink", "/request-link", 16384), func(ctx context.Context, in *struct {
		Body struct {
			// As the shopper typed it (order-numbers.md "Finding an order by its number").
			OrderNumber string `json:"order_number" minLength:"1" maxLength:"64"`
			Email       string `json:"email" format:"email" maxLength:"254"`
		}
	}) (*output[struct {
		Message string `json:"message"`
	}], error) {
		q := ctx.Value(requestKey{}).(request)
		if err := s.RequestLink(ctx, q.host, q.origin, in.Body.OrderNumber, in.Body.Email); err != nil {
			return nil, failure(err)
		}
		return &output[struct {
			Message string `json:"message"`
		}]{Body: platformhttp.Data(struct {
			Message string `json:"message"`
		}{words.Say(q.locale, "If the details match a completed purchase, a review link will be emailed to you.")})}, nil
	})
	huma.Register(api, op("unsubscribeReviewEmails", "/unsubscribe", 8192), func(ctx context.Context, in *struct {
		Body struct {
			Token string `json:"token" minLength:"1" maxLength:"2048"`
		}
	}) (*output[struct {
		Message string `json:"message"`
	}], error) {
		q := ctx.Value(requestKey{}).(request)
		if err := s.Unsubscribe(ctx, q.host, in.Body.Token); err != nil {
			return nil, failure(err)
		}
		return &output[struct {
			Message string `json:"message"`
		}]{Body: platformhttp.Data(struct {
			Message string `json:"message"`
		}{words.Say(q.locale, "You will not receive review emails from this store again.")})}, nil
	})
	mediaSources := "https:"
	if !secure {
		mediaSources += " http:"
	}
	r.Get("/reviews/", func(w http.ResponseWriter, r *http.Request) {
		var shell *pages.BrandShell
		if shellLoader != nil {
			shell = shellLoader(r)
		}
		nonce := pages.RandomNonce()
		var body bytes.Buffer
		if err := composerTemplate.Execute(&body, pages.BrandShellView(shell, nonce)); err != nil {
			http.Error(w, "Unable to render review page.", http.StatusInternalServerError)
			return
		}
		w.Header().Set("Cache-Control", "private, no-store")
		w.Header().Set("Referrer-Policy", "no-referrer")
		w.Header().Set("X-Robots-Tag", "noindex")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		fontSrc := "'self' https: data:"
		if !secure {
			fontSrc = "'self' https: http: data:"
		}
		w.Header().Set("Content-Security-Policy", "default-src 'self'; img-src 'self' data: blob: "+mediaSources+"; media-src 'self' blob: "+mediaSources+"; font-src "+fontSrc+"; style-src 'self' 'nonce-"+nonce+"'; script-src 'self'; frame-ancestors 'none'; base-uri 'none'; form-action 'self'")
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write(body.Bytes())
	})
	r.Get("/__merqa/reviews.js", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Content-Type", "text/javascript; charset=utf-8")
		w.Write([]byte(script))
	})
	r.Get("/__merqa/reviews.css", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Content-Type", "text/css; charset=utf-8")
		w.Write([]byte(styles))
	})
}
