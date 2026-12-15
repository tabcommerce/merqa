package challenge

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
)

func TestChallengeProofIsScopedAndConsumedOnce(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 11, 20, 13, 0, 0, 0, time.UTC)
	used := map[uuid.UUID]bool{}
	consumed := 0
	service, err := New(bytes.Repeat([]byte{3}, 32), func() time.Time { return now }, func(_ context.Context, nonce uuid.UUID, deadline time.Time) (bool, error) {
		if !deadline.After(now) {
			t.Fatal("expired challenge reached the replay store")
		}
		if used[nonce] {
			return false, nil
		}
		used[nonce] = true
		consumed++
		return true, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	shop := Scope{Store: uuid.New(), Host: "shop.example.test", Action: SignIn}
	issue := func() Proof {
		t.Helper()
		ch, err := service.Issue(shop, MinBits)
		if err != nil {
			t.Fatal(err)
		}
		for counter := uint32(0); ; counter++ {
			sum := sha256.Sum256([]byte(ch.Token + ":" + strconv.FormatUint(uint64(counter), 10)))
			if sum[0] == 0 && sum[1] < 16 { // MinBits is 12.
				return Proof{Token: ch.Token, Counter: counter}
			}
		}
	}
	proof := issue()
	for _, scope := range []Scope{
		{Store: uuid.New(), Host: shop.Host, Action: shop.Action},
		{Store: shop.Store, Host: "other.example.test", Action: shop.Action},
		{Store: shop.Store, Host: shop.Host, Action: Payment},
	} {
		if err := service.Verify(ctx, scope, proof, MinBits); !errors.Is(err, ErrInvalid) {
			t.Fatalf("mismatched proof error = %v", err)
		}
	}
	if err := service.Verify(ctx, shop, proof, MinBits+1); !errors.Is(err, ErrInvalid) {
		t.Fatalf("weak challenge error = %v", err)
	}
	bad := proof
	bad.Token = strings.Repeat("A", len(proof.Token))
	if err := service.Verify(ctx, shop, bad, MinBits); !errors.Is(err, ErrInvalid) {
		t.Fatalf("tampered proof error = %v", err)
	}
	if consumed != 0 {
		t.Fatal("an invalid proof consumed a nonce")
	}
	if err := service.Verify(ctx, shop, proof, MinBits); err != nil {
		t.Fatalf("valid proof: %v", err)
	}
	if err := service.Verify(ctx, shop, proof, MinBits); !errors.Is(err, ErrInvalid) || consumed != 1 {
		t.Fatalf("replay error = %v, consumed = %d", err, consumed)
	}
	expired := issue()
	now = now.Add(TTL)
	if err := service.Verify(ctx, shop, expired, MinBits); !errors.Is(err, ErrInvalid) || consumed != 1 {
		t.Fatalf("expired proof error = %v, consumed = %d", err, consumed)
	}
}
