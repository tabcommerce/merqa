package notifications

import (
	"context"
	"time"

	"github.com/danielgtaylor/huma/v2"
	"tabcommerce.io/api/internal/http/identity"
	platformhttp "tabcommerce.io/platform/http"
)

type orderEmailDeliverability struct {
	Deliverable     bool       `json:"deliverable"`
	Reason          string     `json:"reason" enum:"ready,no_provider,provider_unverified,managed_pending,provider_state_unknown"`
	FailedLast7Days int64      `json:"failed_last_7_days"`
	AwaitingRetry   int64      `json:"awaiting_retry"`
	LastDeliveredAt *time.Time `json:"last_delivered_at" nullable:"true" doc:"Last confirmed provider acceptance of an order email, in UTC."`
}

type deliverabilityOutput struct {
	CacheControl string `header:"Cache-Control"`
	Body         platformhttp.Envelope[orderEmailDeliverability]
}

func (h *Handler) deliverability(ctx context.Context, _ *struct{}) (*deliverabilityOutput, error) {
	store, err := identity.Store(ctx)
	if err != nil {
		return nil, err
	}
	out, err := h.service.OrderEmailDeliverability(ctx, store)
	if err != nil {
		return nil, platformhttp.NewHumaError(503, "notification_unavailable", "Notification service is unavailable")
	}
	return &deliverabilityOutput{CacheControl: "private, no-store", Body: platformhttp.Data(orderEmailDeliverability{
		Deliverable: out.Deliverable, Reason: string(out.Reason), FailedLast7Days: out.FailedLast7Days, AwaitingRetry: out.AwaitingRetry, LastDeliveredAt: out.LastDeliveredAt,
	})}, nil
}

func (h *Handler) registerDeliverability(api huma.API) {
	huma.Register(api, huma.Operation{OperationID: "getOrderEmailDeliverability", Method: "GET", Path: "/api/v1/notifications/order-email-deliverability", Summary: "Read store order email readiness and recent outcomes", Tags: []string{"notifications"}, Errors: []int{401, 403, 503}}, h.deliverability)
}
