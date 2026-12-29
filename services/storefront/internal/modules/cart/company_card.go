package cart

import (
	"math/big"
	"strconv"

	"tabcommerce.io/domain/commerce/business"
	"tabcommerce.io/storefront/internal/modules/orders"
	"tabcommerce.io/storefront/internal/persistence/postgres/sqlc"
	"tabcommerce.io/storefront/internal/storeapi"
)

// A stale page can have the right amount for the wrong payment (a 50% split).
func confirmedInstalment(data []storeapi.KeyValue, part string, amount int64) bool {
	var stage, due bool
	for _, entry := range data {
		switch entry.Key {
		case "payment_part":
			if stage || entry.Value != part {
				return false
			}
			stage = true
		case "amount_due":
			if due || entry.Value != strconv.FormatInt(amount, 10) {
				return false
			}
			due = true
		}
	}
	return stage && due
}

func instalment(o sqlc.CheckoutPayableRow) (deposit, balance int64) {
	p := business.Snapshot(o.BusinessPurchase)
	if p == nil || p.Review || p.Terms <= 0 || p.DepositPercent <= 0 || p.DepositPercent >= 100 {
		return 0, 0
	}
	scale := int(o.PriceDecimals)
	deposit, balance = orders.Minor(p.DepositAmount, scale), orders.Minor(p.BalanceAmount, scale)
	if deposit <= 0 || balance <= 0 || orders.Minor(o.TotalAmount, scale)-deposit != balance || p.DepositReceived != (o.PaymentPart == "balance") {
		return 0, 0
	}
	return deposit, balance
}

// Split the already rounded components in a stable order. Successive
// differences of cumulative shares make both receipts add up exactly,
// including when a single cent must be assigned to just one of the two.
func splitInstalment(parts []*amount, total, deposit int64, balance bool) {
	var sum, prior int64
	for _, p := range parts {
		sum += p.minor
		v := new(big.Int).Mul(big.NewInt(sum), big.NewInt(deposit))
		allocated := v.Quo(v, big.NewInt(total)).Int64()
		share := allocated - prior
		prior = allocated
		if balance {
			p.minor -= share
		} else {
			p.minor = share
		}
	}
}
