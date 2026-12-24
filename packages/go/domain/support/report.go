package support

import (
	"context"
	"time"

	db "tabcommerce.io/domain/support/internal/supportdb"
)

// Lookup intersects message criteria on the same retained message. Visitor
// origin fields must never be used as verified purchase history.
type Lookup struct {
	CustomerID string `json:"customer_id,omitempty" maxLength:"19"`
	OrderID    string `json:"order_id,omitempty" maxLength:"19"`
	ProductID  string `json:"product_id,omitempty" maxLength:"19"`
	VariantID  string `json:"variant_id,omitempty" maxLength:"19"`
	Market     string `json:"market,omitempty" maxLength:"48"`
	Language   string `json:"language,omitempty" maxLength:"48"`
	Reason     string `json:"reason,omitempty" maxLength:"48"`
	Outcome    string `json:"outcome,omitempty" maxLength:"48"`
	Tag        string `json:"tag,omitempty" maxLength:"48"`
	Owner      string `json:"owner,omitempty" maxLength:"96"`
	Status     string `json:"status,omitempty" enum:"open,done,overdue"`
	Before     string `json:"before,omitempty" maxLength:"128"`
	Limit      int32  `json:"limit,omitempty" minimum:"1" maximum:"50"`
}

func (s *Service) Lookup(ctx context.Context, f Lookup) (Page, error) {
	if f.Limit == 0 {
		f.Limit = 25
	}
	p := db.LookupParams{CustomerID: optionalID(f.CustomerID), OrderID: optionalID(f.OrderID), ProductID: optionalID(f.ProductID), VariantID: optionalID(f.VariantID), Market: f.Market, Language: f.Language, Reason: f.Reason, Outcome: f.Outcome, Tag: f.Tag, Owner: f.Owner, Status: f.Status}
	if f.Limit < 1 || f.Limit > 50 || len(f.Before) > 128 || min(p.CustomerID, p.OrderID, p.ProductID, p.VariantID) < 0 ||
		!validCode(f.Market) || !validCode(f.Language) || !validCode(f.Reason) || !validCode(f.Outcome) || !validCode(f.Tag) || !validNote(f.Owner, 96) ||
		(f.Status != "" && f.Status != "open" && f.Status != "done" && f.Status != "overdue") {
		return Page{}, ErrInvalid
	}
	p.ByMessage = p.CustomerID != 0 || p.OrderID != 0 || p.ProductID != 0 || p.VariantID != 0 || p.Market != "" || p.Language != ""
	p.ByRecord = p.Reason != "" || p.Outcome != "" || p.Tag != "" || p.Owner != "" || p.Status != ""
	if !p.ByMessage && !p.ByRecord {
		return Page{}, ErrInvalid
	}
	in := ListInput{Limit: f.Limit, Before: f.Before}
	cursor, err := inboxCursor(in)
	if err != nil {
		return Page{}, err
	}
	p.BeforeAt, p.BeforeID, p.PageSize = cursor.BeforeAt, cursor.BeforeID, cursor.PageSize
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	rows, err := db.New(s.db).Lookup(ctx, p)
	if err != nil {
		return Page{}, err
	}
	return inboxPage(in, rows), nil
}

// Rollup materializes at most one missing complete UTC day per cleanup run.
func (s *Service) Rollup(ctx context.Context) error {
	q := db.New(s.db)
	if err := q.PruneDaily(ctx); err != nil {
		return err
	}
	return q.DailyRollup(ctx)
}

type SupportPerformance struct {
	Inquiries             int64    `json:"inquiries"`
	Replied               int64    `json:"replied"`
	Resolved              int64    `json:"resolved"`
	MeanFirstReplySeconds *float64 `json:"mean_first_reply_seconds,omitempty"`
	MeanHandlingSeconds   *float64 `json:"mean_handling_seconds,omitempty"`
	UnresolvedRate        *float64 `json:"unresolved_rate,omitempty"`
}
type DailyPerformance struct {
	Day string `json:"day"`
	SupportPerformance
}
type SupportReport struct {
	Retained SupportPerformance `json:"retained"`
	Daily    []DailyPerformance `json:"daily"`
}

func ratio(n, d int64) *float64 {
	if d == 0 {
		return nil
	}
	v := float64(n) / float64(d)
	return &v
}
func performance(inquiries, replied, resolved, first, total, unresolved int64) SupportPerformance {
	return SupportPerformance{Inquiries: inquiries, Replied: replied, Resolved: resolved, MeanFirstReplySeconds: ratio(first, replied), MeanHandlingSeconds: ratio(total, resolved), UnresolvedRate: ratio(unresolved, inquiries)}
}
func (s *Service) Report(ctx context.Context, days int32) (SupportReport, error) {
	var out SupportReport
	if days < 1 || days > 395 {
		return out, ErrInvalid
	}
	ctx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	q := db.New(s.db)
	r, err := q.PeriodReport(ctx, days)
	if err != nil {
		return out, err
	}
	out.Retained = performance(r.Inquiries, r.Replied, r.Resolved, r.FirstReplySeconds, r.HandlingSeconds, r.CurrentlyUnresolved)
	rows, err := q.DailyReport(ctx, days)
	if err != nil {
		return out, err
	}
	out.Daily = make([]DailyPerformance, 0, len(rows))
	for _, v := range rows {
		out.Daily = append(out.Daily, DailyPerformance{Day: v.Day.Time.Format(time.DateOnly), SupportPerformance: performance(v.Inquiries, v.Replied, v.Resolved, v.FirstReplySeconds, v.HandlingSeconds, v.Inquiries-v.Resolved)})
	}
	return out, nil
}
