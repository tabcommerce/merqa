package analytics

import (
	"context"
	"github.com/google/uuid"
	"tabcommerce.io/api/internal/persistence/postgres/sqlc"
)

type DailyConsent struct {
	Market   string `json:"market"`
	Day      string `json:"day"`
	Shown    int64  `json:"shown"`
	Accepted int64  `json:"accepted"`
	Rejected int64  `json:"rejected"`
}

func (s *Service) ConsentReport(ctx context.Context, store uuid.UUID) ([]DailyConsent, error) {
	rows, err := sqlc.New(s.deps.DB).ListDailyConsent(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]DailyConsent, 0, len(rows))
	for _, r := range rows {
		out = append(out, DailyConsent{Market: r.Market, Day: r.Day, Shown: r.Shown, Accepted: r.Accepted, Rejected: r.Rejected})
	}
	return out, nil
}
