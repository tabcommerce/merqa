package stores

import (
	"context"
	"errors"

	"github.com/google/uuid"
	"tabcommerce.io/api/internal/modules/notifications"
	"tabcommerce.io/api/internal/persistence/postgres/sqlc"
	"tabcommerce.io/platform/sealedbox"
)

// LaunchCheck is one platform diagnostic of the store's readiness to sell.
type LaunchCheck struct {
	Reason  string `json:"reason,omitempty"`
	Code    string `json:"code"`
	Status  string `json:"status"`
	Message string `json:"message"`
}

var ErrOrderEmailAcknowledgement = errors.New("Review and acknowledge the current order email warning before opening the storefront")

// OrderEmailCheck supplies the same launch item for the store setup, the readiness scan and the
// opening of the storefront, including its transaction-local recheck.
func OrderEmailCheck(ctx context.Context, q *sqlc.Queries, key *sealedbox.PrivateKey, store uuid.UUID) LaunchCheck {
	reason := notifications.OrderEmailReadiness(ctx, q, key, store)
	check := LaunchCheck{Code: "order_email", Status: "warning", Reason: string(reason)}
	switch reason {
	case notifications.Ready:
		return LaunchCheck{Code: "order_email", Status: "pass", Message: "The order email provider is verified."}
	case notifications.ManagedPending:
		check.Message = "Order emails are paused until the host has verified the sending domain."
	case notifications.NoProvider:
		check.Message = "Order emails cannot be sent. Configure and test an email provider in Settings > Notifications."
	case notifications.ProviderUnverified:
		check.Message = "Order emails cannot be sent until a test email verifies the current provider settings."
	default:
		check.Message = "Order email provider readiness could not be checked. Review Settings > Notifications."
	}
	return check
}

// LaunchChecks are the platform's own readiness checks of the store, as the readiness scan reports them.
func (s *Service) LaunchChecks(ctx context.Context, store uuid.UUID) []LaunchCheck {
	return []LaunchCheck{OrderEmailCheck(ctx, sqlc.New(s.deps.DB), s.deps.AdminKey, store)}
}
