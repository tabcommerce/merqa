package catalogstock

import (
	"context"
	"encoding/json"
	"slices"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"

	"tabcommerce.io/domain/commerce/inventory"
	"tabcommerce.io/domain/commerce/shipping"
)

// ReadStock observes the tracked owners' balances and the locations that can
// ship to the destination, best rank first.
func (q *Queries) ReadStock(ctx context.Context, owners []int64, policy shipping.NativeRequest, at time.Time, checkout uuid.UUID, lock bool) (map[int64]inventory.Stock, []int64, int, error) {
	stocks := map[int64]inventory.Stock{}
	if len(owners) == 0 {
		return stocks, nil, 0, nil
	}
	slices.Sort(owners)
	locations, err := q.StockLocations(ctx)
	if err != nil {
		return nil, nil, 0, err
	}
	var candidates []int64
	for _, l := range locations {
		candidates = append(candidates, l.LocationID)
	}
	if policy.Country != "" && len(policy.Markets) > 0 {
		allowed, err := policy.ShipsFrom()
		if err != nil {
			return nil, nil, 0, err
		}
		if allowed != nil {
			candidates = slices.DeleteFunc(candidates, func(id int64) bool { return !slices.Contains(allowed, id) })
		}
	}
	for _, owner := range owners {
		stocks[owner] = inventory.Stock{Named: map[int64]int64{}, Held: map[int64]int64{}, Pending: map[int64]int64{}}
	}
	observe := func(owner, location, quantity int64) {
		s := stocks[owner]
		if location > 0 {
			s.Named[location] = quantity
		}
		// Unassigned debt consumes capacity without making the location
		// attribution of every physical unit unknown.
		if location == 0 && quantity < 0 {
			s.Held[0] -= quantity
			s.Reserved -= quantity
		} else {
			s.Quantity += quantity
		}
		stocks[owner] = s
	}
	if lock {
		rows, err := q.LockStockBalances(ctx, owners)
		if err != nil {
			return nil, nil, 0, err
		}
		for _, r := range rows {
			observe(r.OwnerID, r.LocationID, r.Quantity)
		}
	} else {
		rows, err := q.StockBalances(ctx, owners)
		if err != nil {
			return nil, nil, 0, err
		}
		for _, r := range rows {
			observe(r.OwnerID, r.LocationID, r.Quantity)
		}
	}
	holds, err := q.StockHolds(ctx, StockHoldsParams{OwnerIds: owners, At: pgtype.Timestamptz{Time: at, Valid: true}, CheckoutID: checkout})
	if err != nil {
		return nil, nil, 0, err
	}
	for _, h := range holds {
		s, ok := stocks[h.OwnerID.Int64]
		if !ok {
			continue
		}
		held := h.Quantity
		if h.LocationID > 0 {
			// Excess holds in one warehouse cannot consume another's units.
			held = min(held, s.Named[h.LocationID])
		}
		s.Held[h.LocationID] += held
		s.Reserved += held
		stocks[h.OwnerID.Int64] = s
	}
	return stocks, candidates, len(locations), nil
}

// ShippingPolicy is the store's delivery set-up: its markets and their enabled options.
func (q *Queries) ShippingPolicy(ctx context.Context, rows []MarketRow) (shipping.NativeRequest, error) {
	var p shipping.NativeRequest
	if len(rows) == 0 {
		return p, nil
	}
	for _, m := range rows {
		only := !m.Primary && m.Inheritance.Catalogs == "inherit" && m.Inheritance.Currency == "inherit" && m.Inheritance.DomainLanguage == "inherit"
		p.Markets = append(p.Markets, shipping.Market{ID: m.ID, ParentID: m.ParentID, Shipping: m.Inheritance.Shipping, Active: m.IsActive(), Primary: m.Primary, Countries: m.Countries, ShippingOnly: only})
	}
	options, err := q.NativeShippingOptions(ctx)
	if err != nil {
		return p, err
	}
	for _, row := range options {
		o := shipping.Option{ID: row.ID, MarketID: row.MarketID, Title: row.Title, FreeOver: row.FreeOver, Delivery: row.Delivery, Carriers: row.Carriers, Enabled: true}
		// An option whose rates cannot be read is not offered.
		if json.Unmarshal(row.Rates, &o.Rates) != nil || len(o.Rates) == 0 {
			continue
		}
		p.Options = append(p.Options, o)
	}
	return p, nil
}
