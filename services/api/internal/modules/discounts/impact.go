package discounts

import (
	"context"

	"github.com/google/uuid"
)

func (s *Service) PriorPriceImpactPreview(ctx context.Context, store uuid.UUID, id int64, in DiscountInput) (PriorPriceImpact, error) {
	return PriorPriceImpact{}, ErrWritesUnavailable
}
