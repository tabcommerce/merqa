package platformdb

import (
	"context"
	"errors"

	"github.com/jackc/pgx/v5/pgxpool"

	"tabcommerce.io/platform/fence"
)

// Readiness is built after the services have registered their pools. OpenPool
// enforces one DSN and store identity for all pools in the same runtime.
func Readiness(runtime context.Context) func(context.Context) error {
	missing := func(context.Context) error { return errors.New("missing runtime database pool") }
	shared, _ := runtime.Value(sharedPoolKey{}).(*sharedPool)
	if shared == nil {
		return missing
	}
	shared.mu.Lock()
	web, jobs := shared.web, shared.jobs
	shared.mu.Unlock()
	if (shared.role != "worker" && web == nil) || (shared.role != "web" && jobs == nil) {
		return missing
	}
	probe := fence.IdleProbe(runtime)
	return func(ctx context.Context) error {
		checked := false
		for _, pool := range []*pgxpool.Pool{web, jobs} {
			// A Jobs sweep can overlap a readiness check. Ping that pool
			// without opening the Web pool (and vice versa).
			if pool == nil || (probe != nil && pool.Stat().TotalConns() == 0) {
				continue
			}
			if err := pool.Ping(ctx); err != nil {
				return err
			}
			checked = true
		}
		if !checked {
			return probe(ctx)
		}
		return nil
	}
}
