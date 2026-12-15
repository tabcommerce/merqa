package pricing

import (
	"errors"
	"time"
)

// BaseOffer is the native unit price before catalog, quantity, tax or coupon
// rules. Only the issuing database's clock can establish its validity.
type BaseOffer struct {
	Price               string
	Override, OnSale    bool
	IssuedAt, ExpiresAt time.Time
}

func (o BaseOffer) ValidAt(pgTime time.Time) bool {
	return !pgTime.Before(o.IssuedAt) && pgTime.Before(o.ExpiresAt)
}

// Woo records absolute Unix seconds for both store-local sale boundaries;
// its last on-sale second is inclusive. Zero means no bound on that side.
func ResolveBaseOffer(issued time.Time, regular, sale, current string, from, through int64) (BaseOffer, error) {
	if issued.IsZero() || from < 0 || through < 0 || through > 253402300799 || from > 253402300799 || through != 0 && through < from {
		return BaseOffer{}, errors.New("invalid offer time")
	}
	// Preserve all significant digits when deciding whether an external writer
	// changed _price. Rounding to the shop's minor unit here can hide an override.
	r, re := catalogDecimal(regular, catalogAmount)
	c, ce := catalogDecimal(current, catalogAmount)
	if re != nil || ce != nil {
		return BaseOffer{}, errors.New("invalid native price")
	}
	o := BaseOffer{Price: regular, IssuedAt: issued, ExpiresAt: issued.Add(900 * time.Second)}
	o.Override = c.Cmp(r) != 0
	if sale != "" {
		s, err := catalogDecimal(sale, catalogAmount)
		if err != nil {
			return BaseOffer{}, errors.New("invalid native sale price")
		}
		o.Override = o.Override && c.Cmp(s) != 0
		truncate := func(second int64) {
			boundary := time.Unix(second, 0)
			if issued.Before(boundary) && boundary.Before(o.ExpiresAt) {
				o.ExpiresAt = boundary
			}
		}
		if from != 0 {
			truncate(from)
		}
		if through != 0 {
			truncate(through + 1)
		}
		if s.Cmp(r) < 0 && issued.Unix() >= from && (through == 0 || issued.Unix() <= through) {
			o.Price = sale
			o.OnSale = true
		}
	}
	if o.Override {
		o.Price = current
	}
	return o, nil
}
