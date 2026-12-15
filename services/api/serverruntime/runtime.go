package serverruntime

import (
	"context"
	"log/slog"

	"tabcommerce.io/api/internal/bootstrap"
	"tabcommerce.io/api/internal/http/identity"
	"tabcommerce.io/api/internal/http/routes/paymentledger"
	"tabcommerce.io/domain/platformevents"
	"tabcommerce.io/domain/reviews"
)

func NewApp(ctx context.Context, hooks ...platformevents.CustomerHook) (*bootstrap.App, error) {
	return bootstrap.NewApp(ctx, hooks...)
}

func RunPayments(ctx context.Context, logger *slog.Logger) error {
	return bootstrap.RunPayments(ctx, logger)
}

// ReviewIntake is what the Storefront of the same process hands a buyer's review and attachments to.
func ReviewIntake(a *bootstrap.App) reviews.BuyerIntake {
	return bootstrap.ReviewIntake(a.ServiceContext)
}

// AdminCookieNames are the cookies the Admin API sets. They belong to the Admin's host alone: the
// composed runtime keeps them away from the storefront.
func AdminCookieNames() []string {
	return []string{identity.CookieName, identity.SecureCookieName, paymentledger.EnrollmentCookieName}
}

func ProbePaymentRole(ctx context.Context, dsn, role, identity string) error {
	return bootstrap.ProbePaymentRole(ctx, dsn, role, identity)
}
