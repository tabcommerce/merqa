package challenge

import (
	"bytes"
	"context"
	"crypto/sha256"
	"strconv"
	"testing"
	"time"

	"github.com/google/uuid"
)

func TestPlatformAndStoreScopesAreDisjoint(t *testing.T) {
	store := Scope{Store: uuid.New(), Host: "shop.example", Action: "sign_in"}
	platform := Scope{Action: "sign_up"}
	key := bytes.Repeat([]byte{23}, 32)
	consume := func(context.Context, uuid.UUID, time.Time) (bool, error) { return true, nil }
	for _, tc := range []struct {
		scope, other Scope
		label        string
	}{{store, platform, "store"}, {platform, store, "platform"}} {
		svc, err := New(key, tc.label, func(s Scope) bool { return s == tc.scope }, time.Now, consume)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := svc.Issue(tc.other, MinBits); err == nil {
			t.Fatal("issued outside scope")
		}
		ch, err := svc.Issue(tc.scope, MinBits)
		if err != nil {
			t.Fatal(err)
		}
		foreign, err := New(key, "different-purpose", func(s Scope) bool { return true }, time.Now, consume)
		if err != nil {
			t.Fatal(err)
		}
		// Use a solved challenge so rejection depends only on binding.
		proof := solve(ch)
		if svc.Verify(t.Context(), tc.other, proof, MinBits) == nil || foreign.Verify(t.Context(), tc.scope, proof, MinBits) == nil {
			t.Fatal("accepted wrong scope or purpose")
		}
		if err := svc.Verify(t.Context(), tc.scope, proof, MinBits); err != nil {
			t.Fatal(err)
		}
	}
}

func solve(ch Challenge) Proof {
	for count := uint32(0); ; count++ {
		digest := sha256.Sum256([]byte(ch.Token + ":" + strconv.FormatUint(uint64(count), 10)))
		if leadingZeroBits(digest, ch.Bits) {
			return Proof{Token: ch.Token, Counter: count}
		}
	}
}
