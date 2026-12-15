package bootstrap

import (
	"context"

	"tabcommerce.io/platform/renderworker"
	"tabcommerce.io/themeproto/client"
)

// renderContext installs the render workers: the process's one pool, shared
// with the Storefront when both are composed into one process, so one limit
// on running workers and one memory budget cover the whole store.
func renderContext(ctx context.Context) (context.Context, error) {
	pool, err := renderworker.Shared()
	if err != nil {
		return nil, err
	}
	return client.WithExecutor(ctx, pool.Run), nil
}
