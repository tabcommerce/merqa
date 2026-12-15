package payments

import (
	"context"
	"encoding/json"
	"net/url"
	"strconv"
	"strings"
	"time"
)

func (s *Stripe) Statement(ctx context.Context, start, end time.Time) ([]StatementEntry, error) {
	q := url.Values{"limit": {"100"}, "expand[]": {"data.source"}, "created[gte]": {strconv.FormatInt(start.Unix(), 10)}, "created[lt]": {strconv.FormatInt(end.Unix(), 10)}}
	var rows []StatementEntry
	seen := map[string]bool{}
	disputes := map[string]bool{}
	for page := 0; page < 1000; page++ {
		var list struct {
			Object string
			More   *bool `json:"has_more"`
			Data   []struct {
				ID, Type string
				Category string `json:"reporting_category"`
				Created  int64
				Source   json.RawMessage
			}
		}
		if err := exchange(ctx, s.transport, "GET", "https://api.stripe.com/v1/balance_transactions?"+q.Encode(), s.auth.Clone(), nil, &list); err != nil {
			return nil, err
		}
		if list.More == nil || list.Object != "list" || list.Data == nil {
			return nil, ErrUnknown
		}
		for _, tx := range list.Data {
			if !reference(tx.ID, "txn_") || seen[tx.ID] {
				return nil, ErrUnknown
			}
			seen[tx.ID] = true
			if tx.Type == "adjustment" && tx.Category != "dispute" && tx.Category != "dispute_reversal" {
				continue
			}
			var src struct {
				Object, ID, Status, Currency string
				Amount                       *int64
				Intent                       string `json:"payment_intent"`
			}
			switch tx.Type {
			case "charge", "payment", "refund", "payment_refund", "adjustment":
			default:
				continue
			}
			if json.Unmarshal(tx.Source, &src) != nil {
				return nil, ErrUnknown
			}
			id, status := src.ID, src.Status
			switch src.Object {
			case "charge":
				if src.Intent != "" {
					id = src.Intent
				}
			case "refund":
			case "dispute":
				// Multiple balance movements can refer to the same current case.
				if disputes[id] {
					continue
				}
				disputes[id] = true
				switch status {
				case "lost":
					status = "lost"
				case "won", "warning_closed":
					status = "cleared"
				case "needs_response", "under_review", "warning_needs_response", "warning_under_review":
					status = "open"
				default:
					status = "review"
				}
			default:
				if tx.Type == "adjustment" {
					continue
				}
				return nil, ErrUnknown
			}
			if status == "succeeded" {
				status = "completed"
			}
			cur := strings.ToUpper(src.Currency)
			if !token.MatchString(id) || src.Amount == nil || *src.Amount < 0 || !currency.MatchString(cur) || status == "" || tx.Created <= 0 {
				return nil, ErrUnknown
			}
			rows = append(rows, StatementEntry{id, *src.Amount, cur, status, time.Unix(tx.Created, 0).UTC()})
		}
		if !*list.More {
			return rows, nil
		}
		if len(list.Data) == 0 {
			return nil, ErrUnknown
		}
		q.Set("starting_after", list.Data[len(list.Data)-1].ID)
	}
	return nil, ErrUnknown
}
