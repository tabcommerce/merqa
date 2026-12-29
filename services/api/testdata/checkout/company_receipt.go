package checkout

import (
	"context"
	"net/http"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	routes "tabcommerce.io/api/internal/http/routes/paymentledger"
	"tabcommerce.io/api/internal/modules/paymentledger"
	"tabcommerce.io/platform/payments"
)

// ReceiptComparison uses the merchant's receipt view, as the order workspace does.
func ReceiptComparison(ctx context.Context, db *pgxpool.Pool, store, id uuid.UUID) (string, error) {
	result, err := (paymentledger.ReceiptReader{DB: db}).Compare(ctx, store, id)
	return result.Result, err
}

func ReturnReceipt(ctx context.Context, db *pgxpool.Pool, store, id, command uuid.UUID, lines map[string]paymentledger.Allocation) error {
	_, err := paymentledger.ClaimRefund(ctx, db, paymentledger.RefundRequest{Store: store, Actor: store, Command: command, Receipt: id, Currency: "USD", Lines: lines, ExternalReference: "re_" + command.String()})
	return err
}

type Allocation = paymentledger.Allocation

func RecheckHandler(db *pgxpool.Pool) http.Handler {
	return routes.RefundRecheck(db, func(context.Context, payments.Merchant) (paymentledger.RefundProvider, error) {
		return nil, payments.ErrInvalid
	})
}
