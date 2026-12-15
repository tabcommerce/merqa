package fence

import (
	"context"
	"errors"
	"fmt"
	"os"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// ErrRunning refuses a release when a runtime session or locked witness indicates a live holder.
var ErrRunning = errors.New("instance_running: a runtime session or locked lease witness is still present")

// UnprovenError refuses a release of a live lease nobody proved to be ownerless.
type UnprovenError struct {
	Slot, Holder string
	Epoch        int64
	// Remaining is how long the lease still runs: after it, a starting instance takes over anyway.
	Remaining time.Duration
}

func (e *UnprovenError) Error() string {
	return fmt.Sprintf("lease_held: slot %s is held for another %s and its holder is not proven to have exited", e.Slot, e.Remaining.Round(time.Second))
}

// Released is one lease this call ended early.
type Released struct {
	Slot   string `json:"slot"`
	Holder string `json:"holder"`
	Epoch  int64  `json:"epoch"`
	// Proof identifies the local kernel witness used for this holder.
	Proof string `json:"proof"`
}

// ReleaseStopped ends the unexpired leases of an instance that no longer runs, so its successor
// starts without waiting them out: the leases a point-in-time copy of a database carries belong to
// the process that was serving when the copy was taken.
//
// A lease is released only with proof that nobody holds it: its holder's witness in witnessDir
// (same kernel, see witness.go). Connected runtime sessions also veto release. The successor
// increments the retained epoch on acquisition. Expired leases require no action.
func ReleaseStopped(ctx context.Context, db *pgxpool.Pool, witnessDir string) ([]Released, error) {
	out := []Released{}
	var proofs []*os.File
	defer func() {
		for _, f := range proofs {
			_ = f.Close()
		}
	}()
	err := pgx.BeginTxFunc(ctx, db, pgx.TxOptions{IsoLevel: pgx.ReadCommitted}, func(tx pgx.Tx) error {
		// The lock every connecting runtime session takes shared: none is admitted while this decides.
		if _, err := tx.Exec(ctx, "SELECT pg_catalog.pg_advisory_xact_lock($1)", admissionLock); err != nil {
			return err
		}
		var sessions int
		if err := tx.QueryRow(ctx, `SELECT count(*) FROM pg_catalog.pg_stat_activity a
 WHERE a.datid=(SELECT oid FROM pg_catalog.pg_database WHERE datname=current_database())
 AND a.pid<>pg_backend_pid() AND a.application_name ~ '^merqa:(web|worker):'`).Scan(&sessions); err != nil {
			return err
		}
		if sessions > 0 {
			return ErrRunning
		}
		rows, err := tx.Query(ctx, `SELECT slot,holder,fence,(extract(epoch FROM expires_at-clock_timestamp())*1000000)::bigint
 FROM public.runtime_lease WHERE expires_at>clock_timestamp() ORDER BY slot FOR UPDATE`)
		if err != nil {
			return err
		}
		held, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (UnprovenError, error) {
			var h UnprovenError
			var micros int64
			err := row.Scan(&h.Slot, &h.Holder, &h.Epoch, &micros)
			h.Remaining = time.Duration(micros) * time.Microsecond
			return h, err
		})
		if err != nil {
			return err
		}
		for _, h := range held {
			if witnessDir == "" {
				return &h
			}
			f, err := lockExitedWitness(witnessDir, h.Holder)
			if errors.Is(err, ErrRunning) {
				return ErrRunning
			}
			if err != nil {
				return &h
			}
			proofs = append(proofs, f)
			if _, err := tx.Exec(ctx, `WITH released AS (
 UPDATE public.runtime_lease SET expires_at='-infinity' WHERE slot=$1 AND holder=$2 AND fence=$3 RETURNING slot
) SELECT pg_catalog.pg_notify('merqa_runtime_release',slot) FROM released`, h.Slot, h.Holder, h.Epoch); err != nil {
				return fmt.Errorf("release runtime lease: %w", err)
			}
			out = append(out, Released{Slot: h.Slot, Holder: h.Holder, Epoch: h.Epoch, Proof: "witness"})
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	// The proven files have served their purpose, as after a takeover.
	for _, r := range out {
		_ = os.Remove(witnessPath(witnessDir, r.Holder))
	}
	return out, nil
}
