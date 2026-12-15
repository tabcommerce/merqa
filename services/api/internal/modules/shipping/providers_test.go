package shipping

import (
	"bytes"
	"encoding/json"
	"testing"

	labels "tabcommerce.io/platform/shippinglabels"
)

func TestProviderKeysAreSealedAndValidated(t *testing.T) {
	h, s, _ := labelHarness(t)
	row, e := s.q.GetLabelCredential(h.ctx, "shippo")
	if e != nil || bytes.Contains(row.SealedCredentials, []byte("private-key")) {
		t.Fatalf("sealed %v", e)
	}
	c, e := labels.OpenCredential(s.keys, "shippo", row.SealedCredentials)
	if e != nil || c.Key != "private-key" {
		t.Fatal("cannot recover credential")
	}
	if _, e = s.Configure(h.ctx, "shippo", &ProviderCredentials{APIKey: "bad"}); e == nil {
		t.Fatal("accepted rejected key")
	}
	after, e := s.q.GetLabelCredential(h.ctx, "shippo")
	if e != nil || !bytes.Equal(row.SealedCredentials, after.SealedCredentials) {
		t.Fatal("rejected save changed connection")
	}
	list, e := s.Connections(h.ctx)
	b, _ := json.Marshal(list)
	if e != nil || bytes.Contains(b, []byte("private-key")) || len(list) != 1 || list[0].Provider != "shippo" || !list[0].Connected || list[0].ServicePoints {
		t.Fatalf("unsafe connection view %v", e)
	}
}
