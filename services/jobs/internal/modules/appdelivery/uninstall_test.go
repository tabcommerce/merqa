package appdelivery

import (
	"testing"
	"time"

	"github.com/google/uuid"
)

const noticeSecret = "secret_for_uninstall_123456789012345"

func noticeFixture(t *testing.T, uninstalled bool, status int) (*hooks, uuid.UUID, uuid.UUID) {
	t.Setenv("APP_ENV", "development")
	w := newHooks(t, status)
	id := w.webhook(w.endpoint.URL, noticeSecret, "app.uninstalled")
	event := uuid.New()
	if uninstalled {
		_, err := w.db.Exec(t.Context(), `WITH token AS (UPDATE integration_tokens SET kind='app',user_id=NULL,revoked_at=now() WHERE id=$1 RETURNING id,scopes)
 INSERT INTO external_apps(client_id,name,metadata,manifest_digest,scopes,token_id,state,uninstalled_at,purge_at)
 SELECT $2,'app',$3,sha256($3),scopes,id,'uninstalled',now(),now()+interval '30 days' FROM token`, w.integration, w.endpoint.URL+"/app", w.localSnapshot())
		if err != nil {
			t.Fatal(err)
		}
	}
	_, err := w.db.Exec(t.Context(), `WITH webhook AS (UPDATE application_installations SET desired_state='paused' WHERE id=$1 RETURNING id)
 INSERT INTO app_event_deliveries(application_id,event_id,topic,revision,state,body,next_attempt_at,deadline_at,created_at,updated_at)
 SELECT id,$2,'app.uninstalled',1,'pending','{"type":"app.uninstalled","resource":{"id":0}}',$3,$3::timestamptz+interval '24 hours',$3,$3 FROM webhook`, id, event, w.clock)
	if err != nil {
		t.Fatal(err)
	}
	return w, id, event
}
func assertNoticeDone(t *testing.T, w *hooks, id, event uuid.UUID, state string) {
	t.Helper()
	var ok bool
	if err := w.db.QueryRow(t.Context(), `SELECT desired_state='removed' AND config IS NULL FROM application_installations WHERE id=$1`, id).Scan(&ok); err != nil || !ok {
		t.Fatal("notice destination survived", err)
	}
	if records := w.records(id, event); len(records) != 1 || records[0].state != state {
		t.Fatal(records)
	}
}
func TestUninstallNoticeDeliveredOnceThenWebhookRemoved(t *testing.T) {
	w, id, event := noticeFixture(t, true, 204)
	s := w.service(nil, true)
	w.emit(s, uuid.New(), "catalog.sync_required")
	w.deliver(s)
	w.deliver(s)
	hits := w.received()
	if len(hits) != 1 || hits[0].header.Get(HeaderTopic) != "app.uninstalled" || !verified(noticeSecret, w.clock, hits[0].body, hits[0].header.Get(HeaderSignature)) {
		t.Fatal("expected a single signed uninstall notice")
	}
	assertNoticeDone(t, w, id, event, "accepted")
}
func TestUninstallNoticeGivesUpAndCleansUp(t *testing.T) {
	w, id, event := noticeFixture(t, true, 503)
	s := w.service(nil, true)
	w.deliver(s)
	for _, wait := range RetryAfter {
		w.clock = w.clock.Add(wait)
		w.deliver(s)
	}
	w.deliver(s)
	if len(w.received()) != 6 {
		t.Fatal("attempt count", len(w.received()))
	}
	assertNoticeDone(t, w, id, event, "failed")
	w, id, event = noticeFixture(t, true, 503)
	w.clock = w.clock.Add(24 * time.Hour)
	w.deliver(w.service(nil, true))
	if len(w.received()) != 0 {
		t.Fatal("sent past deadline")
	}
	assertNoticeDone(t, w, id, event, "expired")
}
func TestUninstallNoticeRequiresUninstalledApp(t *testing.T) {
	for _, test := range []string{"owner", "wrong_topics", "wrong_topic", "active"} {
		w, id, event := noticeFixture(t, test != "owner", 204)
		var err error
		switch test {
		case "wrong_topics":
			_, err = w.db.Exec(t.Context(), `UPDATE application_installations SET topics='{app.uninstalled,order.paid}'`)
		case "wrong_topic":
			_, err = w.db.Exec(t.Context(), `UPDATE app_event_deliveries SET topic='order.paid'`)
		case "active":
			_, err = w.db.Exec(t.Context(), `UPDATE application_installations SET desired_state='active'`)
		}
		if err != nil {
			t.Fatal(err)
		}
		w.deliver(w.service(nil, true))
		if len(w.received()) != 0 || w.records(id, event)[0].state != "cancelled" {
			t.Fatal(test)
		}
	}
}

// A round can straddle the deadline after its initial expiration pass.
func TestUninstallNoticeExpiresDuringSweep(t *testing.T) {
	w, id, event := noticeFixture(t, true, 204)
	s := w.service(nil, true)
	first := true
	s.Now = func() time.Time {
		if first {
			first = false
			return w.clock
		}
		return w.clock.Add(24 * time.Hour)
	}
	w.deliver(s)
	if len(w.received()) != 0 {
		t.Fatal("notice sent after 24 hours")
	}
	assertNoticeDone(t, w, id, event, "expired")
}
