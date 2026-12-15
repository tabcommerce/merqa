package externalapps

import (
	"context"
	"log/slog"
	"tabcommerce.io/api/internal/persistence/postgres/sqlc"
)

// Advance one committed batch. Jobs drains the same queue on the retention wake.
func (s *Service) PurgeDue(ctx context.Context) {
	if s == nil || s.db == nil {
		return
	}
	n, err := sqlc.New(s.db).PurgeAppFields(ctx)
	if err != nil || n < 0 {
		slog.ErrorContext(ctx, "application data cleanup failed or overdue", "error", err)
	}
}
