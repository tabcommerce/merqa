package discounts

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"tabcommerce.io/domain/commerce/pricing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"tabcommerce.io/api/internal/adminerr"
	"tabcommerce.io/api/internal/persistence/postgres/sqlc"
)

func discountZone(ctx context.Context, q *sqlc.Queries) (*time.Location, int, error) {
	facts, err := q.NativeShopFacts(ctx)
	if err != nil {
		return nil, 0, err
	}
	zone, err := time.LoadLocation(facts.Timezone)
	return zone, int(facts.PriceDecimals), err
}
func (s *Service) Get(ctx context.Context, store uuid.UUID, id int64) (Discount, error) {
	q := sqlc.New(s.deps.DB)
	row, err := q.GetDiscountRule(ctx, id)
	if errors.Is(err, pgx.ErrNoRows) {
		return Discount{}, ErrNotFound
	}
	if err != nil {
		return Discount{}, err
	}
	zone, decimals, err := discountZone(ctx, q)
	if err != nil {
		return Discount{}, err
	}
	return ruleDTO(row.CommerceDiscount, row.Code, zone, decimals)
}
func (s *Service) listRules(ctx context.Context, store uuid.UUID, in ListQuery) ([]Discount, adminerr.Result, error) {
	var res adminerr.Result
	out := []Discount{}
	q := sqlc.New(s.deps.DB)
	zone, decimals, err := discountZone(ctx, q)
	if err != nil {
		return nil, res, err
	}

	args := sqlc.ListDiscountRulesParams{State: in.State, Search: in.Search, PageSize: int32(in.PerPage), Skipped: int32((in.Page - 1) * in.PerPage)}
	rows, err := q.ListDiscountRules(ctx, args)
	if err != nil {
		return nil, res, err
	}
	if len(rows) == 0 && args.Skipped > 0 {
		// A window count is absent only when the requested page is empty.
		args.Skipped, args.PageSize = 0, 1
		first, err := q.ListDiscountRules(ctx, args)
		if err != nil {
			return nil, res, err
		}
		if len(first) > 0 {
			res.Total = int(first[0].Total)
		}
	}
	for _, r := range rows {
		d, err := ruleDTO(r.CommerceDiscount, r.Code, zone, decimals)
		if err != nil {
			return nil, res, err
		}
		out = append(out, d)
		res.Total = int(r.Total)
	}
	if in.PerPage > 0 {
		res.TotalPages = (res.Total + in.PerPage - 1) / in.PerPage
	}

	return out, res, err
}

const wallLayout = "2006-01-02T15:04:05"

func ruleDTO(row sqlc.CommerceDiscount, code string, zone *time.Location, decimals int) (Discount, error) {
	d := Discount{ID: row.ID, Version: strconv.FormatInt(int64(row.Revision), 10), DateModified: row.UpdatedAt.UTC().Format(wallLayout), Method: row.Method, Title: row.Title, Code: code, IndividualUse: !row.Combinable, MarketIDs: row.MarketIds, ProductIDs: []int64{}, ExcludedProductIDs: []int64{}, EmailRestrictions: []string{}}
	if categoryRule(row.Definition) {
		return d, ErrCategoryRule
	}
	def, err := pricing.DecodeDefinition(row.Definition)
	if err != nil {
		return d, err
	}
	d.Status = "draft"
	if row.Status == "active" {
		d.Status = "publish"
	}
	d.Rules.Priority = int(row.Priority)
	d.Rules.Benefit = "discount"
	d.DiscountType = "fixed_cart"
	amount := def.Action.AmountMinor
	switch def.Action.Kind {
	case "free_shipping":
		d.FreeShipping = true
		d.Rules.Benefit = "free_shipping"
	case "percent":
		d.DiscountType = "percent"
		amount = def.Action.BasisPoints
		decimals = 2
	case "fixed_per_item":
		d.DiscountType = "fixed_product"
	}
	if decimals < 0 || decimals > 4 {
		return d, pricing.ErrPromotionFacts
	}
	scale := int64(1)
	for range decimals {
		scale *= 10
	}
	d.Amount = strconv.FormatInt(amount/scale, 10)
	if decimals > 0 {
		d.Amount += fmt.Sprintf(".%0*d", decimals, amount%scale)
	}
	if row.UsageLimit.Valid {
		n := int(row.UsageLimit.Int32)
		d.UsageLimit = &n
	}
	if row.PerCustomerLimit.Valid {
		n := int(row.PerCustomerLimit.Int32)
		d.UsageLimitPerUser = &n
	}
	v := row.StartsAt.In(zone).Format(wallLayout)
	d.Rules.StartsAt = &v
	d.Rules.StartsOn = v[:10]
	if row.EndsAt.Valid {
		d.ExpiresAt = row.EndsAt.Time.In(zone).Format(wallLayout)
		d.DateExpires = d.ExpiresAt[:10]
	}
	now := time.Now().Truncate(time.Second)
	switch {
	case d.Status != "publish":
		d.State = "draft"
	case row.EndsAt.Valid && now.After(row.EndsAt.Time):
		d.State = "expired"
	case d.UsageLimit != nil && *d.UsageLimit > 0 && d.UsageCount >= *d.UsageLimit:
		d.State = "used_up"
	case now.Before(row.StartsAt):
		d.State = "scheduled"
	default:
		d.State = "active"
	}
	return d, nil
}

func rejected(message string) error {
	return &adminerr.Error{Status: 400, Code: "discount_invalid", Message: message}
}
