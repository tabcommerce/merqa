package payments

import (
	"context"
	"net/url"
	"strconv"
	"strings"
	"time"
)

func (p *PayPalDirect) Statement(ctx context.Context, start, end time.Time) ([]StatementEntry, error) {
	q := url.Values{"start_date": {start.UTC().Format(time.RFC3339)}, "end_date": {end.Add(-time.Second).UTC().Format(time.RFC3339)}, "page_size": {"100"}, "fields": {"transaction_info"}}
	var rows []StatementEntry
	var pages, received int
	var total *int
	for page := 1; page <= 1000; page++ {
		q.Set("page", strconv.Itoa(page))
		var list struct {
			Page       int
			TotalPages *int `json:"total_pages"`
			TotalItems *int `json:"total_items"`
			Details    []struct {
				Info struct {
					ID     string       `json:"transaction_id"`
					Event  string       `json:"transaction_event_code"`
					Status string       `json:"transaction_status"`
					Amount paypalAmount `json:"transaction_amount"`
					At     time.Time    `json:"transaction_initiation_date"`
				} `json:"transaction_info"`
			} `json:"transaction_details"`
		}
		if err := p.request(ctx, "GET", "/v1/reporting/transactions?"+q.Encode(), "", nil, &list); err != nil {
			return nil, err
		}
		if list.TotalPages == nil || list.Page != page {
			return nil, ErrUnknown
		}
		if page == 1 {
			pages = *list.TotalPages
			if pages == 0 {
				// Omitted details need an explicit zero count. An empty array is also conclusive.
				if len(list.Details) != 0 || (list.TotalItems == nil && list.Details == nil) ||
					(list.TotalItems != nil && *list.TotalItems != 0) {
					return nil, ErrUnknown
				}
				return p.statementDisputes(ctx, start, end, rows)
			}
		}
		if pages < page || *list.TotalPages != pages || len(list.Details) == 0 {
			return nil, ErrUnknown
		}
		if list.TotalItems != nil {
			if total != nil && *total != *list.TotalItems {
				return nil, ErrUnknown
			}
			total = list.TotalItems
		}
		// Count the raw report before filtering out movements the ledger does not track.
		received += len(list.Details)
		if total != nil && ((page < pages && received >= *total) || (page == pages && received != *total)) {
			return nil, ErrUnknown
		}
		for _, d := range list.Details {
			v := d.Info
			debit := strings.HasPrefix(v.Amount.Value, "-")
			capture := strings.HasPrefix(v.Event, "T00") && !debit
			refund := (v.Event == "T1107" || v.Event == "T1120") && debit
			if !capture && !refund {
				continue
			}
			status := map[string]string{"S": "completed", "P": "pending", "D": "failed", "V": "reversed"}[v.Status]
			v.Amount.Value = strings.TrimPrefix(v.Amount.Value, "-")
			n, ok := v.Amount.minor(v.Amount.Currency)
			if v.Amount.Currency == "JPY" {
				whole, frac, _ := strings.Cut(v.Amount.Value, ".")
				var err error
				n, err = strconv.ParseInt(whole, 10, 64)
				ok = err == nil && strings.Trim(frac, "0") == ""
			}
			if !ok || n < 0 || !currency.MatchString(v.Amount.Currency) || !token.MatchString(v.ID) || v.At.IsZero() || status == "" {
				return nil, ErrUnknown
			}
			rows = append(rows, StatementEntry{v.ID, n, v.Amount.Currency, status, v.At})
		}
		if page == pages {
			return p.statementDisputes(ctx, start, end, rows)
		}
	}
	return nil, ErrUnknown
}

// Reporting hold entries use movement IDs. The disputes API supplies the case IDs
// stored in the ledger, including a decision on an older captured payment.
func (p *PayPalDirect) statementDisputes(ctx context.Context, start, end time.Time, rows []StatementEntry) ([]StatementEntry, error) {
	const path = "/v1/customer/disputes"
	q := url.Values{"page_size": {"50"}, "update_time_after": {start.UTC().Format(time.RFC3339)}, "update_time_before": {end.UTC().Format(time.RFC3339)}}
	seen := map[string]bool{}
	for page := 0; page < 1000; page++ {
		var list struct {
			Items []struct {
				paypalDispute
				Amount  paypalAmount `json:"dispute_amount"`
				Updated time.Time    `json:"update_time"`
			}
			Links []paypalLink
		}
		if err := p.request(ctx, "GET", path+"?"+q.Encode(), "", nil, &list); err != nil {
			return nil, err
		}
		if list.Items == nil {
			return nil, ErrUnknown
		}
		for _, d := range list.Items {
			n, ok := d.Amount.minor(d.Amount.Currency)
			if !token.MatchString(d.ID) || d.Updated.IsZero() || d.Status == "" || !ok || !currency.MatchString(d.Amount.Currency) {
				return nil, ErrUnknown
			}
			state := DisputeOpen
			switch d.Status {
			case "RESOLVED":
				if d.Outcome.Code == "" {
					var detail paypalDispute
					if err := p.request(ctx, "GET", path+"/"+d.ID, "", nil, &detail); err != nil {
						return nil, err
					}
					if detail.ID != d.ID || detail.Status != "RESOLVED" {
						return nil, ErrMismatch
					}
					d.Outcome = detail.Outcome
				}
				switch d.Outcome.Code {
				case "RESOLVED_BUYER_FAVOUR", "ACCEPTED":
					state = DisputeLost
				case "RESOLVED_SELLER_FAVOUR", "CANCELED_BY_BUYER":
					state = DisputeCleared
				default:
					state = DisputeReview
				}
			case "RESOLVED_WITH_APPEAL", "OPEN", "WAITING_FOR_BUYER_RESPONSE", "WAITING_FOR_SELLER_RESPONSE", "UNDER_REVIEW":
			default:
				state = DisputeReview
			}
			rows = append(rows, StatementEntry{d.ID, n, d.Amount.Currency, string(state), d.Updated})
		}
		next := ""
		for _, l := range list.Links {
			if l.Rel != "next" {
				continue
			}
			u, err := url.Parse(l.Href)
			if err != nil || u.Path != path || next != "" {
				return nil, ErrUnknown
			}
			next = u.Query().Get("next_page_token")
			if next == "" || len(next) > 255 || seen[next] {
				return nil, ErrUnknown
			}
		}
		if next == "" {
			return rows, nil
		}
		seen[next] = true
		q.Set("next_page_token", next)
	}
	return nil, ErrUnknown
}
