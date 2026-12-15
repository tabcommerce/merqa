package shippinglabels

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/riverqueue/river"

	"tabcommerce.io/jobs/internal/persistence/postgres/sqlc"
	"tabcommerce.io/platform/riverqueue"
	"tabcommerce.io/platform/sealedbox"
	labels "tabcommerce.io/platform/shippinglabels"
	"tabcommerce.io/platform/shippinglabels/sendcloud"
	"tabcommerce.io/platform/shippinglabels/shippo"
)

type Worker struct {
	river.WorkerDefaults[labels.ReconcileArgs]
	q         *sqlc.Queries
	keys      *sealedbox.PrivateKey
	providers map[string]labels.Provider
}

func New(db *pgxpool.Pool, keys *sealedbox.PrivateKey) *Worker {
	return &Worker{q: sqlc.New(db), keys: keys, providers: map[string]labels.Provider{"shippo": shippo.New(), "sendcloud": sendcloud.New()}}
}

func (w *Worker) Work(ctx context.Context, job *river.Job[labels.ReconcileArgs]) error {
	row, err := w.q.GetShippingLabel(ctx, job.Args.LabelID)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	if row.Status != "requested" && row.Status != "void_requested" {
		return nil
	}
	if delay := time.Until(row.UpdatedAt.Add(labels.RecoveryDelay)); delay > 0 {
		return river.JobSnooze(delay)
	}
	cred, err := w.q.GetLabelCredential(ctx, row.Provider)
	if err != nil {
		return err
	}
	c, err := labels.OpenCredential(w.keys, row.Provider, cred.SealedCredentials)
	if err != nil {
		return err
	}
	var rec labels.Receipt
	if err = json.Unmarshal(row.Receipt, &rec); err != nil {
		return err
	}
	rec.State = row.Status
	call, cancel := context.WithTimeout(ctx, 45*time.Second)
	defer cancel()
	if err = labels.Resolve(call, w.providers[row.Provider], c.Key, &rec); err != nil {
		return river.JobSnooze(labels.RecoveryDelay)
	}
	raw, err := rec.Stored()
	if err != nil {
		return err
	}
	_, err = w.q.SaveLabelOutcome(ctx, sqlc.SaveLabelOutcomeParams{ID: row.ID, PreviousStatus: row.Status, Revision: row.UpdatedAt, NextStatus: rec.State, ShipmentID: rec.TransactionID, Tracking: rec.TrackingNumber, Reason: rec.Reason, Details: raw})
	if err != nil {
		return err
	}
	if rec.State == "requested" || rec.State == "void_requested" {
		return river.JobSnooze(labels.RecoveryDelay)
	}
	return nil
}

// Resume inserts delayed recovery work for restored pending rows, whose original River jobs
// belonged to the source process. Keyset pages release their connections before enqueuing.
func (w *Worker) Resume(ctx context.Context, queue *riverqueue.Client) error {
	var after int64
	for {
		ids, err := w.q.UnresolvedLabelIDs(ctx, after)
		if err != nil {
			return err
		}
		for _, id := range ids {
			if _, err = queue.Insert(ctx, labels.ReconcileArgs{LabelID: id}, &river.InsertOpts{Queue: "periodic", UniqueOpts: river.UniqueOpts{ByArgs: true}}); err != nil {
				return err
			}
			after = id
		}
		if len(ids) < 256 {
			return nil
		}
	}
}
