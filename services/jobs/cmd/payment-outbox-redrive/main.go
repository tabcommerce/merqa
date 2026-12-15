// payment-outbox-redrive makes one quarantined fact eligible for normal Jobs dispatch.
package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/google/uuid"
	"tabcommerce.io/jobs/internal/modules/paymentoutbox"
	"tabcommerce.io/platform/config"
	platformdb "tabcommerce.io/platform/db"
)

func main() {
	if err := run(context.Background(), os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	fmt.Println("original fact ready for Jobs dispatch")
}

func run(ctx context.Context, args []string) error {
	if len(args) != 3 {
		return errors.New("usage: payment-outbox-redrive STORE_UUID EVENT_UUID SHA256")
	}
	store, err := uuid.Parse(args[0])
	event, eventErr := uuid.Parse(args[1])
	if err != nil || eventErr != nil || store == uuid.Nil || event == uuid.Nil {
		return errors.New("expected store and event UUIDs")
	}
	if len(args[2]) != sha256.Size*2 || args[2] != strings.ToLower(args[2]) {
		return errors.New("expected lowercase SHA-256")
	}
	if _, err := hex.DecodeString(args[2]); err != nil {
		return errors.New("expected lowercase SHA-256")
	}
	dsn, err := config.Required("POSTGRES_DSN")
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	pool, err := platformdb.OpenPool(ctx, platformdb.PoolConfig{DSN: dsn, ExpectedStoreID: store.String()})
	if err != nil {
		return errors.New("could not open Jobs database")
	}
	defer pool.Close()
	s := paymentoutbox.Service{DB: pool}
	changed, err := s.Redrive(ctx, paymentoutbox.Args{StoreID: store, EventID: event, Digest: args[2]})
	if err != nil {
		return errors.New("could not re-drive payment outbox fact; check the original reference and state")
	}
	if !changed {
		return errors.New("no matching quarantined fact")
	}
	return nil
}
