package shipping

import (
	"cmp"
	"fmt"
	"slices"
	"strings"
)

// Market projects the resolved geographic parent and shipping policy from
// the store's market document (including shipping-only and inactive rows).
type Market struct {
	ID, ParentID, Shipping string
	Countries              []string // country codes or CC:SS subdivisions
	Active, Primary        bool
	ShippingOnly           bool
}

func (m Market) covers(country, state string) bool {
	return slices.Contains(m.Countries, country) || state != "" && slices.Contains(m.Countries, country+":"+state)
}

func (m Market) contains(other Market) bool {
	for _, region := range other.Countries {
		cc, state, _ := strings.Cut(region, ":")
		if !m.covers(cc, state) {
			return false
		}
	}
	return true
}

func shippingSources(markets []Market, country, state string) ([]string, error) {
	return marketSources(markets, country, state, false)
}

func marketSources(markets []Market, country, state string, storefront bool) ([]string, error) {
	byID := map[string]Market{}
	var matching []Market
	var primary string
	for _, m := range markets {
		if _, dup := byID[m.ID]; dup || m.ID == "" {
			return nil, fmt.Errorf("invalid shipping market identity")
		}
		byID[m.ID] = m
		if m.Primary {
			if primary != "" || !m.Active {
				return nil, fmt.Errorf("invalid primary shipping market")
			}
			primary = m.ID
		}
		if m.Active && m.covers(country, state) {
			matching = append(matching, m)
		}
	}
	// Only the minimal covering markets are destinations. Incomparable,
	// partially overlapping markets are ordered by member count, then ID.
	var minimal []Market
	for _, m := range matching {
		hasChild := slices.ContainsFunc(matching, func(n Market) bool { return n.ID != m.ID && m.contains(n) && !n.contains(m) })
		if !hasChild {
			minimal = append(minimal, m)
		}
	}
	slices.SortFunc(minimal, func(a, b Market) int {
		if c := cmp.Compare(len(a.Countries), len(b.Countries)); c != 0 {
			return c
		}
		return cmp.Compare(a.ID, b.ID)
	})
	var sources []string
	for _, m := range minimal {
		for depth := 0; !m.Primary; depth++ {
			if m.Active && (storefront && !m.ShippingOnly || !storefront && m.Shipping == "custom") {
				break
			}
			if depth >= len(markets) || !storefront && m.Active && m.Shipping != "inherit" {
				return nil, fmt.Errorf("invalid shipping market lineage")
			}
			parent := m.ParentID
			if parent == "" {
				parent = primary
			}
			var ok bool
			if m, ok = byID[parent]; !ok {
				return nil, fmt.Errorf("missing shipping market ancestor")
			}
		}
		if !slices.Contains(sources, m.ID) {
			sources = append(sources, m.ID)
		}
	}
	return sources, nil
}

// An addressed cart must belong to the selected storefront, even for pickup.
func (q NativeRequest) Serves(storefront string) bool {
	ids, err := marketSources(q.Markets, q.Country, q.State, true)
	return err == nil && len(ids) == 1 && ids[0] == storefront
}

// A storefront page has no shipping address yet. Consider each country and
// explicit subdivision: outside those subdivisions the country alone gives
// the same source. Do not import other storefronts' unrestricted warehouses.
func (q NativeRequest) StorefrontShipsFrom(storefront string) ([]int64, error) {
	regions := map[string]bool{}
	ids := []int64{}
	for _, m := range q.Markets {
		if m.Active {
			for _, region := range m.Countries {
				regions[region] = true
			}
		}
	}
	for region := range regions {
		q.Country, q.State, _ = strings.Cut(region, ":")
		if !q.Serves(storefront) {
			continue
		}
		allowed, err := q.ShipsFrom()
		if err != nil {
			return nil, err
		}
		if allowed == nil {
			return nil, nil
		}
		ids = append(ids, allowed...)
	}
	slices.Sort(ids)
	return slices.Compact(ids), nil
}

// Before the cart is known, only an unrestricted address option can promise a price.
func (o Option) advertisedThreshold() string {
	if !o.Enabled || (o.Delivery != "" && o.Delivery != "address") {
		return ""
	}
	for _, r := range o.Rates {
		if len(r.Locations) != 0 || len(r.Collections) != 0 {
			continue
		}
		if r.Type == "flat" {
			if len(o.Rates) == 1 && strings.Trim(r.Cost, "0.") == "" && r.Cost != "" {
				return "0"
			}
			return o.FreeOver
		}
		if r.Type == "amount" && len(o.Rates) == 1 && len(r.Bands) > 0 {
			last := r.Bands[len(r.Bands)-1]
			if last.Maximum == "" && last.Cost != "" && strings.Trim(last.Cost, "0.") == "" {
				return last.Minimum
			}
		}
	}
	return ""
}

// FreeShippingThreshold returns a market-currency minimum in minor units. A page
// has no destination or cart yet. Only advertise a threshold available through
// an unrestricted address rate and shared by every destination in this storefront.
func (q NativeRequest) FreeShippingThreshold(storefront string) (*int64, error) {
	var common *int64
	regions := map[string]bool{}
	for _, m := range q.Markets {
		if m.Active {
			for _, region := range m.Countries {
				regions[region] = true
			}
		}
	}
	for region := range regions {
		q.Country, q.State, _ = strings.Cut(region, ":")
		if !q.Serves(storefront) {
			continue
		}
		sources, err := shippingSources(q.Markets, q.Country, q.State)
		if err != nil {
			return nil, err
		}
		var lowest *int64
		for _, o := range q.Options {
			if !slices.Contains(sources, o.MarketID) {
				continue
			}
			raw := o.advertisedThreshold()
			if raw == "" {
				continue
			}
			threshold, err := shippingDecimal(raw)
			if err != nil {
				return nil, err
			}
			fx, err := minorScale(q.Money)
			if err != nil {
				return nil, err
			}
			n, err := convertMinor(threshold, fx)
			if err != nil {
				return nil, err
			}
			if lowest == nil || n < *lowest {
				lowest = &n
			}
		}
		if lowest == nil || (common != nil && *lowest != *common) {
			return nil, nil
		}
		common = lowest
	}
	return common, nil
}

// ShipsFrom resolves the union before stock routing; an unrestricted rate is
// not the same as a source with no enabled rates (non-nil empty slice).
func (q NativeRequest) ShipsFrom() ([]int64, error) {
	sources, err := shippingSources(q.Markets, q.Country, q.State)
	if err != nil || len(sources) == 0 {
		return nil, err
	}
	ids := []int64{}
	for _, opt := range q.Options {
		if !opt.Enabled || !slices.Contains(sources, opt.MarketID) {
			continue
		}
		for _, rate := range opt.Rates {
			if len(rate.Locations) == 0 {
				return nil, nil
			}
			for _, id := range rate.Locations {
				if !slices.Contains(ids, id) {
					ids = append(ids, id)
				}
			}
		}
	}
	return ids, nil
}
