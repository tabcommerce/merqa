package discounts

import (
	"context"

	"tabcommerce.io/api/internal/modules/audit"
)

func (s *Service) CreateOnce(ctx context.Context, actor audit.Actor, key string, in DiscountInput) (Discount, error) {
	return Discount{}, ErrWritesUnavailable
}

func (s *Service) CreateFromAdmin(ctx context.Context, actor audit.Actor, key string, in DiscountInput) (Discount, error) {
	return Discount{}, ErrWritesUnavailable
}

// AutomaticCodePrefix starts the internal code of every automatic discount.
const AutomaticCodePrefix = "merqa-auto-"

func (s *Service) UpdateAt(ctx context.Context, actor audit.Actor, id int64, version string, in DiscountInput) (Discount, error) {
	return Discount{}, ErrWritesUnavailable
}

func (s *Service) End(ctx context.Context, actor audit.Actor, id int64, version string) (Discount, error) {
	return Discount{}, ErrWritesUnavailable
}

func (s *Service) DeleteAt(ctx context.Context, actor audit.Actor, id int64, version string) error {
	return ErrWritesUnavailable
}

func Versioned(d Discount) (Discount, error) {
	if d.Version == "" {
		return Discount{}, ErrWritesUnavailable
	}
	return d, nil
}
