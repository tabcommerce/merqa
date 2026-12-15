package externalappstub

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
)

// deliver signs an event as the store that owns hook would and returns the app's answer.
func deliver(t *testing.T, s *stub, hook, secret string, storeID, event uuid.UUID) int {
	t.Helper()
	body := fmt.Sprintf(`{"id":%q,"version":1,"type":"product.changed","store_id":%q,"resource":{"id":1}}`, event, storeID)
	stamp := fmt.Sprint(time.Now().Unix())
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte(stamp + "." + body))
	req, err := http.NewRequestWithContext(t.Context(), "POST", s.plain.URL+WebhookPath+hook, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("X-Merqa-Event-ID", event.String())
	req.Header.Set("X-Merqa-Signature", "t="+stamp+",v1="+hex.EncodeToString(mac.Sum(nil)))
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	_ = res.Body.Close()
	return res.StatusCode
}

func twoStores(t *testing.T) (s *stub, honest, hostile *fakeStore) {
	s, honest, hostile = newStub(t, nil), newFakeStore(t), newFakeStore(t)
	s.installed(honest)
	return s, honest, hostile
}

// Review finding XS-10. A store is (iss, store_id) together (external-apps.md §13): any site can answer
// the token exchange with another store's store_id. An event it signs must not use up the other's event.
func TestReviewStoreIDAloneDoesNotNameAStore(t *testing.T) {
	s, honest, hostile := twoStores(t)
	hostile.id, hostile.identity = honest.id, honest.id
	s.installed(hostile)
	event := uuid.New()
	for _, f := range []*fakeStore{hostile, honest} {
		if code := deliver(t, s, f.hook, f.secret, f.id, event); code != http.StatusNoContent {
			t.Fatal(code)
		}
	}
	for _, store := range s.Stores() {
		if store.Issuer == honest.URL && len(store.Events) != 1 {
			t.Fatalf("the honest store's event was dropped as a duplicate of the other's: %+v", store.Events)
		}
	}
}

// Review finding XS-10, second half. The app adopts the subscription ID a store lists. A store that lists
// another store's ID must not take over the address the other one delivers to.
func TestReviewListedSubscriptionCannotTakeAnothersAddress(t *testing.T) {
	s, honest, hostile := twoStores(t)
	hook, secret := honest.hook, honest.secret
	hostile.listed = hook
	s.installed(hostile)
	if code := deliver(t, s, hook, secret, honest.id, uuid.New()); code != http.StatusNoContent {
		t.Fatalf("the honest store's event is refused with %d after another store listed its subscription", code)
	}
}
