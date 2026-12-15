package fence

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
	"golang.org/x/sync/singleflight"
)

// IdleProbe observes ownership without acquiring or extending a lease. The
// startup connection budget is available after Acquire has closed its pool.
// This connection never runs business operations or enters a runtime pool.
func IdleProbe(runtime context.Context) func(context.Context) error {
	b, ok := runtime.Value(bindingKey{}).(binding)
	if !ok {
		return nil
	}
	cfg := b.lease.db.Config().ConnConfig
	cfg.RuntimeParams["application_name"] = "merqa-readiness"
	slots := b.lease.Slots()
	var names, holders []string
	var epochs []int64
	for _, s := range slots {
		names = append(names, s.Slot)
		holders = append(holders, s.Holder)
		epochs = append(epochs, s.Epoch)
	}
	var flight singleflight.Group
	check := func() (any, error) {
		ctx, cancel := context.WithTimeout(runtime, 2*time.Second)
		defer cancel()
		conn, err := pgx.ConnectConfig(ctx, cfg)
		if err != nil {
			return nil, err
		}
		defer conn.Close(ctx)
		// A probe never admits a session. Report contention immediately;
		// a real checkout still waits for the lock and takes a fresh snapshot.
		var available bool
		var missing int64
		err = conn.QueryRow(ctx, `SELECT pg_catalog.pg_try_advisory_xact_lock_shared($1)
			AND NOT current_setting('transaction_read_only')::boolean,
			COALESCE((SELECT expected.ord FROM unnest($2::text[], $3::text[], $4::bigint[])
				WITH ORDINALITY AS expected(slot, holder, fence, ord)
				LEFT JOIN public.runtime_lease USING (slot, holder, fence)
				WHERE runtime_lease.slot IS NULL LIMIT 1), 0)`,
			pgx.QueryExecModeExec, admissionLock, names, holders, epochs).Scan(&available, &missing)
		if err != nil {
			return nil, err
		}
		if !available {
			return nil, errors.New("runtime database unavailable for writes or takeover in progress")
		}
		if missing != 0 {
			s := slots[missing-1]
			lost := &LostError{Slot: s.Slot, Epoch: s.Epoch}
			b.lost(lost)
			return nil, lost
		}
		return nil, nil
	}
	return func(ctx context.Context) error {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case result := <-flight.DoChan("readiness", check):
			return result.Err
		}
	}
}
