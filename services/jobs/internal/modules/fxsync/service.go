// Package fxsync applies daily FX rates to the local markets document.
package fxsync

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"math"
	"strconv"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"tabcommerce.io/jobs/internal/persistence/postgres/sqlc"
	"tabcommerce.io/platform/fxrates"
)

const (
	// maxMove is how far a quote may be from the effective rate and still be applied.
	maxMove = 0.2
	// stamp is how provenance times are written (PHP's date('c') in UTC, as Bridge wrote them).
	stamp = "2006-01-02T15:04:05+00:00"
)

type Service struct {
	Provider   *fxrates.Client
	DB         *pgxpool.Pool
	Logger     *slog.Logger
	Now        func() time.Time
	mu         sync.Mutex
	cached     fxrates.Snapshot
	fetchedDay string
}

// snapshot is the day's observations: fetched once, reused by later runs the
// same UTC day in this process. A failed fetch is retried by the next run,
// and is recorded on automatic markets without changing their rates.
func (s *Service) snapshot(ctx context.Context, now time.Time) (fxrates.Snapshot, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	today := now.UTC().Format(time.DateOnly)
	if s.fetchedDay == today {
		return s.cached, nil
	}
	fetched, err := s.Provider.Fetch(ctx, now)
	if err != nil {
		s.Logger.Warn("FX snapshot fetch failed", "error", err)
		return fxrates.Snapshot{}, err
	}
	s.cached, s.fetchedDay = fetched, today
	return fetched, nil
}

// Run applies today's rates to the local markets document. A later revision
// wins if the merchant edits the document while the provider call is in flight.
func (s *Service) Run(ctx context.Context) {
	q := sqlc.New(s.DB)
	row, err := q.AutomaticMarketDocument(ctx)
	if errors.Is(err, pgx.ErrNoRows) {
		return
	}
	if err != nil {
		s.Logger.Error("reading automatic markets failed", "error", err)
		return
	}
	now := s.Now()
	quotes, fetchErr := s.snapshot(ctx, now)
	out, ok := apply(row.Markets, row.Fx, quotes, fetchErr != nil, now)
	if !ok {
		return
	}
	written, err := q.WriteMarketRates(ctx, sqlc.WriteMarketRatesParams{Version: row.Version, Markets: out.rows, Fx: out.fx, RatesChanged: out.ratesChanged})
	if err != nil {
		s.Logger.Error("writing market rates failed", "error", err)
		return
	}
	if out.refused > 0 || !written || fetchErr != nil {
		s.Logger.Warn("market FX sync kept some effective rates", "quotes_refused", out.refused, "document_changed", !written, "provider_unavailable", fetchErr != nil)
	}
}

// applied is a markets document after a sync: its rows and provenance,
// whether a rate changed, and how many markets kept their rate for a reason.
type applied struct {
	rows, fx     json.RawMessage
	ratesChanged bool
	refused      int
}

// apply is markets-automation.md "On the platform" for one document. For each
// non-primary market on an automatic rate that has its own currency: the quote
// is the cross rate from the shop currency (Store default's) to the market's;
// it is applied when it is fresh, not older than the one applied before, and
// within maxMove of the effective rate; otherwise its reason is recorded and
// the rate kept. A market's first observation, also after its currency or the
// shop's changed, has nothing to compare with and is applied. ok is false for a
// document the sync has nothing to write to.
func apply(storedRows, storedFX []byte, quotes fxrates.Snapshot, providerDown bool, now time.Time) (out applied, ok bool) {
	var rows []map[string]json.RawMessage
	fx := map[string]map[string]any{}
	if json.Unmarshal(storedRows, &rows) != nil {
		return out, false
	}
	// A provenance map that is not an object (an empty PHP list) starts over.
	_ = json.Unmarshal(storedFX, &fx)
	if fx == nil {
		fx = map[string]map[string]any{}
	}
	shop := ""
	for _, row := range rows {
		if flag(row["primary"]) {
			shop = text(row["currency"])
		}
	}
	if shop == "" {
		return out, false
	}
	today := now.UTC().Format(time.DateOnly)
	oldest := now.UTC().Add(-fxrates.MaxAge).Format(time.DateOnly)
	checked := now.UTC().Format(stamp)
	touched := false
	for _, row := range rows {
		id, currency := text(row["id"]), text(row["currency"])
		if flag(row["primary"]) || text(row["rate_mode"]) != "automatic" || inheritsCurrency(row) || id == "" {
			continue
		}
		touched = true
		previous := fx[id]
		if base, has := previous["base"].(string); has && base != shop {
			previous = nil
		}
		if was, has := previous["currency"].(string); has && was != currency {
			previous = nil
		}
		state := map[string]any{}
		for key, value := range previous {
			state[key] = value
		}
		for key, value := range map[string]any{"base": shop, "currency": currency} {
			if _, has := state[key]; !has {
				state[key] = value
			}
		}
		rate, date, reason := "", "", ""
		if providerDown {
			reason = "provider_unavailable"
		} else {
			var err error
			if rate, date, err = quotes.Cross(shop, currency, now); err != nil {
				reason = err.Error() // unsupported_currency, stale_quote or invalid_rate
			}
		}
		appliedDate, hasDate := previous["date"].(string)
		effective := text(row["rate"])
		switch {
		case reason != "":
		case date > today || date < oldest:
			reason = "stale_quote"
		case date < appliedDate:
			reason = "older_quote"
		case hasDate && jumps(rate, effective):
			reason = "rate_jump"
		}
		state["checked_at"], state["error"] = checked, reason
		if reason != "" {
			state["status"] = "failed"
			out.refused++
		} else {
			state["status"], state["provider"], state["date"] = "current", fxrates.Provider, date
			if _, has := state["updated_at"]; rate != effective || !has {
				state["updated_at"] = checked
			}
			if rate != effective {
				row["rate"], _ = json.Marshal(rate)
				out.ratesChanged = true
			}
		}
		fx[id] = state
	}
	if !touched {
		return out, false
	}
	var err error
	if out.rows, err = json.Marshal(rows); err != nil {
		return out, false
	}
	if out.fx, err = json.Marshal(fx); err != nil {
		return out, false
	}
	return out, true
}

// jumps reports a quote more than maxMove away from the effective rate. A
// market without a usable effective rate has nothing to protect.
func jumps(quote, effective string) bool {
	q, qErr := strconv.ParseFloat(quote, 64)
	e, eErr := strconv.ParseFloat(effective, 64)
	if qErr != nil || eErr != nil || e <= 0 {
		return false
	}
	return math.Abs(q/e-1) > maxMove
}

// inheritsCurrency reports a market that reads its source's currency and
// rate. A row without a policy (a legacy market) has its own.
func inheritsCurrency(row map[string]json.RawMessage) bool {
	var policy struct {
		Currency string `json:"currency"`
	}
	return json.Unmarshal(row["inheritance"], &policy) == nil && policy.Currency == "inherit"
}

// text is a JSON string, or a JSON number as written (an old row's rate).
func text(raw json.RawMessage) string {
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return s
	}
	var n json.Number
	if json.Unmarshal(raw, &n) == nil {
		return n.String()
	}
	return ""
}

func flag(raw json.RawMessage) bool {
	var b bool
	return json.Unmarshal(raw, &b) == nil && b
}
