package reviews

import (
	"context"
	"encoding/json"

	"github.com/google/uuid"
	model "tabcommerce.io/domain/reviews"
	"tabcommerce.io/jobs/internal/persistence/postgres/sqlc"
)

const purchasePageSize = 50

func (s *Service) purchases(ctx context.Context, store uuid.UUID, after, before int64, page int) ([]model.Purchase, error) {
	rows, err := sqlc.New(s.DB).NativeInvitationOrders(ctx, sqlc.NativeInvitationOrdersParams{AfterTime: after, BeforeTime: before, SkipRows: int64(page-1) * purchasePageSize})
	if err != nil {
		return nil, err
	}
	items := make([]model.Purchase, 0, len(rows))
	for _, r := range rows {
		p := model.Purchase{OrderID: r.ID, Number: r.Number, CustomerID: r.Customer, Email: r.Email, Name: r.Name, Status: "completed", CompletedAt: r.Completed, Binding: r.Binding}
		if err := json.Unmarshal(r.Items, &p.Items); err != nil {
			return nil, err
		}
		items = append(items, p)
	}
	return items, nil
}
