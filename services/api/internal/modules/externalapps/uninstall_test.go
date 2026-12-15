package externalapps

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"

	"tabcommerce.io/api/internal/modules/integrations"
	"tabcommerce.io/platform/sealedbox"
)

func (f fixture) noticeHooks(t *testing.T, raw string) uuid.UUID {
	t.Helper()
	key, _ := sealedbox.GenerateKey()
	f.WithSealing(key)
	var first uuid.UUID
	for i, state := range []string{"paused", "active", "active"} {
		id := uuid.New()
		if i == 1 {
			first = id
		}
		sealed, e := key.Public().Seal([]byte(`{"application_id":"` + id.String() + `","url":"` + raw + `","secret":"012345678901234567890123456789012345"}`))
		if e != nil {
			t.Fatal(e)
		}
		f.exec(t, `INSERT INTO application_installations(id,creator_id,token_id,name,topics,desired_state,revision,config,created_at,updated_at)
 SELECT $1,$2,token_id,'hook','{order.paid}',$3,1,$4,now()+$5*interval '1 second',now() FROM external_apps`, id, f.owner, state, sealed, i)
	}
	f.exec(t, `INSERT INTO app_event_deliveries(application_id,event_id,topic,revision,state,body,next_attempt_at,deadline_at,created_at,updated_at)
 SELECT id,gen_random_uuid(),'order.paid',1,'pending','{}',now(),now()+interval '24 hours',now(),now() FROM application_installations`)
	return first
}

func TestUninstallRevokesTokensAndClearsWebhooks(t *testing.T) {
	for _, data := range []string{"retain", "delete"} {
		f := setup(t)
		p := f.issue(t, f.grant(t))
		unredeemed := f.grant(t)
		first := f.noticeHooks(t, "https://example.com/hook")
		a, e := f.Uninstall(t.Context(), f.owner, p.InstallationID, 1, data)
		if e != nil {
			t.Fatal(e)
		}
		want := 30 * 24 * time.Hour
		if data == "delete" {
			want = 0
		}
		if a.State != "uninstalled" || a.PurgeAt.Sub(*a.UninstalledAt) != want {
			t.Fatal("state or retention")
		}
		f.check(t, `SELECT count(*) FILTER(WHERE config IS NULL AND desired_state='removed')=2 AND count(*) FILTER(WHERE id=$1 AND config IS NOT NULL AND desired_state='paused' AND topics=ARRAY['app.uninstalled'])=1 FROM application_installations`, first)
		f.check(t, `SELECT count(*) FILTER(WHERE state='cancelled')=3 AND count(*) FILTER(WHERE topic='app.uninstalled' AND application_id=$1 AND state='pending' AND deadline_at-created_at=interval '24 hours' AND body::jsonb->>'type'=topic AND body::jsonb->>'store_id'=$2 AND body::jsonb->>'id'=event_id::text AND body::jsonb->'resource'='{"id":0}'::jsonb)=1 FROM app_event_deliveries`, first, p.StoreID.String())
		f.check(t, `SELECT NOT EXISTS(SELECT FROM external_app_codes WHERE redeemed_at IS NULL) AND EXISTS(SELECT FROM audit_events WHERE action='external_app.uninstall')`)
		f.invalid(t, refresh(p))
		f.invalid(t, unredeemed)
		f.admit(t, p, integrations.ErrUnauthorized)
	}
}

func TestUninstallMakesNoNetworkCall(t *testing.T) {
	f := setup(t)
	p := f.issue(t, f.grant(t))
	var hits atomic.Int32
	server := httptest.NewTLSServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { hits.Add(1) }))
	defer server.Close()
	f.noticeHooks(t, server.URL)
	if _, e := f.Uninstall(t.Context(), f.owner, p.InstallationID, 1, ""); e != nil || hits.Load() != 0 {
		t.Fatal(e, hits.Load())
	}
	f.check(t, `SELECT attempts=0 AND state='pending' FROM app_event_deliveries WHERE topic='app.uninstalled'`)
}

