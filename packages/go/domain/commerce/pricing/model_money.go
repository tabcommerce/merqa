package pricing

import (
	"errors"
	"math"
	"math/big"
	"regexp"
)

// MoneyPair freezes the units used at checkout. Rate is the number of
// transaction currency units per shop unit, expressed as an exact decimal.
type MoneyPair struct {
	Currency, ShopCurrency string
	Decimals, ShopDecimals int
	Rate                   string
}

var decimalRate = regexp.MustCompile(`^[0-9]{1,20}(\.[0-9]{1,12})?$`)
var ErrMoneyPair = errors.New("invalid order currency or conversion rate")

// RefundMinor rounds the cumulative amount half up once, so splitting a
// refund never creates or loses a shop minor unit. A sale uses prior == 0.
func (p MoneyPair) RefundMinor(prior, amount int64) (int64, error) {
	if len(p.Currency) != 3 || len(p.ShopCurrency) != 3 || p.Decimals < 0 || p.Decimals > 6 || p.ShopDecimals < 0 || p.ShopDecimals > 6 || !decimalRate.MatchString(p.Rate) || prior < 0 || amount < 0 || prior > math.MaxInt64-amount {
		return 0, ErrMoneyPair
	}
	rate, ok := new(big.Rat).SetString(p.Rate)
	if !ok || rate.Sign() <= 0 || p.Currency == p.ShopCurrency && rate.Cmp(big.NewRat(1, 1)) != 0 {
		return 0, ErrMoneyPair
	}
	power := func(d int) *big.Int { return new(big.Int).Exp(big.NewInt(10), big.NewInt(int64(d)), nil) }
	factor := new(big.Rat).SetFrac(power(p.ShopDecimals), power(p.Decimals))
	factor.Quo(factor, rate)
	convert := func(n int64) *big.Int {
		v := new(big.Rat).Mul(big.NewRat(n, 1), factor)
		v.Add(v, big.NewRat(1, 2))
		return new(big.Int).Quo(v.Num(), v.Denom())
	}
	total := convert(prior + amount)
	if !total.IsInt64() {
		return 0, ErrMoneyPair
	}
	return total.Sub(total, convert(prior)).Int64(), nil
}
