package paymentledger

import (
	"crypto/ed25519"
	"encoding/base64"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestAdminPurchaseCapabilityAuthenticatesAndRedacts(t *testing.T) {
	pub, key, _ := ed25519.GenerateKey(nil)
	reply := "customers"
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sig, err := base64.RawURLEncoding.DecodeString(strings.TrimPrefix(r.Header.Get("Authorization"), "Signature "))
		if err != nil || !ed25519.Verify(pub, []byte(purchaseCapabilityAudience+r.Header.Get("X-Issued")), sig) || r.URL.Path != PurchaseCapabilityPath || r.Method != http.MethodGet {
			t.Error("missing signed capability request")
		}
		w.WriteHeader(http.StatusConflict)
		fmt.Fprintf(w, `{"missing":[%q]}`, reply)
	}))
	defer server.Close()
	client, err := NewAdminClient(strings.TrimPrefix(server.URL, "http://"), base64.StdEncoding.EncodeToString(key.Seed()))
	if err != nil {
		t.Fatal(err)
	}
	missing, err := client.PurchaseCapability(t.Context())
	if err != nil || len(missing) != 1 || missing[0] != reply {
		t.Fatal(err, missing)
	}
	reply = "untrusted provider body"
	if missing, err := client.PurchaseCapability(t.Context()); err == nil || len(missing) > 0 {
		t.Fatal("unsafe error reflected")
	}
}
