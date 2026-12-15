package account

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"net/http"
	"reflect"
	"strconv"
	"time"

	"github.com/danielgtaylor/huma/v2"
	"github.com/google/uuid"

	"tabcommerce.io/api/internal/http/identity"
	"tabcommerce.io/api/internal/modules/accounts"
	"tabcommerce.io/platform/clientip"
	platformhttp "tabcommerce.io/platform/http"
)

// Sign-in attempts allowed per SignInWindow, per process: from one client
// address, and for one account email whether or not it exists. The account's
// progressive lock in PostgreSQL also applies across API replicas.
const (
	SignInsPerClient  = 30
	SignInsPerAccount = 10
	SignInWindow      = 10 * time.Minute
)

type Handler struct {
	mailLimit      platformhttp.WindowLimiter
	signInClients  *platformhttp.WindowLimiter
	signInAccounts *platformhttp.WindowLimiter
	clientIP       clientip.Resolver
	accounts       *accounts.Service
	secureCookies  bool
}

func NewHandler(svc *accounts.Service, secureCookies bool) *Handler {
	return &Handler{accounts: svc, secureCookies: secureCookies,
		mailLimit:      platformhttp.WindowLimiter{Limit: 20, Window: 10 * time.Minute, MaxKeys: 4096},
		signInClients:  &platformhttp.WindowLimiter{Limit: SignInsPerClient, Window: SignInWindow},
		signInAccounts: &platformhttp.WindowLimiter{Limit: SignInsPerAccount, Window: SignInWindow},
	}
}

var errSignInThrottled = platformhttp.NewHumaError(http.StatusTooManyRequests, "sign_in_throttled", "Too many sign-in attempts; try again in a few minutes")

// signInClientLimit bounds sign-in attempts per client address before the
// body is read; the per-account limit needs the email and runs in signIn.
func (h *Handler) signInClientLimit(ctx huma.Context, next func(huma.Context)) {
	if !h.signInClients.Allow(platformhttp.ClientKey(ctx, h.clientIP), time.Now()) {
		ctx.SetHeader("Retry-After", "60")
		ctx.SetHeader("Content-Type", "application/json")
		ctx.SetStatus(http.StatusTooManyRequests)
		_ = json.NewEncoder(ctx.BodyWriter()).Encode(errSignInThrottled)
		return
	}
	next(ctx)
}

type User struct {
	SupportScope  string    `json:"support_scope,omitempty" enum:"view,edit" doc:"Only for an approved Merqa support session. Name identifies the support staff member."`
	EmailVerified bool      `json:"email_verified"`
	ID            uuid.UUID `json:"id"`
	Email         string    `json:"email"`
	Name          string    `json:"name"`
	Locale        *string   `json:"locale" nullable:"true" enum:"en,es,fr,de,zh-CN" doc:"The Admin interface language the member chose; null follows the browser."`
}

func toUser(u accounts.User) User {
	out := User{ID: u.ID, Email: u.Email, Name: u.Name, EmailVerified: u.EmailVerified}
	if u.Locale != "" {
		out.Locale = &u.Locale
	}
	return out
}

type updateAccountInput struct {
	Body struct {
		Locale string `json:"locale" enum:"auto,en,es,fr,de,zh-CN" doc:"The Admin interface language; auto follows the browser."`
	}
}

type userOutput struct {
	CacheControl string `header:"Cache-Control"`
	Body         platformhttp.Envelope[User]
}

// Authentication is the result of signing up, signing in or entering an
// emailed code: either a session (cookie) or a code to enter next.
type Authentication struct {
	VerificationRequired bool `json:"verification_required" doc:"A 6-digit code was emailed; submit it to verify-email to sign in. No session was started."`
	User                 User `json:"user"`
}

type sessionOutput struct {
	Status       int
	CacheControl string       `header:"Cache-Control"`
	SetCookie    *http.Cookie `header:"Set-Cookie"`
	Body         platformhttp.Envelope[Authentication]
}

type signOutOutput struct {
	SetCookie http.Cookie `header:"Set-Cookie"`
}

type signUpInput struct {
	Body struct {
		SetupToken      string `json:"setup_token,omitempty" maxLength:"4096"`
		InvitationToken string `json:"invitation_token,omitempty" maxLength:"64" doc:"A pending team invitation sent to this email. It admits the invited person to an instance whose registration is closed."`
		Name            string `json:"name" minLength:"1" maxLength:"100"`
		Email           string `json:"email" format:"email" maxLength:"254"`
		Password        string `json:"password" minLength:"10" maxLength:"128" doc:"At least 10 characters"`
	}
}

type signInInput struct {
	Body struct {
		Email    string `json:"email" maxLength:"254"`
		Password string `json:"password" minLength:"1" maxLength:"128"`
	}
}

