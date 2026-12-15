package modules

import (
	"context"
	"errors"
	"tabcommerce.io/api/internal/modules/orders"
	"tabcommerce.io/api/internal/modules/paymentledger"
)

type orderRefundLedger struct {
	receipts paymentledger.ReceiptReader
	client   *paymentledger.AdminClient
}

func (l orderRefundLedger) Refund(ctx context.Context, r orders.LedgerRefund) (orders.LedgerRefundResult, error) {
	var out orders.LedgerRefundResult
	receipt, _, err := l.receipts.ByOrder(ctx, r.Store, r.OrderID, "", 1)
	if errors.Is(err, paymentledger.ErrReceiptNotFound) || errors.Is(err, paymentledger.ErrAmbiguousOrder) {
		return out, orders.ErrLedgerConflict
	}
	if err != nil {
		return out, err
	}
	if receipt.CheckoutID != r.CheckoutID.String() || receipt.PaymentReference != r.PaymentReference || receipt.Currency != r.Currency {
		return out, orders.ErrLedgerConflict
	}
	amount := paymentledger.OrderAmount{Minor: r.AmountMinor, Shipping: r.RefundShipping, Items: map[int64]int64{}}
	for _, line := range r.Lines {
		amount.Items[line.LineID] = int64(line.Quantity)
	}
	balance, err := l.client.Refund(ctx, paymentledger.RefundRequest{Store: r.Store, Actor: r.Actor, Command: r.Command, Receipt: receipt.ID, Currency: r.Currency, OrderAmount: &amount, Manual: r.External})
	if errors.Is(err, paymentledger.ErrRefundConflict) || balance.State == "failed" {
		return out, orders.ErrLedgerConflict
	}
	return orders.LedgerRefundResult{AmountMinor: balance.Amount, State: balance.State}, err
}
