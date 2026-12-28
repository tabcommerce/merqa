package analytics

import (
	"context"
	"errors"
	"math"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"tabcommerce.io/api/internal/persistence/postgres/sqlc"
)

var errFacts = errors.New("invalid commerce report facts")

func emptyParts() CommerceParts {
	return CommerceParts{new(int64), new(int64), new(int64), new(int64), new(int64)}
}

func add(slot *int64, value int64) error {
	if (value > 0 && *slot > math.MaxInt64-value) || (value < 0 && *slot < math.MinInt64-value) {
		return errFacts
	}
	*slot += value
	return nil
}

// accumulate adds one aggregated row to a total, a day or an hour.
func accumulate(parts CommerceParts, sales, orders *int64, r sqlc.AnalyticsOrderFactsRow) error {
	slots := []*int64{parts.GrossSales, parts.Discounts, parts.Returns, parts.Shipping, parts.Taxes, sales, orders}
	for i, v := range []int64{r.GrossSales, r.Discounts, r.Returns, r.Shipping, r.Taxes, r.Sales, r.Orders} {
		if add(slots[i], v) != nil {
			return errFacts
		}
	}
	return nil
}

// Round the signed ratio to the nearest minor unit, with ties away from zero.
func averageOrderValue(sales, orders int64) *int64 {
	if orders == 0 {
		return nil
	}
	value, remainder := sales/orders, sales%orders
	half := orders/2 + orders%2
	if remainder >= half {
		value++
	} else if remainder <= -half {
		value--
	}
	return &value
}

// newPeriod has every shop day of start..end, at zero.
func newPeriod(start, end time.Time) CommercePeriod {
	p := CommercePeriod{Start: start.Format(time.DateOnly), End: end.Format(time.DateOnly), Totals: CommerceTotals{CommerceParts: emptyParts()}}
	for d := start; !d.After(end); d = d.AddDate(0, 0, 1) {
		p.Daily = append(p.Daily, CommerceDay{Date: d.Format(time.DateOnly), CommerceParts: emptyParts()})
	}
	return p
}

func (h *CommerceHour) open() {
	if h.Sales == nil {
		h.Sales, h.Orders, h.CommerceParts = new(int64), new(int64), emptyParts()
	}
}