type Instance struct {
	AccountEmailEnabled bool   `json:"account_email_enabled"`
	Registration        string `json:"registration" enum:"open,setup,closed"`
	MultiStore          bool   `json:"multi_store"`
}
type instanceOutput struct {
	Body platformhttp.Envelope[Instance]
}

func (h *Handler) instance(ctx context.Context, _ *struct{}) (*instanceOutput, error) {
	info, err := h.accounts.Instance(ctx)
	if err != nil {
		return nil, err
	}
	return &instanceOutput{Body: platformhttp.Data(Instance{Registration: info.Registration, MultiStore: info.MultiStore, AccountEmailEnabled: info.AccountEmailEnabled})}, nil
}
func (h *Handler) Register(api huma.API) {
	h.registerEmail(api)
	huma.Register(api, huma.Operation{OperationID: "getInstance", Method: http.MethodGet, Path: "/api/v1/instance", Summary: "Instance registration and store policy", Tags: []string{"account"}}, h.instance)
	huma.Register(api, huma.Operation{
		OperationID: "getAccount", Method: http.MethodGet, Path: "/api/v1/account",
		Summary: "The signed-in user", Tags: []string{"account"}, Errors: []int{http.StatusUnauthorized},
	}, h.get)
	huma.Register(api, huma.Operation{
		OperationID: "updateAccount", Method: http.MethodPatch, Path: "/api/v1/account",
		Summary: "Change the signed-in user's preferences", Tags: []string{"account"}, Errors: []int{http.StatusUnauthorized},
	}, h.update)
	huma.Register(api, huma.Operation{
		OperationID: "signUp", Method: http.MethodPost, Path: "/api/v1/account/sign-up",
		Summary:     "Create an account",
		Description: "201 signs in. With account email configured it returns 202 instead: no session, and a 6-digit code is emailed for verify-email. Supply the setup token for the first owner or a pending invitation token for the invited email address.",
		Tags:        []string{"account"}, DefaultStatus: http.StatusCreated,
		Responses: map[string]*huma.Response{"202": {
			Description: "Email verification required. No session cookie is issued.",
			Content:     map[string]*huma.MediaType{"application/json": {Schema: huma.SchemaFromType(api.OpenAPI().Components.Schemas, reflect.TypeOf(platformhttp.Envelope[Authentication]{}))}},
		}},
		Errors: []int{http.StatusConflict, http.StatusForbidden, http.StatusTooManyRequests, http.StatusServiceUnavailable},
		Middlewares: huma.Middlewares{h.mailLimitMiddleware(api), func(ctx huma.Context, next func(huma.Context)) {
			if err := h.accounts.AdmitSignupAddress(ctx.Context(), platformhttp.ClientKey(ctx, h.clientIP)); err != nil {
				var window interface{ RetryAt() time.Time }
				if errors.As(err, &window) {
					wait := max(1, int(math.Ceil(time.Until(window.RetryAt()).Seconds())))
					ctx.SetHeader("Retry-After", strconv.Itoa(wait))
					platformhttp.WriteEnvelope(ctx, platformhttp.NewHumaError(429, "account_email_throttled", accounts.ErrAccountMailRate.Error(), platformhttp.ErrorDetail{Message: "Wait before retrying.", Details: map[string]any{"retry_after": wait}}))
				} else {
					platformhttp.WriteEnvelope(ctx, mapError(err))
				}
				return
			}
			next(ctx)
		}},
	}, h.signUp)
	huma.Register(api, huma.Operation{
		OperationID: "signIn", Method: http.MethodPost, Path: "/api/v1/account/sign-in",
		Summary:     "Sign in with email and password",
		Description: "Sets the session cookie. An account whose email is not verified gets 202 with a new emailed code instead of a session. After five consecutive failures the account waits longer before each further attempt counts (up to 15 minutes); meanwhile it answers 401 invalid_credentials exactly like an unknown email. Attempts are limited per client address and per email (429 sign_in_throttled).",
		Tags:        []string{"account"}, Errors: []int{http.StatusUnauthorized, http.StatusTooManyRequests},
		Middlewares: huma.Middlewares{h.signInClientLimit},
	}, h.signIn)
	huma.Register(api, huma.Operation{
		OperationID: "signOut", Method: http.MethodPost, Path: "/api/v1/account/sign-out",
		Summary: "End this session", Tags: []string{"account"}, DefaultStatus: http.StatusNoContent,
	}, h.signOut)
}

func (h *Handler) get(ctx context.Context, _ *struct{}) (*userOutput, error) {
	if a, ok := identity.Support(ctx); ok {
		return &userOutput{CacheControl: "private, no-store", Body: platformhttp.Data(User{SupportScope: a.SupportScope, Name: a.SupportName, Email: accounts.SupportSubject})}, nil
	}
	userID, err := identity.User(ctx)
	if err != nil {
		return nil, err
	}
	user, err := h.accounts.User(ctx, userID)
	if err != nil {
		return nil, mapError(err)
	}
	return &userOutput{CacheControl: "private, no-store", Body: platformhttp.Data(toUser(user))}, nil
}

