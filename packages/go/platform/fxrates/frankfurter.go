// Package fxrates reads public daily observations; it does not price products.
package fxrates

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"
)

const Endpoint = "https://api.frankfurter.dev/v2/rates"
const Provider = "frankfurter"
const MaxAge = 7 * 24 * time.Hour

var currency = regexp.MustCompile(`^[A-Z]{3}$`)
var decimal = regexp.MustCompile(`^[0-9]{1,9}(\.[0-9]{1,10})?$`)

type Quote struct {
	Rate string
	Date string
}
type Snapshot struct{ Rates map[string]Quote }
type Client struct {
	HTTP *http.Client
	URL  string
}

func (c *Client) Fetch(ctx context.Context, now time.Time) (Snapshot, error) {
	endpoint := c.URL
	if endpoint == "" {
		endpoint = Endpoint
	}
	u, err := url.Parse(endpoint)
	if err != nil {
		return Snapshot{}, errors.New("invalid FX provider URL")
	}
	q := u.Query()
	q.Set("base", "USD")
	u.RawQuery = q.Encode()
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return Snapshot{}, errors.New("invalid FX provider request")
	}
	client := http.Client{Timeout: 15 * time.Second}
	if c.HTTP != nil {
		client = *c.HTTP
	}
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	resp, err := client.Do(req)
	if err != nil {
		return Snapshot{}, errors.New("FX provider unavailable")
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return Snapshot{}, fmt.Errorf("FX provider status %d", resp.StatusCode)
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, (1<<20)+1))
	if err != nil || len(raw) > 1<<20 {
		return Snapshot{}, errors.New("FX response exceeds limit or is incomplete")
	}
	var rows []struct {
		Date  string      `json:"date"`
		Base  string      `json:"base"`
		Quote string      `json:"quote"`
		Rate  json.Number `json:"rate"`
	}
	if err = json.Unmarshal(raw, &rows); err != nil || len(rows) == 0 || len(rows) > 500 {
		return Snapshot{}, errors.New("invalid FX response")
	}
	s := Snapshot{Rates: map[string]Quote{}}
	// One odd observation costs only its currency (skipped, as non-ISO-4217 quotes like
	// AAVE/USDC are): stores on other currencies still get today's rates. A currency quoted
	// twice is ambiguous and dropped. Only a USD row that is not 1, or nothing usable, fails.
	dropped := map[string]bool{}
	for _, r := range rows {
		if !currency.MatchString(r.Quote) {
			continue
		}
		d, e := time.Parse(time.DateOnly, r.Date)
		rate, ok := new(big.Rat).SetString(r.Rate.String())
		valid := r.Base == "USD" && e == nil && !d.After(day(now)) && ok && rate.Sign() > 0 && decimal.MatchString(r.Rate.String())
		if r.Quote == "USD" {
			if r.Base == "USD" && (!ok || rate.Cmp(big.NewRat(1, 1)) != 0) {
				return Snapshot{}, errors.New("invalid FX observation")
			}
			continue // USD is set to 1 below
		}
		if _, dup := s.Rates[r.Quote]; dup || dropped[r.Quote] || !valid {
			delete(s.Rates, r.Quote)
			dropped[r.Quote] = true
			continue
		}
		s.Rates[r.Quote] = Quote{Rate: r.Rate.String(), Date: r.Date}
	}
	if len(s.Rates) == 0 {
		return Snapshot{}, errors.New("invalid FX response")
	}
	s.Rates["USD"] = Quote{Rate: "1", Date: now.UTC().Format(time.DateOnly)}
	return s, nil
}

func day(t time.Time) time.Time { return t.UTC().Truncate(24 * time.Hour) }

// Cross uses the older observation date so mixed provider dates cannot hide stale data.
func (s Snapshot) Cross(base, quote string, now time.Time) (string, string, error) {
	a, aok := s.Rates[base]
	b, bok := s.Rates[quote]
	if !aok || !bok {
		return "", "", errors.New("unsupported_currency")
	}
	oldest := day(now)
	for _, q := range []Quote{a, b} {
		d, err := time.Parse(time.DateOnly, q.Date)
		if err != nil || d.After(day(now)) || day(now).Sub(d) > MaxAge {
			return "", "", errors.New("stale_quote")
		}
		if d.Before(oldest) {
			oldest = d
		}
	}
	x, xok := new(big.Rat).SetString(a.Rate)
	y, yok := new(big.Rat).SetString(b.Rate)
	if !xok || !yok || x.Sign() <= 0 || y.Sign() <= 0 {
		return "", "", errors.New("invalid_rate")
	}
	value := new(big.Rat).Quo(y, x).FloatString(10)
	value = strings.TrimRight(strings.TrimRight(value, "0"), ".")
	if value == "0" || !decimal.MatchString(value) {
		return "", "", errors.New("invalid_rate")
	}
	return value, oldest.Format(time.DateOnly), nil
}
