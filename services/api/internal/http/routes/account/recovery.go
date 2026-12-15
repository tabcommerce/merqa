package account

import (
	"context"
	"net/http"
	"strconv"
	"time"

	"github.com/danielgtaylor/huma/v2"
	"tabcommerce.io/platform/clientip"
	platformhttp "tabcommerce.io/platform/http"
)

type mailAccepted struct {
	Accepted bool `json:"accepted"`
}
type mailOutput struct {
	CacheControl string `header:"Cache-Control"`
	Body         platformhttp.Envelope[mailAccepted]
}
type emailInput struct {
	Body struct {
		Email string `json:"email" format:"email" maxLength:"254"`
	}
}
type codeInput struct {
	Body struct {
		Email string `json:"email" format:"email" maxLength:"254"`
		Code  string `json:"code" pattern:"^[0-9]{6}$" doc:"The 6-digit code from the email"`
	}
}
type resetInput struct {
	Body struct {
		Email    string `json:"email" format:"email" maxLength:"254"`
		Code     string `json:"code" pattern:"^[0-9]{6}$" doc:"The 6-digit code from the email"`
		Password string `json:"password" minLength:"10" maxLength:"128"`
	}
}

func accepted() *mailOutput {
	return &mailOutput{CacheControl: "private, no-store", Body: platformhttp.Data(mailAccepted{true})}
}

// WithClientIP sets how the client address is found behind trusted proxies
// (the zero resolver trusts loopback and reads X-Forwarded-For).
func (h *Handler) WithClientIP(resolver clientip.Resolver) *Handler {
	h.clientIP = resolver
	return h
}

// mailLimitMiddleware bounds anonymous requests that send or check account
// codes per client address. A forwarded header counts only from a trusted
// proxy; the per-account limit in PostgreSQL also applies across API replicas.
func (h *Handler) mailLimitMiddleware(api huma.API) func(huma.Context, func(huma.Context)) {
	return func(ctx huma.Context, next func(huma.Context)) {
		if !h.mailLimit.Allow(platformhttp.ClientKey(ctx, h.clientIP), time.Now()) {
			ctx.SetHeader("Retry-After", strconv.Itoa(int(h.mailLimit.Window.Seconds())))
			_ = huma.WriteErr(api, ctx, 429, "Too many account email requests; try again later")
			return
		}
		next(ctx)
	}
}

func (h *Handler) registerEmail(api huma.API) {
	op := func(id, path, summary, description string) huma.Operation {
		return huma.Operation{OperationID: id, Method: "POST", Path: "/api/v1/account/" + path, Summary: summary, Description: description, Tags: []string{"account"}, Errors: []int{400, 422, 429, 503}, Middlewares: huma.Middlewares{h.mailLimitMiddleware(api)}}
	}
	huma.Register(api, op("requestAccountRecovery", "recover", "Email a password reset code", "Answers the same for unknown addresses, throttled requests and failed deliveries."), h.recover)
	huma.Register(api, op("resetAccountPassword", "reset-password", "Reset the password with an emailed code and sign in", "Verifies the email, clears sign-in lockout and revokes every previous session before starting a new one."), h.resetPassword)
	huma.Register(api, op("requestAccountVerification", "verification", "Email a new sign-up code", "Answers the same for unknown, verified and throttled addresses and failed deliveries."), h.requestVerification)
	huma.Register(api, op("verifyAccountEmail", "verify-email", "Verify the email with an emailed code and sign in", "Five wrong codes invalidate it; codes expire after ten minutes."), h.verifyEmail)
}
func (h *Handler) recover(ctx context.Context, in *emailInput) (*mailOutput, error) {
	if e := h.accounts.RequestRecovery(ctx, in.Body.Email); e != nil {
		return nil, mapError(e)
	}
	return accepted(), nil
}
func (h *Handler) requestVerification(ctx context.Context, in *emailInput) (*mailOutput, error) {
	if e := h.accounts.RequestVerification(ctx, in.Body.Email); e != nil {
		return nil, mapError(e)
	}
	return accepted(), nil
}
func (h *Handler) resetPassword(ctx context.Context, in *resetInput) (*sessionOutput, error) {
	user, session, e := h.accounts.ResetPassword(ctx, in.Body.Email, in.Body.Code, in.Body.Password)
	if e != nil {
		return nil, mapError(e)
	}
	return h.session(http.StatusOK, user, session), nil
}
func (h *Handler) verifyEmail(ctx context.Context, in *codeInput) (*sessionOutput, error) {
	user, session, e := h.accounts.VerifyEmail(ctx, in.Body.Email, in.Body.Code)
	if e != nil {
		return nil, mapError(e)
	}
	return h.session(http.StatusOK, user, session), nil
}
