package challenge

import (
	"context"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"

	"tabcommerce.io/platform/pgtest"
)

func TestPostgresConsumesChallengeOnceAcrossConnections(t *testing.T) {
	db := pgtest.IsolatedPool(t)
	consume := PostgresReplayGuard(db)
	ctx := context.Background()
	nonce := uuid.New()
	expiresAt := time.Now().Add(TTL)
	var accepted atomic.Int32
	var requests sync.WaitGroup
	for range 12 {
		requests.Add(1)
		go func() {
			defer requests.Done()
			ok, err := consume(ctx, nonce, expiresAt)
			if err != nil {
				t.Error(err)
			}
			if ok {
				accepted.Add(1)
			}
		}()
	}
	requests.Wait()
	if accepted.Load() != 1 {
		t.Fatalf("accepted %d requests for one challenge", accepted.Load())
	}
	if ok, err := consume(ctx, uuid.New(), time.Now().Add(-time.Second)); ok || err != nil {
		t.Fatalf("expired challenge accepted=%v, error=%v", ok, err)
	}
}
