package reviews

import (
	"context"
	"log/slog"
	"time"

	"github.com/google/uuid"
	"tabcommerce.io/jobs/internal/persistence/postgres/sqlc"
)

// River serializes runs. The cursor orders stores fairly across ticks; only
// committed rows decide whether work remains, including after a restart.
type MediaCleanup struct {
	Worker MediaWorker
	Logger *slog.Logger
	after  uuid.UUID
}

func (s *MediaCleanup) Run(ctx context.Context) {
	w := s.Worker
	objects := w.Publisher.Private.Bucket != ""
	steps := []func(context.Context, uuid.UUID) (bool, error){w.ReapBuyerDraft, w.ReapOne}
	if objects {
		steps = append(steps, w.CleanupOne)
	}
	q := sqlc.New(w.DB)
	for ctx.Err() == nil {
		page, err := q.DueReviewCleanupStores(ctx, sqlc.DueReviewCleanupStoresParams{AfterStore: s.after, WithObjects: objects})
		if err != nil {
			s.Logger.Error("listing due review cleanup failed", "error", err)
			return
		}
		if len(page) == 0 {
			s.after = uuid.Nil
			return
		}
		for _, store := range page {
			if ctx.Err() != nil {
				return
			}
			for _, step := range steps {
				one, cancel := context.WithTimeout(ctx, 5*time.Second)
				for range 16 {
					changed, err := step(one, store)
					if err != nil {
						s.Logger.Error("review media cleanup incomplete", "store", store, "error", err)
						break
					}
					if !changed || one.Err() != nil {
						break
					}
				}
				cancel()
			}
			s.after = store
		}
	}
}
