package bootstrap

import (
	"context"

	"tabcommerce.io/platform/renderworker"
	"tabcommerce.io/themeproto/client"
)

// renderContext installs the render workers: the process's one pool, shared
// with the API when both are composed into one process. Public pages of one
// theme may share a kept worker (RENDER_WORKER_IDLE, docs/ops/theme-development.md);
// stop ends the kept ones at shutdown.
func renderContext(ctx context.Context) (_ context.Context, capacity renderworker.Config, stop func(), _ error) {
	pool, err := renderworker.Shared()
	if err != nil {
		return nil, capacity, nil, err
	}
	capacity = pool.Config()
	ctx = client.WithExecutor(ctx, pool.Run)
	if capacity.Idle > 0 {
		ctx = client.WithSessionExecutor(ctx, pool.RunSession)
	}
	return ctx, capacity, pool.Close, nil
}
