package stores

import (
	"context"
	"errors"
	"net/http"

	"github.com/danielgtaylor/huma/v2"

	"tabcommerce.io/api/internal/http/identity"
	"tabcommerce.io/api/internal/modules/stores"
	platformhttp "tabcommerce.io/platform/http"
)

// StorefrontPassword is who may enter the storefront (storefront-password.md). The password is
// shared with visitors, so it is shown; version identifies the current access token.
type StorefrontPassword struct {
	OrderEmail *orderEmailCheck `json:"order_email,omitempty" doc:"Order email readiness before opening. Included on GET."`
	CanDisable *bool            `json:"can_disable,omitempty" doc:"Whether the store can open to the public. Included on GET."`
	Enabled    bool             `json:"enabled" doc:"Visitors must enter the password"`
	Password   string           `json:"password"`
	Message    string           `json:"message" doc:"Shown to visitors on the password page"`
	Version    string           `json:"version"`
}
type passwordOutput struct {
	CacheControl string `header:"Cache-Control"`
	Body         platformhttp.Envelope[StorefrontPassword]
}
type passwordInput struct {
	Body struct {
		AcknowledgedOrderEmailReason string `json:"acknowledged_order_email_reason,omitempty" maxLength:"64"`
		Enabled                      bool   `json:"enabled"`
		Password                     string `json:"password" minLength:"1" maxLength:"100"`
		Message                      string `json:"message" maxLength:"500"`
		Version                      string `json:"expected_version" minLength:"1" maxLength:"64"`
	}
}

func (h *Handler) registerPassword(api huma.API) {
	huma.Register(api, huma.Operation{OperationID: "getStorePassword", Method: http.MethodGet, Path: "/api/v1/store/password", Summary: "Read the storefront password", Tags: []string{"stores"}}, h.password)
	huma.Register(api, huma.Operation{OperationID: "saveStorePassword", Method: http.MethodPut, Path: "/api/v1/store/password", Summary: "Turn the storefront password on or off, or change it", Tags: []string{"stores"}, Errors: []int{401, 402, 403, 409, 422, 503}}, h.savePassword)
}

func passwordResult(p stores.Password, err error) (*passwordOutput, error) {
	switch {
	case errors.Is(err, stores.ErrPasswordSubscription):
		return nil, platformhttp.NewHumaError(http.StatusPaymentRequired, "subscription_required", err.Error())
	case errors.Is(err, stores.ErrOrderEmailAcknowledgement):
		return nil, platformhttp.NewHumaError(409, "order_email_acknowledgement_required", err.Error())
	case errors.Is(err, stores.ErrPasswordChanged):
		return nil, platformhttp.NewHumaError(409, "password_changed", err.Error())
	case errors.Is(err, stores.ErrInvalidPassword):
		return nil, platformhttp.NewHumaError(422, "invalid_password", err.Error())
	case err != nil:
		return nil, mapError(err)
	}
	var check *orderEmailCheck
	if p.OrderEmail != nil {
		v := toOrderEmail(*p.OrderEmail)
		check = &v
	}
	return &passwordOutput{CacheControl: "private, no-store", Body: platformhttp.Data(StorefrontPassword{OrderEmail: check, Enabled: p.Enabled, Password: p.Password, Message: p.Message, Version: p.Version, CanDisable: p.CanDisable})}, nil
}

func (h *Handler) password(ctx context.Context, _ *struct{}) (*passwordOutput, error) {
	id, err := identity.Store(ctx)
	if err != nil {
		return nil, err
	}
	return passwordResult(h.stores.Password(ctx, id))
}

func (h *Handler) savePassword(ctx context.Context, in *passwordInput) (*passwordOutput, error) {
	actor, err := identity.Actor(ctx)
	if err != nil {
		return nil, err
	}
	b := in.Body
	return passwordResult(h.stores.SavePassword(ctx, actor, stores.PasswordInput{AcknowledgedOrderEmailReason: b.AcknowledgedOrderEmailReason, Enabled: b.Enabled, Password: b.Password, Message: b.Message, Version: b.Version}))
}
