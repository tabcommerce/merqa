package pricing

import (
	"errors"
	"regexp"
	"time"

	"github.com/google/uuid"
)

// PriceFact is the comparable, clock-independent native part of a resolved
// line. No pointers to mutable mirror records. Price is before FX and options.
type PriceFact struct {
	Store                        uuid.UUID
	Source                       [32]byte
	Generation, Product, Variant int64
	ProductInputs, VariantInputs string
	Price, Currency              string
	Scale                        int
	Override                     bool `json:"price_override"`
}

var rawDigest = regexp.MustCompile(`^[0-9a-f]{64}$`)

func (f PriceFact) Valid() bool {
	return f.Store != uuid.Nil && f.Source != ([32]byte{}) && f.Generation > 0 && f.Product > 0 && f.Price != "" && f.Currency != "" && rawDigest.MatchString(f.ProductInputs) &&
		((f.Variant == 0 && f.VariantInputs == "") || (f.Variant > 0 && f.Variant != f.Product && rawDigest.MatchString(f.VariantInputs)))
}

// RecheckOwners builds the Woo-only input from trusted frozen facts. Store,
// source and time are the current verified target and database clock, never
// request fields. The issued quote's expiry already includes every boundary.
func RecheckOwners(store uuid.UUID, source [32]byte, pgNow, issued, expires time.Time, facts []PriceFact) (map[int64]string, error) {
	invalid := errors.New("price facts require a new quote")
	if len(facts) == 0 || issued.IsZero() || pgNow.Before(issued) || !pgNow.Before(expires) || expires.After(issued.Add(900*time.Second)) {
		return nil, invalid
	}
	owners := map[int64]string{}
	for _, f := range facts {
		if !f.Valid() || f.Store != store || f.Source != source || f.Generation != facts[0].Generation {
			return nil, invalid
		}
		if d, ok := owners[f.Product]; ok && d != f.ProductInputs {
			return nil, invalid
		}
		owners[f.Product] = f.ProductInputs
		if f.Variant != 0 {
			if d, ok := owners[f.Variant]; ok && d != f.VariantInputs {
				return nil, invalid
			}
			owners[f.Variant] = f.VariantInputs
		}
	}
	if len(owners) > 100 {
		return nil, invalid
	}
	return owners, nil
}
