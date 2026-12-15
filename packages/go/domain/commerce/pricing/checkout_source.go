package pricing

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"maps"
	"regexp"
	"slices"
	"strconv"
	"time"

	"github.com/google/uuid"
)

type CheckoutSourceLine struct {
	Price    PriceFact
	Quantity int64
}

// CheckoutSource freezes Woo dependencies from one published P3 snapshot. TaxRecords
// includes the entire rate registry: a newly matching native rate must invalidate the quote.
type CheckoutSource struct {
	Store                         uuid.UUID
	Source                        [32]byte
	Generation, Revision, Attempt int64
	Checkout                      string
	DeliveryPolicy                string
	Issued, Expires               time.Time
	Lines                         []CheckoutSourceLine
	CouponRecords, TaxRecords     map[int64]string
	Shipping                      []string
}

var checkoutKey = regexp.MustCompile(`^[A-Za-z0-9_.:-]{1,128}$`)
var checkoutShipping = regexp.MustCompile(`^merqa_(shipping|pickup):[1-9][0-9]{0,18}$`)

func (s CheckoutSource) Fingerprint(now time.Time) (string, error) {
	invalid := errors.New("incomplete checkout source")
	if s.Generation < 1 || s.Revision < 1 || s.Attempt < 1 || !checkoutKey.MatchString(s.Checkout) || len(s.Lines) == 0 || len(s.Lines) > 1000 || s.CouponRecords == nil || s.TaxRecords == nil || len(s.CouponRecords) > 3 || len(s.TaxRecords) > 256 || len(s.Shipping) > 1 {
		return "", invalid
	}
	facts := make([]PriceFact, len(s.Lines))
	lines := make([][]any, len(s.Lines))
	for i, line := range s.Lines {
		f := line.Price
		if line.Quantity < 1 || line.Quantity > 2147483647 || f.Generation != s.Generation {
			return "", invalid
		}
		facts[i] = f
		lines[i] = []any{f.Product, f.Variant, line.Quantity, f.ProductInputs, f.VariantInputs}
	}
	if _, err := RecheckOwners(s.Store, s.Source, now, s.Issued, s.Expires, facts); err != nil {
		return "", err
	}
	frame := []any{"merqa-prepare-source-v1", s.Store.String(), hex.EncodeToString(s.Source[:]), s.Generation, s.Checkout, s.Revision, s.Attempt, lines}
	for _, records := range []map[int64]string{s.CouponRecords, s.TaxRecords} {
		pairs := make([][2]string, 0, len(records))
		for _, id := range slices.Sorted(maps.Keys(records)) {
			if id < 1 || !rawDigest.MatchString(records[id]) {
				return "", invalid
			}
			pairs = append(pairs, [2]string{strconv.FormatInt(id, 10), records[id]})
		}
		frame = append(frame, pairs)
	}
	shipping := append([]string{}, s.Shipping...)
	if len(shipping) == 1 && !checkoutShipping.MatchString(shipping[0]) {
		return "", invalid
	}
	frame = append(frame, shipping)
	if s.DeliveryPolicy != "" {
		if !rawDigest.MatchString(s.DeliveryPolicy) || len(shipping) != 1 {
			return "", invalid
		}
		frame = append(frame, s.DeliveryPolicy)
	}
	raw, err := json.Marshal(frame)
	if err != nil {
		return "", err
	}
	digest := sha256.Sum256(raw)
	return hex.EncodeToString(digest[:]), nil
}
