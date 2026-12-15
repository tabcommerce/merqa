package appdelivery

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/google/uuid"
)

// XS-03: one claim opens two deliveries of a webhook. The second waits behind the
// first and is then sent without another look at the grant, even though the owner
// has uninstalled the app and the record already says "cancelled".
func TestReviewWaitingClaimIsNotSentAfterUninstall(t *testing.T) {
	t.Setenv("APP_ENV", "development")
	w := newHooks(t, 204)
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, _ *http.Request) {
		if hits.Add(1) == 1 {
			// The statements of the uninstall transaction, committed while the first send is open.
			for _, q := range []string{
				`WITH a AS (UPDATE external_apps SET state='uninstalled',family_hash=NULL,refresh_hash=NULL,uninstalled_at=now(),purge_at=now()+interval '30 days' RETURNING token_id)
 UPDATE integration_tokens SET revoked_at=now() WHERE id IN (SELECT token_id FROM a)`,
				`UPDATE application_installations SET desired_state='removed',config=NULL,revision=revision+1`,
				`UPDATE app_event_deliveries SET state='cancelled',reason='grant_changed',finished_at=now(),lease_until=NULL WHERE state IN ('pending','retry','sending')`,
			} {
				if _, err := w.db.Exec(context.Background(), q); err != nil {
					t.Error(err)
				}
			}
		}
		rw.WriteHeader(204)
	}))
	defer srv.Close()
	snapshot := []byte(`{"client_id":"` + srv.URL + `/app","merqa":{"webhook_hosts":["` + strings.TrimPrefix(srv.URL, "http://") + `"]}}`)
	if _, err := w.db.Exec(t.Context(), `WITH token AS (UPDATE integration_tokens SET kind='app',user_id=NULL WHERE id=$1 RETURNING id,scopes)
 INSERT INTO external_apps(client_id,name,metadata,manifest_digest,scopes,token_id,family_hash,refresh_hash)
 SELECT $2,'app',$3,sha256($3),scopes,id,sha256('family'),sha256('refresh') FROM token`, w.integration, srv.URL+"/app", snapshot); err != nil {
		t.Fatal(err)
	}
	s := w.service(srv.Client(), true)
	s.Concurrency = 1
	hook := w.webhook(srv.URL, "review_secret_0123456789012345678901", "order.paid")
	first, second := uuid.New(), uuid.New()
	w.emit(s, first, "order.paid")
	w.emit(s, second, "order.paid")
	w.deliver(s)
	for _, event := range []uuid.UUID{first, second} {
		if r := w.records(hook, event); len(r) != 1 || r[0].state != "cancelled" {
			t.Fatalf("records after uninstall: %+v", r)
		}
	}
	if hits.Load() != 1 {
		t.Fatalf("%d requests reached the endpoint, the second one after the uninstall committed", hits.Load())
	}
}
