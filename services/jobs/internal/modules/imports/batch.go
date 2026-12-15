// Package imports drives one durable migration page per River delivery.
package imports

import (
	"context"

	"github.com/riverqueue/river"

	"tabcommerce.io/platform/riverqueue"
)

type Worker struct {
	river.WorkerDefaults[riverqueue.WooImportPage]
	Apply func(context.Context, riverqueue.WooImportPage) error
}

func (w *Worker) Work(ctx context.Context, j *river.Job[riverqueue.WooImportPage]) error {
	return w.Apply(ctx, j.Args)
}
