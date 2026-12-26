package analytics

import (
	"context"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"tabcommerce.io/api/internal/persistence/postgres/sqlc"
)

func (s *Service) reportSessions(ctx context.Context, store uuid.UUID, report *CommerceReport) error {
	zone, err := postgresShopZone(report.Timezone)
	if err != nil {
		return err
	}
	return pgx.BeginTxFunc(ctx, s.deps.DB, pgx.TxOptions{AccessMode: pgx.ReadOnly, IsoLevel: pgx.RepeatableRead}, func(tx pgx.Tx) error {
		q := sqlc.New(tx)
		if err := q.SetSessionTrafficZone(ctx, zone); err != nil {
			return err
		}
		coverage, err := q.FirstSessionTrafficDay(ctx)
		if err != nil || coverage.FirstDay == "" {
			return err
		}
		report.SessionsSince = &coverage.FirstDay
		if coverage.Tracking {
			report.ConversionsSince = &coverage.TrackedDay
		} else {
			coverage.TrackedDay = ""
		}
		rows, err := q.ReportSessionHours(ctx, sqlc.ReportSessionHoursParams{StartDay: report.Previous.Start, EndDay: report.Current.End})
		if err != nil {
			return err
		}
		for _, p := range []*CommercePeriod{&report.Current, &report.Previous} {
			if p.End < coverage.FirstDay {
				continue
			}
			groups, err := q.ReportSessionGroups(ctx, sqlc.ReportSessionGroupsParams{StartDay: p.Start, EndDay: p.End, TrackedDay: coverage.TrackedDay})
			if err != nil {
				return err
			}
			if err := sessionPeriod(p, coverage, rows, groups); err != nil {
				return err
			}
		}
		return nil
	})
}

func sessionPeriod(p *CommercePeriod, coverage sqlc.FirstSessionTrafficDayRow, rows []sqlc.ReportSessionHoursRow, groups []sqlc.ReportSessionGroupsRow) error {
	block := &SessionPeriod{Complete: coverage.FirstDay <= p.Start, Channels: []SessionBreakdown{}, Sources: []SessionBreakdown{}, LandingPages: []SessionBreakdown{}, Devices: []SessionBreakdown{}, Countries: []SessionBreakdown{}}
	days := map[string]int{}
	for i, d := range p.Daily {
		day := SessionDay{Date: d.Date}
		if d.Date >= coverage.FirstDay {
			day.Sessions, day.CartSessions, day.CheckoutSessions = new(int64), new(int64), new(int64)
			if coverage.Tracking && d.Date >= coverage.TrackedDay {
				day.ConvertedSessions = new(int64)
				block.Totals.ConvertedSessions = new(int64)
			}
		}
		days[d.Date] = i
		block.Daily = append(block.Daily, day)
	}
	for _, h := range p.Hourly {
		hour := SessionHour{Hour: h.Hour}
		if h.Sales != nil && p.Start >= coverage.FirstDay {
			hour.Sessions, hour.CartSessions, hour.CheckoutSessions = new(int64), new(int64), new(int64)
			if block.Totals.ConvertedSessions != nil {
				hour.ConvertedSessions = new(int64)
			}
		}
		block.Hourly = append(block.Hourly, hour)
	}
	// Delivery can lag placement. Cap only after aggregating each reported level.
	var measured int64
	t := &block.Totals
	for _, r := range rows {
		i, ok := days[r.Day]
		if !ok || r.Day < coverage.FirstDay {
			continue
		}
		d := &block.Daily[i]
		if add(&t.Sessions, r.Sessions) != nil || add(&t.CartSessions, r.CartSessions) != nil || add(&t.CheckoutSessions, r.CheckoutSessions) != nil ||
			add(d.Sessions, r.Sessions) != nil || add(d.CartSessions, r.CartSessions) != nil || add(d.CheckoutSessions, r.CheckoutSessions) != nil {
			return errFacts
		}
		if d.ConvertedSessions != nil && (add(&measured, r.Sessions) != nil || add(d.ConvertedSessions, r.Converted) != nil || add(t.ConvertedSessions, r.Converted) != nil) {
			return errFacts
		}
		if len(block.Hourly) > 0 {
			h := &block.Hourly[r.Hour]
			if h.Sessions == nil {
				return errFacts
			}
			*h.Sessions, *h.CartSessions, *h.CheckoutSessions = r.Sessions, r.CartSessions, r.CheckoutSessions
			if h.ConvertedSessions != nil {
				*h.ConvertedSessions = min(r.Sessions, r.Converted)
			}
		}
	}
	if t.ConvertedSessions != nil {
		*t.ConvertedSessions = min(measured, *t.ConvertedSessions)
		for _, d := range block.Daily {
			if d.ConvertedSessions != nil {
				*d.ConvertedSessions = min(*d.Sessions, *d.ConvertedSessions)
			}
		}
	}
	targets := map[string]*[]SessionBreakdown{"channel": &block.Channels, "source": &block.Sources, "landing": &block.LandingPages, "device": &block.Devices, "country": &block.Countries}
	for _, g := range groups {
		item := SessionBreakdown{Key: g.Name, Sessions: g.Visits, CartSessions: g.Carts, CheckoutSessions: g.Checkouts}
		if t.ConvertedSessions != nil {
			item.ConvertedSessions = &g.Conversions
		}
		dest := targets[g.Dimension]
		*dest = append(*dest, item)
	}
	p.Sessions = block
	return nil
}
