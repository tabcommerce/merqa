package analytics

import (
	"context"
	"sort"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"tabcommerce.io/api/internal/persistence/postgres/sqlc"
)

// Retained v2 traffic has three measured counts. A missing conversion remains
// absent throughout the report, including periods with observed checkouts.
func (s *Service) reportSessions(ctx context.Context, store uuid.UUID, report *CommerceReport) error {
	zone, err := postgresShopZone(report.Timezone)
	if err != nil {
		return err
	}
	var first string
	var rows []sqlc.ReportSessionHoursRow
	if err := pgx.BeginTxFunc(ctx, s.deps.DB, pgx.TxOptions{AccessMode: pgx.ReadOnly, IsoLevel: pgx.RepeatableRead}, func(tx pgx.Tx) error {
		q := sqlc.New(tx)
		if err := q.SetSessionTrafficZone(ctx, zone); err != nil {
			return err
		}
		var err error
		first, err = q.FirstSessionTrafficDay(ctx)
		if err != nil || first == "" {
			return err
		}
		rows, err = q.ReportSessionHours(ctx, sqlc.ReportSessionHoursParams{StartDay: report.Previous.Start, EndDay: report.Current.End})
		return err
	}); err != nil {
		return err
	}
	if first == "" {
		return nil
	}
	report.SessionsSince = &first
	for _, p := range []*CommercePeriod{&report.Current, &report.Previous} {
		if p.End < first {
			continue
		}
		block := &SessionPeriod{Complete: first <= p.Start, Channels: []SessionBreakdown{}, Sources: []SessionBreakdown{}, LandingPages: []SessionBreakdown{}, Devices: []SessionBreakdown{}, Countries: []SessionBreakdown{}}
		days := map[string]int{}
		for i, d := range p.Daily {
			day := SessionDay{Date: d.Date}
			if d.Date >= first {
				day.Sessions, day.CartSessions, day.CheckoutSessions = new(int64), new(int64), new(int64)
			}
			days[d.Date] = i
			block.Daily = append(block.Daily, day)
		}
		for _, h := range p.Hourly {
			hour := SessionHour{Hour: h.Hour}
			if h.Sales != nil && p.Start >= first {
				hour.Sessions, hour.CartSessions, hour.CheckoutSessions = new(int64), new(int64), new(int64)
			}
			block.Hourly = append(block.Hourly, hour)
		}
		channels := map[string]SessionBreakdown{}
		for _, row := range rows {
			i, ok := days[row.Day]
			if !ok {
				continue
			}
			day := &block.Daily[i]
			if day.Sessions == nil {
				return errFacts
			}
			ch := channels[row.Channel]
			ch.Key = row.Channel
			counts := [3]int64{row.Sessions, row.CartSessions, row.CheckoutSessions}
			groups := [][3]*int64{{&block.Totals.Sessions, &block.Totals.CartSessions, &block.Totals.CheckoutSessions}, {day.Sessions, day.CartSessions, day.CheckoutSessions}, {&ch.Sessions, &ch.CartSessions, &ch.CheckoutSessions}}
			if len(block.Hourly) > 0 {
				h := &block.Hourly[row.Hour]
				if h.Sessions == nil {
					return errFacts
				}
				groups = append(groups, [3]*int64{h.Sessions, h.CartSessions, h.CheckoutSessions})
			}
			for _, group := range groups {
				for i, count := range counts {
					if add(group[i], count) != nil {
						return errFacts
					}
				}
			}
			channels[ch.Key] = ch
		}
		for _, ch := range channels {
			block.Channels = append(block.Channels, ch)
		}
		sort.Slice(block.Channels, func(a, b int) bool {
			x, y := block.Channels[a], block.Channels[b]
			if x.Sessions == y.Sessions {
				return x.Key < y.Key
			}
			return x.Sessions > y.Sessions
		})
		block.Channels = block.Channels[:min(len(block.Channels), 10)]
		p.Sessions = block
	}
	return nil
}