func TestUninstallIsIdempotent(t *testing.T) {
	f := setup(t)
	p := f.issue(t, f.grant(t))
	f.noticeHooks(t, "https://example.com")
	if _, e := f.Uninstall(t.Context(), uuid.New(), p.InstallationID, 1, "delete"); !errors.Is(e, ErrOwner) {
		t.Fatal(e)
	}
	if _, e := f.Uninstall(t.Context(), f.owner, p.InstallationID, 2, "delete"); !errors.Is(e, ErrConflict) {
		t.Fatal(e)
	}
	a, e := f.Uninstall(t.Context(), f.owner, p.InstallationID, 1, "retain")
	if e != nil {
		t.Fatal(e)
	}
	b, e := f.Uninstall(t.Context(), f.owner, p.InstallationID, 1, "delete")
	if e != nil || !b.PurgeAt.Equal(*a.PurgeAt) || b.Revision != a.Revision {
		t.Fatal(e)
	}
	f.check(t, `SELECT count(*)=1 FROM app_event_deliveries WHERE topic='app.uninstalled'`)
	f.check(t, `SELECT count(*)=1 FROM audit_events WHERE action='external_app.uninstall'`)
}

func TestReinstallIssuesFreshCredentials(t *testing.T) {
	f := setup(t)
	p := f.issue(t, f.grant(t))
	f.noticeHooks(t, "https://example.com")
	if _, e := f.Uninstall(t.Context(), f.owner, p.InstallationID, 1, "retain"); e != nil {
		t.Fatal(e)
	}
	q := f.issue(t, f.grant(t))
	if p.InstallationID == q.InstallationID {
		t.Fatal("old installation")
	}
	f.check(t, `SELECT NOT EXISTS(SELECT FROM application_installations WHERE config IS NOT NULL OR desired_state<>'removed')`)
	f.admit(t, p, integrations.ErrUnauthorized)
	f.invalid(t, refresh(p))
	f.admit(t, q, nil)
}

func TestUninstallRacesWithGrants(t *testing.T) {
	for _, authorization := range []bool{false, true} {
		f := setup(t)
		p := f.issue(t, f.grant(t))
		r := refresh(p)
		if authorization {
			r = f.grant(t)
		}
		start := make(chan struct{})
		done := make(chan error, 1)
		go func() { <-start; _, e := f.Uninstall(t.Context(), f.owner, p.InstallationID, 1, "retain"); done <- e }()
		close(start)
		pair, err := f.Token(t.Context(), r)
		uninstall := <-done
		if uninstall == nil {
			if err != nil && !errors.Is(err, ErrInvalidGrant) {
				t.Fatal(err)
			}
			if err == nil {
				f.admit(t, pair, integrations.ErrUnauthorized)
				f.invalid(t, refresh(pair))
			}
			f.check(t, "SELECT state='uninstalled' AND family_hash IS NULL FROM external_apps")
		} else if authorization && errors.Is(uninstall, ErrConflict) && err == nil {
			f.admit(t, pair, nil)
		} else {
			t.Fatal(uninstall, err)
		}
		f.admit(t, p, integrations.ErrUnauthorized)
	}
}

func TestUninstallDuringDelivery(t *testing.T) {
	f := setup(t)
	p := f.issue(t, f.grant(t))
	id := f.noticeHooks(t, "https://example.com")
	// Hold the original delivery claim open while the uninstall waits for the
	// row, then simulate the worker returning a retryable result after commit.
	ctx := t.Context()
	tx, err := f.db.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)
	if _, err = tx.Exec(ctx, `UPDATE app_event_deliveries SET state='sending',lease_until=now()+interval '2 minutes' WHERE application_id=$1`, id); err != nil {
		t.Fatal(err)
	}
	started, done := make(chan struct{}), make(chan error, 1)
	go func() { close(started); _, e := f.Uninstall(ctx, f.owner, p.InstallationID, 1, "retain"); done <- e }()
	<-started
	if err = tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	if err = <-done; err != nil {
		t.Fatal(err)
	}
	f.exec(t, `UPDATE app_event_deliveries SET state='retry' WHERE application_id=$1 AND state='sending'`, id)
	f.check(t, `SELECT count(*) FILTER(WHERE topic='app.uninstalled' AND state='pending')=1 AND count(*) FILTER(WHERE state='cancelled')=3 FROM app_event_deliveries`)
}
