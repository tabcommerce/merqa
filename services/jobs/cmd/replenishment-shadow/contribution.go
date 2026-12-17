package main

import (
	"encoding/json"
	"errors"
	"io"
	"strings"
	"time"
)

type cohort struct {
	Merchant, SKU, Channel, Group string
}

type exposure struct {
	cohort
	Customer int64
	At       time.Time
	Entries  []entry
}

type entry struct {
	At                                                       time.Time
	Gross, Shipping, Discount, Tax                           int64
	Goods, Packaging, Fulfillment, Fees, RefundLoss, Support int64
}

type contribution struct {
	cohort
	Mature, Observing int64
	TotalCents        int64
	PerEligibleCents  *int64
}

var errObservation = errors.New("invalid or duplicate contribution observation")

func (e entry) net() (int64, error) {
	// The per-component cap and the decoder's 1 MiB input limit bound
	// both individual and aggregate amounts well below int64 overflow.
	for _, v := range [...]int64{e.Gross, e.Shipping, e.Discount, e.Tax, e.Goods, e.Packaging, e.Fulfillment, e.Fees, e.RefundLoss, e.Support} {
		if v < 0 || v > 1_000_000_000 {
			return 0, errObservation
		}
	}
	return e.Gross + e.Shipping - e.Discount - e.Tax - e.Goods - e.Packaging - e.Fulfillment - e.Fees - e.RefundLoss - e.Support, nil
}

func report(in io.Reader, out io.Writer) error {
	var data struct {
		AsOf      time.Time
		Exposures []exposure
	}
	if err := decode(in, &data); err != nil {
		return err
	}
	if data.AsOf.IsZero() || len(data.Exposures) == 0 {
		return errObservation
	}

	type subject struct {
		merchant, sku string
		customer      int64
	}
	seen := make(map[subject]bool)
	rows := make([]*contribution, 0)
	groups := make(map[cohort]*contribution)
	for _, x := range data.Exposures {
		key := subject{x.Merchant, x.SKU, x.Customer}
		if seen[key] || x.Customer <= 0 || x.At.IsZero() || x.At.After(data.AsOf) ||
			strings.TrimSpace(x.Merchant) == "" || strings.TrimSpace(x.SKU) == "" || strings.TrimSpace(x.Channel) == "" ||
			(x.Group != "reminder" && x.Group != "automatic") {
			return errObservation
		}
		seen[key] = true
		g := groups[x.cohort]
		if g == nil {
			g = &contribution{cohort: x.cohort}
			groups[x.cohort] = g
			rows = append(rows, g)
		}
		cutoff := x.At.Add(56 * 24 * time.Hour)
		var total int64
		for _, e := range x.Entries {
			net, err := e.net()
			if err != nil || e.At.Before(x.At) || e.At.After(data.AsOf) {
				return errObservation
			}
			if e.At.Before(cutoff) {
				total += net
			}
		}
		if data.AsOf.Before(cutoff) {
			g.Observing++
			continue
		}
		g.Mature++
		g.TotalCents += total
	}
	for _, g := range rows {
		if g.Mature > 0 {
			round := g.Mature / 2
			if g.TotalCents < 0 {
				round = -round
			}
			mean := (g.TotalCents + round) / g.Mature
			g.PerEligibleCents = &mean
		}
	}
	return json.NewEncoder(out).Encode(rows)
}
