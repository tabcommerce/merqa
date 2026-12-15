package challenge

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"
	"time"

	"github.com/google/uuid"

	pow "tabcommerce.io/storefront/internal/modules/challenge"
	"tabcommerce.io/storefront/internal/storeapi"
)

func TestSameOriginChallengeBeforeProtectedDispatch(t *testing.T) {
	store := uuid.New()
	used := map[uuid.UUID]bool{}
	svc, err := pow.New(bytes.Repeat([]byte{4}, 32), time.Now, func(_ context.Context, nonce uuid.UUID, _ time.Time) (bool, error) {
		if used[nonce] {
			return false, nil
		}
		used[nonce] = true
		return true, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	gate := New(svc, true, func(_ context.Context, host string) (uuid.UUID, error) { return store, nil })
	next := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get(ProofHeader) != "" {
			t.Error("proof leaked downstream")
		}
		if state := storeapi.ChallengeFrom(r.Context()); state == storeapi.ChallengeVerified {
			w.Header().Set("X-Verified-Fixture", "yes")
		}
		w.WriteHeader(http.StatusNoContent)
	})
	handler := gate.Middleware(next)
	request := func(path, origin, proof string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(http.MethodPost, "https://shop.example"+path, nil)
		r.Header.Set("Origin", origin)
		if proof != "" {
			r.Header.Set(ProofHeader, proof)
		}
		w := httptest.NewRecorder()
		if path == "/__merqa/challenge/"+pow.AccountCode {
			gate.Issue(w, r, pow.AccountCode)
		} else {
			handler.ServeHTTP(w, r)
		}
		return w
	}
	shop := "https://shop.example"
	issue := "/__merqa/challenge/" + pow.AccountCode
	accountCode := "/api/storefront/v1/account/code"
	payment := "/api/storefront/v1/checkout"
	if w := request(issue, "https://other.example", ""); w.Code != http.StatusForbidden {
		t.Fatalf("wrong origin: %d", w.Code)
	}
	if w := request(accountCode, shop, ""); w.Code != http.StatusForbidden {
		t.Fatalf("missing account proof: %d", w.Code)
	}
	if w := request("/api/storefront/v1/forms/subscribe", shop, ""); w.Code != http.StatusForbidden {
		t.Fatalf("missing newsletter opt-in proof: %d", w.Code)
	}
	if w := request("/api/storefront/v1/forms/subscription", shop, ""); w.Code != http.StatusNoContent {
		t.Fatalf("capability-authorized subscription change: %d", w.Code)
	}
	for _, p := range []string{payment, payment + "/payment"} {
		if w := request(p, shop, ""); w.Code != http.StatusNoContent {
			t.Fatalf("ordinary checkout and completion: %d", w.Code)
		}
	}
	w := request(issue, shop, "")
	var ch pow.Challenge
	if w.Code != 200 || w.Header().Get("Cache-Control") != "private, no-store" || json.Unmarshal(w.Body.Bytes(), &ch) != nil {
		t.Fatalf("issue: %d", w.Code)
	}
	answer := ""
	for counter := uint32(0); ; counter++ {
		candidate := ch.Token + ":" + strconv.FormatUint(uint64(counter), 10)
		digest := sha256.Sum256([]byte(candidate))
		whole := ch.Bits / 8
		allZero := true
		for _, part := range digest[:whole] {
			allZero = allZero && part == 0
		}
		if allZero && digest[whole]>>(8-ch.Bits%8) == 0 {
			answer = candidate
			break
		}
	}
	if w := request(payment, shop, answer); w.Code != http.StatusForbidden {
		t.Fatalf("account proof used to pay: %d", w.Code)
	}
	if w := request(accountCode, shop, answer); w.Code != http.StatusNoContent {
		t.Fatalf("account proof: %d %s", w.Code, w.Body)
	}
	if w := request(accountCode, shop, answer); w.Code != http.StatusForbidden {
		t.Fatalf("account proof replay: %d", w.Code)
	}
}