func (h *Handler) update(ctx context.Context, in *updateAccountInput) (*userOutput, error) {
	userID, err := identity.User(ctx)
	if err != nil {
		return nil, err
	}
	locale := in.Body.Locale
	if locale == "auto" {
		locale = ""
	}
	user, err := h.accounts.SetLocale(ctx, userID, locale)
	if err != nil {
		return nil, mapError(err)
	}
	return &userOutput{CacheControl: "private, no-store", Body: platformhttp.Data(toUser(user))}, nil
}

func (h *Handler) signUp(ctx context.Context, in *signUpInput) (*sessionOutput, error) {
	var user accounts.User
	var session accounts.Session
	var err error
	if in.Body.InvitationToken != "" {
		user, session, err = h.accounts.SignUpInvited(ctx, in.Body.Name, in.Body.Email, in.Body.Password, in.Body.InvitationToken)
	} else {
		user, session, err = h.accounts.SignUp(ctx, in.Body.Name, in.Body.Email, in.Body.Password, in.Body.SetupToken)
	}
	if err != nil {
		return nil, mapError(err)
	}
	return h.session(http.StatusCreated, user, session), nil
}

func (h *Handler) signIn(ctx context.Context, in *signInInput) (*sessionOutput, error) {
	if !h.signInAccounts.Allow(accounts.NormalizeEmail(in.Body.Email), time.Now()) {
		return nil, errSignInThrottled
	}
	user, session, err := h.accounts.SignIn(ctx, in.Body.Email, in.Body.Password)
	if err != nil {
		return nil, mapError(err)
	}
	return h.session(http.StatusOK, user, session), nil
}

func (h *Handler) signOut(ctx context.Context, _ *struct{}) (*signOutOutput, error) {
	if token, ok := identity.Session(ctx); ok {
		if err := h.accounts.SignOut(ctx, token); err != nil {
			return nil, err
		}
	}
	return &signOutOutput{SetCookie: identity.SessionCookie("", time.Time{}, h.secureCookies)}, nil
}

// session answers with the session cookie, or 202 and no cookie when the
// service started none because the email still needs its code.
func (h *Handler) session(status int, user accounts.User, session accounts.Session) *sessionOutput {
	out := &sessionOutput{Status: status, CacheControl: "private, no-store"}
	if session.Token == "" {
		out.Status = http.StatusAccepted
		out.Body = platformhttp.Data(Authentication{VerificationRequired: true, User: toUser(user)})
		return out
	}
	cookie := identity.SessionCookie(session.Token, session.ExpiresAt, h.secureCookies)
	out.SetCookie = &cookie
	out.Body = platformhttp.Data(Authentication{User: toUser(user)})
	return out
}

func mapError(err error) error {
	switch {
	case errors.Is(err, accounts.ErrAccountCode):
		return platformhttp.NewHumaError(400, "account_code_invalid", err.Error())
	case errors.Is(err, accounts.ErrPassword):
		return platformhttp.NewHumaError(422, "invalid_password", err.Error())
	case errors.Is(err, accounts.ErrAccountMail):
		return platformhttp.NewHumaError(503, "account_email_unavailable", err.Error())
	case errors.Is(err, accounts.ErrAccountMailRate):
		return platformhttp.NewHumaError(429, "account_email_throttled", err.Error())
	case errors.Is(err, accounts.ErrSetupTokenUnconfigured):
		return platformhttp.NewHumaError(http.StatusForbidden, "setup_token_unconfigured", err.Error())
	case errors.Is(err, accounts.ErrSetupTokenInvalid):
		return platformhttp.NewHumaError(http.StatusForbidden, "setup_token_invalid", err.Error())
	case errors.Is(err, accounts.ErrRegistrationClosed):
		return platformhttp.NewHumaError(http.StatusForbidden, "registration_closed", err.Error())
	case errors.Is(err, accounts.ErrEmailTaken):
		return platformhttp.NewHumaError(http.StatusConflict, "email_taken", err.Error(),
			platformhttp.ErrorDetail{Field: "body.email", Message: err.Error()})
	case errors.Is(err, accounts.ErrInvalidCredentials):
		return platformhttp.NewHumaError(http.StatusUnauthorized, "invalid_credentials", err.Error())
	case errors.Is(err, accounts.ErrUnsupportedLocale):
		return platformhttp.NewHumaError(422, "unsupported_locale", err.Error())
	case errors.Is(err, accounts.ErrNoSession):
		return platformhttp.NewHumaError(http.StatusUnauthorized, "unauthenticated", "sign in first")
	}
	return err
}
