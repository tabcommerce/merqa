package main

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"

	"tabcommerce.io/platform/fence"
	"tabcommerce.io/platform/storeidentity"
)

// Exit statuses of a refused `store release-lease` (runtime-quiescence.md "释放已停实例的租约").
const (
	statusLeaseHeld       = 10
	statusInstanceRunning = 11
)

// releaseLease ends the runtime leases of an instance that no longer runs, so the next start does
// not wait them out. A lease is released on proof that its holder exited (MERQA_LEASE_DIR on the
// holder's machine).
func releaseLease(ctx context.Context, args []string) error {
	expected := os.Getenv("MERQA_STORE_ID")
	if len(args) != 0 || expected == "" {
		return storeidentity.ErrArgument
	}
	pool, err := maintenancePool(ctx)
	if err != nil {
		return err
	}
	defer pool.Close()
	if _, err := storeidentity.Load(ctx, pool, expected); err != nil {
		return err
	}
	released, err := fence.ReleaseStopped(ctx, pool, os.Getenv("MERQA_LEASE_DIR"))
	if err != nil {
		return err
	}
	return json.NewEncoder(leaseOut).Encode(struct {
		Released []fence.Released `json:"released"`
		Changed  bool             `json:"changed"`
	}{released, len(released) > 0})
}

var leaseOut io.Writer = os.Stdout

func leaseStatus(err error) int {
	var unproven *fence.UnprovenError
	switch {
	case errors.As(err, &unproven):
		return statusLeaseHeld
	case errors.Is(err, fence.ErrRunning):
		return statusInstanceRunning
	}
	return 0
}