// orderReport aggregates the store's own orders in PostgreSQL, on one snapshot. The shop's timezone decides
// which day and hour an order belongs to; money is in the shop's currency and minor units.
func (s *Service) orderReport(ctx context.Context, store uuid.UUID, in ReportInput) (CommerceReport, error) {
	var out CommerceReport
	now := s.now().UTC()
	err := pgx.BeginTxFunc(ctx, s.deps.DB, pgx.TxOptions{AccessMode: pgx.ReadOnly, IsoLevel: pgx.RepeatableRead}, func(tx pgx.Tx) error {
		q := sqlc.New(tx)
		shop, err := q.NativeShopFacts(ctx)
		if err != nil {
			return err
		}
		if len(shop.Currency) != 3 || shop.PriceDecimals < 0 || shop.PriceDecimals > 9 {
			return errFacts
		}
		zone, err := postgresShopZone(shop.Timezone)
		if err != nil {
			return err
		}
		clock, err := q.AnalyticsShopClock(ctx, sqlc.AnalyticsShopClockParams{ShopZone: zone, At: pgtype.Timestamptz{Time: now, Valid: true}})
		if err != nil {
			return err
		}
		today, err := time.Parse(time.DateOnly, clock.Today)
		if err != nil {
			return errFacts
		}
		// Without dates: the last 30 shop days up to today, or the shop's current day.
		start, end := today.AddDate(0, 0, -29), today
		switch {
		case in.Start != "":
			start, _ = time.Parse(time.DateOnly, in.Start)
			end, _ = time.Parse(time.DateOnly, in.End)
		case in.Today:
			start, end = today, today
		}
		if end.After(today) {
			return ErrReportRange
		}
		days := int(end.Sub(start).Hours()/24) + 1
		starts := [2]time.Time{start, start.AddDate(0, 0, -days)}
		out = CommerceReport{Currency: shop.Currency, Decimals: int(shop.PriceDecimals), Timezone: shop.Timezone, Today: clock.Today, GeneratedAt: now.Format(time.RFC3339),
			Current: newPeriod(starts[0], end), Previous: newPeriod(starts[1], start.AddDate(0, 0, -1)), Products: []CommerceProduct{}, LowStock: []CommerceStock{}}
		periods := [2]*CommercePeriod{&out.Current, &out.Previous}
		period := func(day string) int {
			if day < out.Current.Start {
				return 1
			}
			return 0
		}
		if days == 1 {
			for _, p := range periods {
				p.Hourly = make([]CommerceHour, 24)
				for h := range p.Hourly {
					p.Hourly[h].Hour = h
				}
			}
			hours, err := q.AnalyticsDayHours(ctx, sqlc.AnalyticsDayHoursParams{ShopZone: zone, StartDay: out.Previous.Start, EndDay: out.Current.End})
			if err != nil {
				return err
			}
			for _, h := range hours {
				// The shop's current day stops at now: later hours stay unknown, not zero.
				if h.Hour < 0 || h.Hour > 23 || (h.Day == clock.Today && h.Hour > clock.Hour) {
					continue
				}
				periods[period(h.Day)].Hourly[h.Hour].open()
			}
		}

		facts, err := q.AnalyticsOrderFacts(ctx, sqlc.AnalyticsOrderFactsParams{ByHour: days == 1, ShopZone: zone, Currency: shop.Currency,
			StartDay: out.Previous.Start, EndDay: out.Current.End, Decimals: shop.PriceDecimals})
		if err != nil {
			return err
		}
		groups, err := q.AnalyticsOtherCurrencies(ctx, sqlc.AnalyticsOtherCurrenciesParams{Currency: shop.Currency, Decimals: shop.PriceDecimals, ShopZone: zone, StartDay: out.Previous.Start, CurrentStart: out.Current.Start, EndDay: out.Current.End})
		if err != nil {
			return err
		}
		for _, g := range groups {
			p := &out.Previous
			if g.InCurrent {
				p = &out.Current
			}
			p.CurrencyGroups = append(p.CurrencyGroups, CommerceCurrencyGroup{Currency: g.Currency, Decimals: int(g.Decimals), Unknown: g.UnknownBasis, Orders: g.Orders, Sales: g.Gross - g.Refunds, Refunds: g.Refunds})
		}
		refunds, err := q.AnalyticsRefundsByDate(ctx, sqlc.AnalyticsRefundsByDateParams{
			ShopZone: zone, StartDay: out.Previous.Start, EndDay: out.Current.End,
		})
		if err != nil {
			return err
		}
		for _, r := range refunds {
			p := periods[period(r.Day)]
			p.RefundsByDate = append(p.RefundsByDate, CommerceRefundDay{
				Date: r.Day, Currency: r.Currency, Decimals: int(r.Decimals), Unknown: r.UnknownBasis, Amount: r.Amount, Count: r.Receipts,
			})
		}
		salesOrders := [2][]int64{make([]int64, days), make([]int64, days)}
		for _, r := range facts {
			i := period(r.Day)
			p := periods[i]
			day, err := time.Parse(time.DateOnly, r.Day)
			offset := int(day.Sub(starts[i]).Hours() / 24)
			if err != nil || offset < 0 || offset >= len(p.Daily) || r.Hour < 0 || r.Hour > 23 {
				return errFacts
			}
			if r.Orders == 0 {
				continue
			}
			t, d := &p.Totals, &p.Daily[offset]
			if accumulate(t.CommerceParts, &t.Sales, &t.Orders, r) != nil || accumulate(d.CommerceParts, &d.Sales, &d.Orders, r) != nil ||
				add(&salesOrders[i][offset], r.SalesOrders) != nil || add(&t.Refunds, r.Refunds) != nil || add(&t.SalesBeforeRefunds, r.SalesBeforeRefunds) != nil {
				return errFacts
			}
			if len(p.Hourly) > 0 {
				h := &p.Hourly[r.Hour]
				h.open()
				h.AverageOrderValue = averageOrderValue(r.Sales, r.SalesOrders)
				if err := accumulate(h.CommerceParts, h.Sales, h.Orders, r); err != nil {
					return err
				}
			}
		}
		for i, p := range periods {
			t := &p.Totals
			var count int64
			for j, orders := range salesOrders[i] {
				p.Daily[j].AverageOrderValue = averageOrderValue(p.Daily[j].Sales, orders)
				count += orders // A subset of the overflow-checked total order count.
			}
			t.AverageOrderValue = averageOrderValue(t.Sales, count)
			p.Attribution = unknownAttribution(*t)
		}

		cohorts, err := q.AnalyticsCustomerCohorts(ctx, sqlc.AnalyticsCustomerCohortsParams{ShopZone: zone,
			StartDay: out.Current.Start, EndDay: out.Current.End, PreviousStart: out.Previous.Start, PreviousEnd: out.Previous.End})
		if err != nil {
			return err
		}
		out.Current.Customers = CommerceCustomers{New: cohorts.CurrentNew, Returning: cohorts.CurrentReturning, UnknownOrders: cohorts.CurrentUnknown}
		out.Previous.Customers = CommerceCustomers{New: cohorts.PreviousNew, Returning: cohorts.PreviousReturning, UnknownOrders: cohorts.PreviousUnknown}

		products, err := q.AnalyticsTopProducts(ctx, sqlc.AnalyticsTopProductsParams{Decimals: shop.PriceDecimals, Currency: shop.Currency,
			StartDay: out.Current.Start, EndDay: out.Current.End, ShopZone: zone})
		if err != nil {
			return err
		}
		for _, p := range products {
			out.ProductSalesTotal = p.ProductSalesTotal
			out.Products = append(out.Products, CommerceProduct{ProductID: p.ProductID, VariationID: p.VariantID, Name: p.Name, Quantity: p.Quantity, Sales: p.Sales})
		}

		stock, err := q.AnalyticsLowStock(ctx)
		if err != nil {
			return err
		}
		for _, p := range stock {
			out.LowStock = append(out.LowStock, CommerceStock{ProductID: p.ProductID, ParentID: p.ParentID, Name: p.Name, Quantity: p.Quantity, Threshold: p.Threshold})
			out.LowStockTotal = p.Total
		}
		return nil
	})
	if err != nil {
		return CommerceReport{}, err
	}
	return out, nil
}

// unknownAttribution: an order does not record the visit that led to it, so every order of the period is
// reported under the reserved unknown keys and each breakdown still sums to the period's totals.
func unknownAttribution(t CommerceTotals) *AttributionReport {
	a := &AttributionReport{Model: "last_non_direct", WindowDays: 30, UnknownOrders: t.Orders,
		Channels: []AttributionRow{}, Sources: []AttributionRow{}, Campaigns: []AttributionRow{}}
	if t.Orders > 0 {
		a.Channels = append(a.Channels, AttributionRow{Key: "unknown", Orders: t.Orders, Sales: t.Sales, AverageOrderValue: t.AverageOrderValue})
		a.Sources = append(a.Sources, AttributionRow{Key: "(unknown)", Orders: t.Orders, Sales: t.Sales, AverageOrderValue: t.AverageOrderValue})
		a.Campaigns = append(a.Campaigns, AttributionRow{Key: "(unknown)", Orders: t.Orders, Sales: t.Sales, AverageOrderValue: t.AverageOrderValue})
	}
	return a
}
