package publicapi

import (
	"context"
	"errors"

	"github.com/danielgtaylor/huma/v2"

	"tabcommerce.io/api/internal/adminerr"
	"tabcommerce.io/api/internal/modules/subscriptions"
	platformhttp "tabcommerce.io/platform/http"
)

// WithSubscriptions wires the store's newsletter consent reads for the subscriptions.read scope.
func (h *Handler) WithSubscriptions(s *subscriptions.Service) *Handler {
	h.subscriptions = s
	return h
}

func (h *Handler) registerSubscriptions(api huma.API) {
	huma.Register(api, h.operation("integrationGetSubscription", "GET", "/subscriptions/{subscription_id}", "subscriptions.read", "Read a newsletter subscription and its consent times"), h.getSubscription)
}

type subscriptionPath struct {
	ID int64 `path:"subscription_id" minimum:"1"`
}
type subscriptionOutput struct {
	Body platformhttp.Envelope[subscriptions.Subscription]
}

func (h *Handler) getSubscription(ctx context.Context, in *subscriptionPath) (*subscriptionOutput, error) {
	if h.subscriptions == nil {
		return nil, platformhttp.NewHumaError(503, "subscriptions_unavailable", "newsletter subscriptions are not available on this platform")
	}
	sub, err := h.subscriptions.Get(ctx, admission(ctx).StoreID, in.ID)
	var native *adminerr.Error
	if errors.As(err, &native) && native.Status == 404 {
		return nil, platformhttp.NewHumaError(404, "subscription_not_found", "the newsletter subscription does not exist")
	}
	if err != nil {
		return nil, mapError(err)
	}
	return &subscriptionOutput{Body: platformhttp.Data(sub)}, nil
}
