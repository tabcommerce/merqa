package bootstrap

import (
	"crypto/sha256"
	"encoding/json"
	"io"
	"net/http"
	"strconv"
	"testing"

	"tabcommerce.io/storefront/internal/modules/challenge"
)

// proofActions are the challenge actions of the protected Storefront API routes the tests call.
var proofActions = map[string]string{
	"account/code": challenge.AccountCode, "account/sign-in": challenge.SignIn,
	"account/email/code": challenge.EmailCode, "account/email": challenge.EmailChange,
}

// solveProof answers an issued challenge as the browser's worker does.
func solveProof(t *testing.T, issued io.Reader) string {
	t.Helper()
	var ch challenge.Challenge
	if err := json.NewDecoder(issued).Decode(&ch); err != nil || ch.Token == "" {
		t.Fatalf("challenge: %+v %v", ch, err)
	}
	for counter := uint32(0); ; counter++ {
		candidate := ch.Token + ":" + strconv.FormatUint(uint64(counter), 10)
		digest := sha256.Sum256([]byte(candidate))
		whole, zero := ch.Bits/8, true
		for _, part := range digest[:whole] {
			zero = zero && part == 0
		}
		if zero && digest[whole]>>(8-ch.Bits%8) == 0 {
			return candidate
		}
	}
}

// proofFrom asks a running Storefront for a challenge of the action on the host, and solves it.
func proofFrom(t *testing.T, client *http.Client, base, host, action string) string {
	t.Helper()
	r, err := http.NewRequest("POST", base+"/__merqa/challenge/"+action, nil)
	if err != nil {
		t.Fatal(err)
	}
	r.Host = host
	r.Header.Set("Origin", "https://"+host)
	resp, err := client.Do(r)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("challenge %s on %s: %d", action, host, resp.StatusCode)
	}
	return solveProof(t, resp.Body)
}
