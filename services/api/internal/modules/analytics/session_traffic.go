package analytics

import (
	"context"
	"errors"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"tabcommerce.io/api/internal/persistence/postgres/sqlc"
)

type TrafficCounts struct {
	Sessions, CartSessions, CheckoutSessions int64
}

type TrafficChannel struct {
	Channel string
	TrafficCounts
}

type TrafficDay struct {
	Day      string
	Totals   TrafficCounts
	Channels []TrafficChannel
}

// SessionTraffic reads only observed days. The store and its zone come from
// the caller's authenticated store context, never a visitor or beacon.
func (s *Service) SessionTraffic(ctx context.Context, store uuid.UUID, shopZone, startDay, endDay string) ([]TrafficDay, error) {
	if startDay == "" || validateReportRange(ReportInput{Start: startDay, End: endDay}) != nil {
		return nil, ErrReportRange
	}
	zone, err := postgresShopZone(shopZone)
	if err != nil {
		return nil, err
	}
	var rows []sqlc.ListSessionTrafficRow
	err = pgx.BeginTxFunc(ctx, s.deps.DB, pgx.TxOptions{AccessMode: pgx.ReadOnly}, func(tx pgx.Tx) error {
		q := sqlc.New(tx)
		if err := q.SetSessionTrafficZone(ctx, zone); err != nil {
			return err
		}
		var err error
		rows, err = q.ListSessionTraffic(ctx, sqlc.ListSessionTrafficParams{StartDay: startDay, EndDay: endDay})
		return err
	})
	if err != nil {
		return nil, err
	}
	days := []TrafficDay{}
	for _, r := range rows {
		counts := TrafficCounts{r.Sessions, r.CartSessions, r.CheckoutSessions}
		// The grouping set emits the store total (empty channel) first for each day.
		if r.ChannelKey == "" {
			days = append(days, TrafficDay{Day: r.Day, Totals: counts})
		} else {
			day := &days[len(days)-1]
			day.Channels = append(day.Channels, TrafficChannel{r.ChannelKey, counts})
		}
	}
	return days, nil
}

func postgresShopZone(zone string) (string, error) {
	if len(zone) == 6 && (zone[0] == '+' || zone[0] == '-') {
		// A fixed ISO offset; PostgreSQL's POSIX zones use the opposite sign.
		if _, err := time.Parse("15:04", zone[1:]); err == nil {
			if zone[0] == '+' {
				return "UTC-" + zone[1:], nil
			}
			return "UTC+" + zone[1:], nil
		}
	}
	if zone == "" || zone == "Local" {
		return "", errors.New("shop timezone is not configured")
	}
	// Require a zoneinfo name, not a POSIX expression or abbreviation. PostgreSQL
	// owns the tzdata used for both validation and grouping (e.g. CET has DST).
	return ":" + zone, nil
}
