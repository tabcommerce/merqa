// Package account serves the customer account API
// (/api/storefront/v1/account/*, packages/contracts/customer-account-pages.md):
// the one data surface for the platform account center and for a theme that
// takes the account area over.
package account

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"mime"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/danielgtaylor/huma/v2"
	"github.com/danielgtaylor/huma/v2/adapters/humachi"
	"github.com/go-chi/chi/v5"

	"tabcommerce.io/domain/downloads"
	platformhttp "tabcommerce.io/platform/http"
	"tabcommerce.io/storefront/internal/http/routes/cart"
	"tabcommerce.io/storefront/internal/modules/account"
	"tabcommerce.io/storefront/internal/modules/sites"
	"tabcommerce.io/storefront/internal/storeapi"
	"tabcommerce.io/storefront/internal/words"
)

type requestKey struct{}

// request is what the middleware read from the browser request, and how a
// handler changes the browser's cookies.
type request struct {
	visit account.Visit
	// signIn sets the customer cookie (and the cart cookie when cartToken is set).
	signIn func(session string, expires int64, remember bool, cartToken string)
	// signOut clears the customer and cart cookies.
	signOut func()
}

type Selection struct {
	Market string `query:"market" pattern:"^[a-z][a-z0-9-]{0,31}$"`
	Locale string `query:"locale" pattern:"^[A-Za-z_]{2,20}$"`
}

type customerData struct {
	ID          int64  `json:"id"`
	Email       string `json:"email"`
	FirstName   string `json:"first_name"`
	LastName    string `json:"last_name"`
	DisplayName string `json:"display_name"`
}

type stateData struct {
	CompanyLocations []account.CompanyLocation `json:"company_locations,omitempty"`
	HasDownloads     bool                      `json:"has_downloads,omitempty"`
	SignedIn         bool                      `json:"signed_in"`
	Customer         *customerData             `json:"customer"`
	// CreatesAccounts: a first sign-in with a new address creates the account (store-wide).
	CreatesAccounts bool `json:"creates_accounts"`
}

type codeData struct {
	ResendAfter int `json:"resend_after"`
}

type codeOutput struct {
	Body platformhttp.Envelope[codeData]
}

type stateOutput struct {
	Body platformhttp.Envelope[stateData]
}

type emptyOutput struct {
	Body platformhttp.Envelope[struct{}]
}

type ordersOutput struct {
	Body platformhttp.Envelope[account.Orders]
}

type orderOutput struct {
	Body platformhttp.Envelope[account.Order]
}

type wishlistOutput struct {
	Body platformhttp.Envelope[account.Wishlist]
}

type fieldsData struct {
	Fields []storeapi.CustomerField `json:"fields"`
}

type fieldsOutput struct {
	Body platformhttp.Envelope[fieldsData]
}

type addressesOutput struct {
	Body platformhttp.Envelope[storeapi.CustomerAddresses]
}

type codeInput struct {
	Selection
	Body struct {
		Email string `json:"email" minLength:"3" maxLength:"254"`
	}
}

type signInInput struct {
	Selection
	Body struct {
		Email string `json:"email" minLength:"3" maxLength:"254"`
		Code  string `json:"code" pattern:"^[0-9]{6}$"`
	}
}

type ordersInput struct {
	Selection
	Page int `query:"page" minimum:"1" maximum:"99999" default:"1"`
}

type orderInput struct {
	Selection
	ID string `path:"id" minLength:"1" maxLength:"40" pattern:"^[A-Za-z0-9-]{0,10}[0-9]{1,20}[A-Za-z0-9-]{0,10}$" doc:"The order number (order-numbers.md)"`
}

type requestInput struct {
	Selection
	ID   string `path:"id" minLength:"1" maxLength:"40" pattern:"^[A-Za-z0-9-]{0,10}[0-9]{1,20}[A-Za-z0-9-]{0,10}$" doc:"The order number (order-numbers.md)"`
	Body struct {
		Kind           string `json:"kind" enum:"return,cancel"`
		Reason         string `json:"reason,omitempty" maxLength:"1000"`
		IdempotencyKey string `json:"idempotency_key" format:"uuid"`
	}
}

