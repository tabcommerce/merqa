// Package replenishment evaluates synthetic inputs. It has no payment,
// inventory, order, email or persistence ports.
package replenishment

import (
	"errors"
	"fmt"
	"strings"
	"time"

	"tabcommerce.io/domain/commerce/pricing"
)

type Offer struct {
	SKU, Market, Currency          string
	Quantity, Available            int64
	Regular, Sale, Shipping, TaxE4 int64
}

type Price struct{ Unit, Shipping, Tax, Total int64 }

func (o Offer) quote(bps int64) (Price, error) {
	if strings.TrimSpace(o.SKU) == "" || strings.TrimSpace(o.Market) == "" || o.Currency != "USD" || o.Available < 0 || o.Regular <= 0 || o.Regular > 1_000_000_000 || o.Sale < 0 || o.Sale > o.Regular || o.Shipping < 0 || o.Shipping > 1_000_000_000 || bps < 0 || bps >= 10000 {
		return Price{}, errInvalid
	}
	unit := (o.Regular*(10000-bps) + 5000) / 10000
	if o.Sale > 0 {
		unit = min(unit, o.Sale)
	}
	line := pricing.NativeLine{UnitMinor: unit, Quantity: o.Quantity, Rates: []pricing.NativeRate{{ID: 1, PercentE4: o.TaxE4}}}
	amount, err := pricing.PriceNative(pricing.NativeCart{MarketDecimals: new(2), Lines: []pricing.NativeLine{line}})
	if err != nil || unit <= 0 {
		return Price{}, errInvalid
	}
	return Price{unit, o.Shipping, amount.Tax, amount.Total + o.Shipping}, nil
}

func (p Price) exceeds(cap Price) bool {
	return p.Unit > cap.Unit || p.Shipping > cap.Shipping || p.Total > cap.Total
}

type Scenario struct {
	OptIn                bool
	Choice, Zone, Anchor string
	Weeks                int
	DiscountBPS          int64
	First                Offer
	Events               []Event
}

type Event struct {
	Date     string
	Action   string
	At       time.Time
	Cycle    int
	Accepted bool
	Offer    Offer
}

type Result struct {
	Cycle    int
	Decision string
	Due      time.Time `json:",omitzero"`
	Price    *Price    `json:",omitempty"`
}

var errInvalid = errors.New("invalid replenishment scenario")

// Anchor is a civil minute encoded in UTC, never the actual instant. Walk
// offset intervals in chronological order to resolve folds and gaps without
// allowing a DST adjustment to shift the following cycle.
func resolve(wall time.Time, zone *time.Location) time.Time {
	start := wall.Add(-24 * time.Hour)
	for {
		local := start.In(zone)
		_, offset := local.Zone()
		_, end := local.ZoneBounds()
		candidate := wall.Add(-time.Duration(offset) * time.Second)
		if candidate.Before(start) {
			return start.UTC()
		}
		if end.IsZero() || candidate.Before(end) {
			return candidate.UTC()
		}
		if !end.After(start) {
			// Some zone files end a synthetic rule interval at the last day of a leap year.
			start = start.Add(time.Minute)
		} else {
			start = end.UTC()
		}
	}
}

const minute = "2006-01-02T15:04"

func Replay(s Scenario) ([]Result, error) {
	if s.Weeks != 4 && s.Weeks != 6 && s.Weeks != 8 || s.Zone == "" || s.Zone == "Local" {
		return nil, errInvalid
	}
	zone, err := time.LoadLocation(s.Zone)
	if err != nil {
		return nil, errInvalid
	}
	anchor, err := time.Parse(minute, s.Anchor)
	if err != nil || anchor.Year() < 2000 || anchor.Year() > 2100 {
		return nil, errInvalid
	}
	cap, err := s.First.quote(s.DiscountBPS)
	if err != nil || s.First.Available < s.First.Quantity {
		return nil, errInvalid
	}
	start := resolve(anchor, zone)
	rows := []Result{{1, "initial", start, &cap}}
	if s.Choice != "shadow" {
		return experiment(s, start, resolve(anchor.AddDate(0, 0, s.Weeks*7), zone), cap)
	}
	current := schedule{zone: zone, wall: anchor, days: s.Weeks * 7, cycle: 1, cap: cap}
	current.advance()
	last := start
	for i, e := range s.Events {
		if e.At.Before(last) || e.Cycle < 2 {
			return nil, fmt.Errorf("event %d: %w", i+1, errInvalid)
		}
		last = e.At
		row := Result{Cycle: e.Cycle, Due: current.due}
		if err := current.apply(s, e, &row); err != nil {
			return nil, fmt.Errorf("event %d: %w", i+1, err)
		}
		rows = append(rows, row)
	}
	return rows, nil
}

type schedule struct {
	paused, cancelled bool
	zone              *time.Location
	wall, due         time.Time
	days, cycle       int
	cap               Price
	notice            *Price
}

func (c *schedule) advance() {
	c.cycle++
	c.wall = c.wall.AddDate(0, 0, c.days)
	c.due = resolve(c.wall, c.zone)
	c.notice = nil
}

func (c *schedule) apply(s Scenario, e Event, row *Result) error {
	if c.cancelled {
		row.Decision = "cancelled"
		return nil
	}
	if e.Cycle < c.cycle {
		row.Decision = "stale"
		return nil
	}
	if e.Cycle != c.cycle {
		return errInvalid
	}
	switch e.Action {
	case "cancel":
		c.cancelled = true
		c.notice = nil
		row.Decision = "cancelled"
		return nil
	case "pause":
		c.paused = true
		c.notice = nil
		row.Decision = "paused"
		return nil
	case "resume":
		wall, err := time.Parse(minute, e.Date+s.Anchor[10:])
		if !c.paused || err != nil || wall.Year() > 2100 || resolve(wall, c.zone).Sub(e.At) < 72*time.Hour {
			return errInvalid
		}
		c.wall = wall
		c.due = resolve(wall, c.zone)
		c.cycle++
		c.paused = false
		row.Decision = "resumed"
		row.Due = c.due
		row.Cycle = c.cycle
		return nil
	}
	if c.paused || e.At.Sub(c.due) > 6*time.Hour {
		c.paused = true
		c.notice = nil
		row.Decision = "paused"
		return nil
	}
	if e.Action == "skip" {
		if !e.At.Before(c.due) {
			return errInvalid
		}
		row.Decision = "skipped"
		c.advance()
		return nil
	}
	if !s.First.matches(e.Offer) {
		return errInvalid
	}
	price, err := e.Offer.quote(s.DiscountBPS)
	if err != nil {
		return err
	}
	row.Price = &price
	switch e.Action {
	case "notice":
		c.notice = nil
		switch {
		case !e.Accepted || c.due.Sub(e.At) < 72*time.Hour:
			row.Decision = "notice_blocked"
		case price.exceeds(c.cap):
			row.Decision = "confirmation_required"
		default:
			row.Decision = "notified"
			c.notice = &price
		}
	case "due":
		switch {
		case e.At.Before(c.due):
			row.Decision = "early"
		case c.notice == nil:
			row.Decision = "notice_blocked"
		case price.exceeds(c.cap) || price.exceeds(*c.notice) || price.Tax > c.notice.Tax:
			row.Decision = "confirmation_required"
			c.notice = nil
		case e.Offer.Available < e.Offer.Quantity:
			row.Decision = "stock_shortage"
			c.notice = nil
		default:
			row.Decision = "projected"
			c.advance()
		}
	default:
		return errInvalid
	}
	return nil
}
