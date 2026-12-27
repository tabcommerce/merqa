package orders

import (
	"context"
	"encoding/json"
	"time"

	"tabcommerce.io/api/internal/persistence/postgres/sqlc"
)

type PostedRefund struct {
	ID          int64              `json:"id"`
	Currency    string             `json:"currency"`
	Amount      string             `json:"amount"`
	DateCreated time.Time          `json:"date_created"`
	Lines       []PostedAllocation `json:"lines"`
}
type PostedAllocation struct {
	LineID   int64  `json:"line_id"`
	Shipping bool   `json:"shipping"`
	Quantity int64  `json:"quantity"`
	Net      string `json:"net"`
	Tax      string `json:"tax"`
}

func (s *Service) PostedRefunds(ctx context.Context, id, last int64, limit int) ([]PostedRefund, error) {
	rows, err := sqlc.New(s.deps.DB).ERPPostedRefunds(ctx, sqlc.ERPPostedRefundsParams{OrderID: id, LastID: last, PageSize: int32(limit)})
	if err != nil {
		return nil, err
	}
	if len(rows) == 0 {
		return nil, ErrNotFound
	}
	out := make([]PostedRefund, 0, len(rows))
	for _, r := range rows {
		if r.RefundID == 0 {
			continue
		}
		d := int(r.Decimals)
		lines := []PostedAllocation{}
		if err := json.Unmarshal(r.Lines, &lines); err != nil {
			return nil, err
		}
		for i := range lines {
			lines[i].Net = amount(lines[i].Net, d)
			lines[i].Tax = amount(lines[i].Tax, d)
		}
		out = append(out, PostedRefund{ID: r.RefundID, Currency: r.Currency, Amount: amount(r.Amount, d), DateCreated: r.Posted.Time.UTC(), Lines: lines})
	}
	return out, nil
}