type addressInput struct {
	Selection
	Type string `path:"type" enum:"billing,shipping"`
	Body struct {
		FirstName string `json:"first_name,omitempty" maxLength:"200"`
		LastName  string `json:"last_name,omitempty" maxLength:"200"`
		Company   string `json:"company,omitempty" maxLength:"200"`
		Address1  string `json:"address_1,omitempty" maxLength:"300"`
		Address2  string `json:"address_2,omitempty" maxLength:"300"`
		City      string `json:"city,omitempty" maxLength:"200"`
		State     string `json:"state,omitempty" maxLength:"100"`
		Postcode  string `json:"postcode,omitempty" maxLength:"40"`
		Country   string `json:"country,omitempty" maxLength:"10"`
		Phone     string `json:"phone,omitempty" maxLength:"60"`
		Email     string `json:"email,omitempty" maxLength:"254"`
	}
}

type profileInput struct {
	Selection
	Body struct {
		FirstName   string `json:"first_name" maxLength:"200"`
		LastName    string `json:"last_name" maxLength:"200"`
		DisplayName string `json:"display_name" maxLength:"250"`
	}
}

// Register mounts the account API. secure is true behind TLS (the cookies
// are __Host- prefixed and Secure); clientIPHeader names the header that
// carries the shopper's address when an Edge proxies Storefront.
func Register(r chi.Router, svc *account.Service, logger *slog.Logger, secure bool, clientIPHeader string) {
	platformhttp.InstallHumaErrorEnvelopeWithLogger(logger)
	cfg := huma.DefaultConfig("Project W account", "1.0.0")
	cfg.CreateHooks = nil
	cfg.OpenAPIPath, cfg.DocsPath, cfg.SchemasPath = "", "", ""
	cfg.Transformers = append(cfg.Transformers, words.Errors)
	api := humachi.New(r, cfg)
	cookies := cart.Cookies{Secure: secure, ClientIPHeader: clientIPHeader}
	scheme := "http"
	if secure {
		scheme = "https"
	}
	api.UseMiddleware(func(ctx huma.Context, next func(huma.Context)) {
		ctx.SetHeader("Cache-Control", "private, no-store")
		ctx.SetHeader("Referrer-Policy", "no-referrer")
		if ctx.Header("Sec-Fetch-Site") == "cross-site" {
			_ = huma.WriteErr(api, ctx, http.StatusForbidden, "Cross-origin request denied")
			return
		}
		if ctx.Method() != http.MethodGet {
			if ctx.Header("Origin") != scheme+"://"+ctx.Host() {
				_ = huma.WriteErr(api, ctx, http.StatusForbidden, "Same-origin request required")
				return
			}
			if strings.TrimSpace(strings.Split(ctx.Header("Content-Type"), ";")[0]) != "application/json" {
				_ = huma.WriteErr(api, ctx, http.StatusUnsupportedMediaType, "JSON request required")
				return
			}
		}
		jar := &http.Request{Header: http.Header{"Cookie": []string{ctx.Header("Cookie")}, "User-Agent": []string{ctx.Header("User-Agent")}}, RemoteAddr: ctx.RemoteAddr()}
		if clientIPHeader != "" {
			jar.Header.Set(clientIPHeader, ctx.Header(clientIPHeader))
		}
		shopper := cookies.Shopper(jar)
		req := request{
			visit: account.Visit{Host: ctx.Host(), Origin: scheme + "://" + ctx.Host(), Session: cookies.AccountSession(jar), CartToken: cookies.Token(jar),
				Shopper: storeapi.Shopper{IP: shopper.IP, UserAgent: shopper.UserAgent}},
			signIn: func(session string, expires int64, remember bool, cartToken string) {
				ctx.AppendHeader("Set-Cookie", cookies.CustomerCookie(session, expires, remember, time.Now()))
				if cartToken != "" {
					ctx.AppendHeader("Set-Cookie", cookies.Cookie(cartToken))
				}
			},
			signOut: func() {
				ctx.AppendHeader("Set-Cookie", cookies.CustomerCookie("", 0, false, time.Now()))
				ctx.AppendHeader("Set-Cookie", cookies.Cookie(""))
			},
		}
		next(huma.WithValue(ctx, requestKey{}, req))
	})

	from := func(ctx context.Context, s Selection) request {
		req := ctx.Value(requestKey{}).(request)
		req.visit.Market, req.visit.Locale = s.Market, s.Locale
		return req
	}
	// failure maps what no handler expects: an ended session, an unknown
	// store or market, and an unreachable store.
	failure := func(ctx context.Context, req request, err error) error {
		var e *storeapi.Error
		switch {
		case errors.Is(err, account.ErrSignedOut):
			if req.visit.Session != "" {
				req.signOut()
			}
			return platformhttp.NewHumaError(http.StatusUnauthorized, "sign_in_required", "Sign in to continue.")
		case errors.Is(err, account.ErrNoOrder):
			return platformhttp.NewHumaError(http.StatusNotFound, "no_order", "We couldn't find that order in your account.")
		case errors.Is(err, sites.ErrUnknownHost), errors.Is(err, sites.ErrPreviewExpired):
			return huma.Error404NotFound("Store not found")
		case errors.As(err, &e) && e.Status == http.StatusTooManyRequests:
			return platformhttp.NewHumaError(http.StatusTooManyRequests, "rate_limited", message(e, "Too many attempts. Please wait a few minutes and try again."))
		case errors.Is(err, account.ErrMarket):
			return huma.Error400BadRequest("Unknown market or language")
		}
		// Never log a refusal's message: it can carry customer data. Status and code are safe.
		if e != nil {
			logger.WarnContext(ctx, "account upstream unavailable", "upstream_status", e.Status, "upstream_code", e.Code)
		} else if !errors.Is(err, context.Canceled) {
			logger.WarnContext(ctx, "account upstream unavailable", "error_kind", errorKind(err))
		}
		return platformhttp.NewHumaError(http.StatusServiceUnavailable, "account_unavailable", "Your account is temporarily unavailable. Please try again.")
	}
	// refused is the account's expected refusal with one of statuses, as code.
	refused := func(err error, code string, statuses ...int) error {
		var e *storeapi.Error
		if !errors.As(err, &e) {
			return nil
		}
		for _, status := range statuses {
			if e.Status == status {
				details := make([]platformhttp.ErrorDetail, 0, len(e.Errors))
				for _, f := range e.Errors {
					details = append(details, platformhttp.ErrorDetail{Field: f.Field, Message: f.Message})
				}
				return platformhttp.NewHumaError(status, code, message(e, "Check the details and try again."), details...)
			}
		}
		return nil
	}
	state := func(s account.State) *stateOutput {
		out := stateData{HasDownloads: s.HasDownloads, SignedIn: s.Customer != nil, CreatesAccounts: s.CreatesAccounts}
		if c := s.Customer; c != nil {
			out.CompanyLocations = s.CompanyLocations
			out.Customer = &customerData{ID: c.ID, Email: c.Email, FirstName: c.FirstName, LastName: c.LastName, DisplayName: c.DisplayName}
		}
		return &stateOutput{Body: platformhttp.Data(out)}
	}
	// current answers the account state after a change; a store that cannot
	// answer it is reported as signed in or out from what the call did.
	current := func(ctx context.Context, req request, signedIn *storeapi.Customer) *stateOutput {
		if signedIn == nil {
			req.visit.Session = ""
		}
		s, err := svc.State(ctx, req.visit)
		if err != nil {
			s = account.State{}
		}
		if signedIn != nil && (s.Customer == nil || s.Customer.ID != signedIn.ID) {
			s.CompanyLocations = nil
			s.HasDownloads = svc.HasDownloads(ctx, req.visit, signedIn.ID)
		}
		s.Customer = signedIn
		return state(s)
	}
	op := func(id, method, path string) huma.Operation {
		return huma.Operation{OperationID: id, Method: method, Path: "/api/storefront/v1/account" + path, MaxBodyBytes: 16 << 10}
	}

	huma.Register(api, op("getAccount", http.MethodGet, ""), func(ctx context.Context, in *Selection) (*stateOutput, error) {
		req := from(ctx, *in)
		s, err := svc.State(ctx, req.visit)
		if err != nil {
			return nil, failure(ctx, req, err)
		}
		if s.Ended {
			req.signOut()
		}
		return state(s), nil
	})
	// Code refusals come back as invalid_email, invalid_code and code_limit with the refusal's message.
	codeRefused := func(err error) error {
		switch {
		case errors.Is(err, account.ErrInvalidCode):
			return platformhttp.NewHumaError(400, "invalid_code", "That code is incorrect or has expired.")
		case errors.Is(err, account.ErrInvalidEmail):
			return platformhttp.NewHumaError(400, "invalid_email", "Enter a valid email address.")
		case errors.Is(err, account.ErrCodeLimit):
			return platformhttp.NewHumaError(429, "code_limit", "Too many attempts. Try again later.")
		}
		var e *storeapi.Error
		if !errors.As(err, &e) {
			return nil
		}
		switch {
		case e.Code == "merqa_invalid_email":
			return platformhttp.NewHumaError(http.StatusBadRequest, "invalid_email", message(e, "Enter a valid email address."))
		case e.Code == "merqa_invalid_code" || e.Code == "merqa_code_ended" || e.Code == "merqa_sign_in_failed":
			return platformhttp.NewHumaError(http.StatusBadRequest, "invalid_code", message(e, "That code is incorrect or has expired."))
		case e.Code == "merqa_code_limit":
			return platformhttp.NewHumaError(http.StatusTooManyRequests, "code_limit", message(e, "Too many codes for this email address. Try again later."))
		}
		return nil
	}
	sent := func(c *storeapi.CodeSent) *codeOutput {
		return &codeOutput{Body: platformhttp.Data(codeData{ResendAfter: c.ResendAfter})}
	}
	huma.Register(api, op("requestDownloadCode", "POST", "/downloads/code"), func(ctx context.Context, in *codeInput) (*codeOutput, error) {
		req := from(ctx, in.Selection)
		if err := svc.SendDownloadCode(ctx, req.visit, in.Body.Email); err != nil {
			if r := codeRefused(err); r != nil {
				return nil, r
			}
			return nil, failure(ctx, req, err)
		}
		return sent(&storeapi.CodeSent{ResendAfter: 60}), nil
	})
	type attachmentOutput struct {
		Body platformhttp.Envelope[[]downloads.Attachment]
	}
	huma.Register(api, op("listOrderAttachmentsForBuyer", "POST", "/attachments"), func(ctx context.Context, in *struct {
		Selection
		Body account.AttachmentAccess
	}) (*attachmentOutput, error) {
		req := from(ctx, in.Selection)
		list, err := svc.Attachments(ctx, req.visit, in.Body)
		if err != nil {
			return nil, failure(ctx, req, err)
		}
		return &attachmentOutput{Body: platformhttp.Data(list)}, nil
	})
	huma.Register(api, op("downloadOrderAttachmentForBuyer", "POST", "/attachments/file"), func(ctx context.Context, in *struct {
		Selection
		Body account.AttachmentFile
	}) (*huma.StreamResponse, error) {
		req := from(ctx, in.Selection)
		f, data, err := svc.Attachment(ctx, req.visit, in.Body)
		if errors.Is(err, downloads.ErrDenied) {
			err = account.ErrNoOrder
		}
		if err != nil {
			return nil, failure(ctx, req, err)
		}
		return &huma.StreamResponse{Body: func(c huma.Context) {
			c.SetHeader("Cache-Control", "private, no-store")
			c.SetHeader("Content-Type", "application/octet-stream")
			c.SetHeader("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": f.DownloadName()}))
			c.SetHeader("Content-Security-Policy", "default-src 'none'; sandbox")
			c.SetHeader("X-Content-Type-Options", "nosniff")
			defer data.Close()
			c.SetHeader("Content-Length", strconv.Itoa(int(f.Bytes)))
			if _, e := io.CopyN(c.BodyWriter(), data, int64(f.Bytes)); e != nil {
				logger.WarnContext(ctx, "attachment download interrupted")
			}
		}}, nil
	})
	type purchaseOutput struct {
		Body platformhttp.Envelope[[]account.PurchaseFile]
	}
	huma.Register(api, op("listPurchasedFiles", "POST", "/downloads"), func(ctx context.Context, in *struct {
		Selection
		Body account.DownloadRequest
	}) (*purchaseOutput, error) {
		req := from(ctx, in.Selection)
		files, err := svc.Downloads(ctx, req.visit, in.Body)
		if err != nil {
			if r := codeRefused(err); r != nil {
				return nil, r
			}
			return nil, failure(ctx, req, err)
		}
		return &purchaseOutput{Body: platformhttp.Data(files)}, nil
	})
	huma.Register(api, huma.Operation{OperationID: "downloadPurchase", Method: "POST", Path: "/api/storefront/v1/downloads", MaxBodyBytes: 2048}, func(ctx context.Context, in *struct {
		Selection
		Body struct {
			Grant   string `json:"grant" format:"uuid"`
			Attempt string `json:"attempt" format:"uuid"`
			Proof   string `json:"proof" maxLength:"120"`
		}
	}) (*huma.StreamResponse, error) {
		req := from(ctx, in.Selection)
		f, err := svc.OpenDownload(ctx, req.visit, in.Body.Grant, in.Body.Proof, in.Body.Attempt)
		if errors.Is(err, downloads.ErrDenied) {
			return nil, huma.Error404NotFound("This download is unavailable.")
		}
		if err != nil {
			return nil, failure(ctx, req, err)
		}
		return &huma.StreamResponse{Body: func(c huma.Context) {
			c.SetHeader("Cache-Control", "private, no-store")
			c.SetHeader("Content-Type", "application/octet-stream")
			c.SetHeader("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": f.Name}))
			c.SetHeader("Content-Length", strconv.Itoa(int(f.Size)))
			c.SetHeader("Content-Security-Policy", "default-src 'none'; sandbox")
			c.SetHeader("X-Content-Type-Options", "nosniff")
			if _, e := f.WriteTo(c.BodyWriter()); e != nil {
				logger.WarnContext(ctx, "download interrupted")
			}
		}}, nil
	})
	huma.Register(api, op("accountSampleSession", http.MethodPost, "/sample-session"), func(ctx context.Context, in *struct {
		Selection
		Body struct{}
	}) (*stateOutput, error) {
		req := from(ctx, in.Selection)
		signIn, err := svc.SampleSession(ctx, req.visit)
		if err != nil {
			if r := codeRefused(err); r != nil {
				return nil, r
			}
			return nil, failure(ctx, req, err)
		}
		if signIn.Session != "" {
			req.signIn(signIn.Session, signIn.Expires, true, "")
			req.visit.Session = signIn.Session
		}
		return current(ctx, req, &signIn.Customer), nil
	})
	huma.Register(api, op("accountSignInCode", http.MethodPost, "/code"), func(ctx context.Context, in *codeInput) (*codeOutput, error) {
		req := from(ctx, in.Selection)
		c, err := svc.SendCode(ctx, req.visit, strings.TrimSpace(in.Body.Email))
		if err != nil {
			if r := codeRefused(err); r != nil {
				return nil, r
			}
			return nil, failure(ctx, req, err)
		}
		return sent(c), nil
	})
	huma.Register(api, op("accountSignIn", http.MethodPost, "/sign-in"), func(ctx context.Context, in *signInInput) (*stateOutput, error) {
		req := from(ctx, in.Selection)
		signIn, err := svc.SignIn(ctx, req.visit, strings.TrimSpace(in.Body.Email), in.Body.Code)
		if err != nil {
			if r := codeRefused(err); r != nil {
				return nil, r
			}
			return nil, failure(ctx, req, err)
		}
		// A code sign-in lasts the session's 14 days in this browser.
		req.signIn(signIn.Session, signIn.Expires, true, signIn.CartToken)
		req.visit.Session = signIn.Session
		return current(ctx, req, &signIn.Customer), nil
	})
	huma.Register(api, op("accountEmailCode", http.MethodPost, "/email/code"), func(ctx context.Context, in *codeInput) (*codeOutput, error) {
		req := from(ctx, in.Selection)
		c, err := svc.SendEmailCode(ctx, req.visit, strings.TrimSpace(in.Body.Email))
		if err != nil {
			if r := codeRefused(err); r != nil {
				return nil, r
			}
			return nil, failure(ctx, req, err)
		}
		return sent(c), nil
	})
	huma.Register(api, op("accountEmailChange", http.MethodPost, "/email"), func(ctx context.Context, in *signInInput) (*stateOutput, error) {
		req := from(ctx, in.Selection)
		customer, err := svc.ChangeEmail(ctx, req.visit, strings.TrimSpace(in.Body.Email), in.Body.Code)
		if err != nil {
			if r := codeRefused(err); r != nil {
				return nil, r
			}
			return nil, failure(ctx, req, err)
		}
		if customer == nil {
			req.signOut()
		}
		return current(ctx, req, customer), nil
	})
	huma.Register(api, op("accountLogout", http.MethodPost, "/logout"), func(ctx context.Context, _ *struct{}) (*stateOutput, error) {
		req := from(ctx, Selection{})
		if err := svc.Logout(ctx, req.visit); err != nil {
			// The browser is signed out either way; the session ends when it expires.
			logger.WarnContext(ctx, "customer logout did not reach the store")
		}
		req.signOut()
		return current(ctx, req, nil), nil
	})
	huma.Register(api, op("getAccountOrders", http.MethodGet, "/orders"), func(ctx context.Context, in *ordersInput) (*ordersOutput, error) {
		req := from(ctx, in.Selection)
		list, err := svc.Orders(ctx, req.visit, in.Page)
		if err != nil {
			return nil, failure(ctx, req, err)
		}
		return &ordersOutput{Body: platformhttp.Data(*list)}, nil
	})
	huma.Register(api, op("getAccountOrder", http.MethodGet, "/orders/{id}"), func(ctx context.Context, in *orderInput) (*orderOutput, error) {
		req := from(ctx, in.Selection)
		order, err := svc.Order(ctx, req.visit, in.ID)
		if err != nil {
			return nil, failure(ctx, req, err)
		}
		return &orderOutput{Body: platformhttp.Data(*order)}, nil
	})
	huma.Register(api, op("requestAccountOrderService", http.MethodPost, "/orders/{id}/requests"), func(ctx context.Context, in *requestInput) (*orderOutput, error) {
		req := from(ctx, in.Selection)
		order, err := svc.RequestService(ctx, req.visit, in.ID, in.Body.Kind, strings.TrimSpace(in.Body.Reason), in.Body.IdempotencyKey)
		if err != nil {
			var e *storeapi.Error
			if errors.As(err, &e) && e.Status >= 400 && e.Status < 500 && e.Status != http.StatusUnauthorized && e.Status != http.StatusTooManyRequests {
				return nil, platformhttp.NewHumaError(http.StatusBadRequest, "invalid_request", message(e, "This request can't be made for this order."))
			}
			return nil, failure(ctx, req, err)
		}
		return &orderOutput{Body: platformhttp.Data(*order)}, nil
	})
	huma.Register(api, op("getAccountFields", http.MethodGet, "/fields"), func(ctx context.Context, in *Selection) (*fieldsOutput, error) {
		req := from(ctx, *in)
		fields, err := svc.Fields(ctx, req.visit)
		if err != nil {
			return nil, failure(ctx, req, err)
		}
		return &fieldsOutput{Body: platformhttp.Data(fieldsData{Fields: fields})}, nil
	})
	huma.Register(api, op("getAccountWishlist", http.MethodGet, "/wishlist"), func(ctx context.Context, in *Selection) (*wishlistOutput, error) {
		req := from(ctx, *in)
		list, err := svc.Wishlist(ctx, req.visit)
		if err != nil {
			return nil, failure(ctx, req, err)
		}
		return &wishlistOutput{Body: platformhttp.Data(*list)}, nil
	})
	huma.Register(api, op("getAccountAddresses", http.MethodGet, "/addresses"), func(ctx context.Context, in *Selection) (*addressesOutput, error) {
		req := from(ctx, *in)
		addresses, err := svc.Addresses(ctx, req.visit)
		if err != nil {
			return nil, failure(ctx, req, err)
		}
		return &addressesOutput{Body: platformhttp.Data(*addresses)}, nil
	})
	huma.Register(api, op("saveAccountAddress", http.MethodPut, "/addresses/{type}"), func(ctx context.Context, in *addressInput) (*addressesOutput, error) {
		req := from(ctx, in.Selection)
		b := in.Body
		trim := strings.TrimSpace
		addresses, err := svc.SaveAddress(ctx, req.visit, in.Type, storeapi.CustomerAddress{FirstName: trim(b.FirstName), LastName: trim(b.LastName), Company: trim(b.Company),
			Address1: trim(b.Address1), Address2: trim(b.Address2), City: trim(b.City), State: trim(b.State), Postcode: trim(b.Postcode), Country: trim(b.Country),
			Phone: trim(b.Phone), Email: trim(b.Email)})
		if err != nil {
			if r := refused(err, "invalid_address", http.StatusBadRequest); r != nil {
				return nil, r
			}
			return nil, failure(ctx, req, err)
		}
		return &addressesOutput{Body: platformhttp.Data(*addresses)}, nil
	})
	huma.Register(api, op("saveAccountProfile", http.MethodPut, "/profile"), func(ctx context.Context, in *profileInput) (*stateOutput, error) {
		req := from(ctx, in.Selection)
		b := in.Body
		saved, err := svc.SaveProfile(ctx, req.visit, storeapi.ProfileRequest{FirstName: strings.TrimSpace(b.FirstName), LastName: strings.TrimSpace(b.LastName),
			DisplayName: strings.TrimSpace(b.DisplayName)})
		if err != nil {
			if r := refused(err, "invalid_profile", http.StatusBadRequest); r != nil {
				return nil, r
			}
			return nil, failure(ctx, req, err)
		}
		return current(ctx, req, saved), nil
	})
}

// message is the refusal's message, or fallback when it has none.
func message(e *storeapi.Error, fallback string) string {
	if e.Message != "" {
		return e.Message
	}
	return fallback
}

func errorKind(err error) string {
	if errors.Is(err, context.DeadlineExceeded) {
		return "timeout"
	}
	return "transport"
}
