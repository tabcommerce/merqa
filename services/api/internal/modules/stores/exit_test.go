package stores

import (
	"context"
	"errors"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"tabcommerce.io/api/internal/modules/audit"
	"tabcommerce.io/platform/pgtest"
	"testing"
)

func TestStoreExitLifecycle(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	st, err := f.svc.Create(ctx, f.user, "Exit store")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = f.svc.RequestExit(ctx, audit.Actor{StoreID: st.ID, UserID: f.user}, false); err == nil {
		t.Fatal("DNS/native acknowledgement omitted")
	}
	blocked := errors.New("subscription is active")
	f.svc.deps.ExitGuard = func(context.Context, uuid.UUID, func(pgx.Tx) error) error { return blocked }
	if _, err = f.svc.RequestExit(ctx, audit.Actor{StoreID: st.ID, UserID: f.user}, true); !errors.Is(err, blocked) {
		t.Fatal(err)
	}
	f.svc.deps.ExitGuard = nil
	state, err := f.svc.RequestExit(ctx, audit.Actor{StoreID: st.ID, UserID: f.user}, true)
	if err != nil || state.Phase != "pending" {
		t.Fatalf("%+v %v", state, err)
	}
	var events int
	if err = f.pool.QueryRow(ctx, `SELECT count(*) FROM audit_events WHERE action='store.disconnect_requested' AND outcome='succeeded'`).Scan(&events); err != nil || events != 1 {
		t.Fatalf("missing exit request audit: %d %v", events, err)
	}
	peer := fixtureWithPool(t, pgtest.IsolatedPool(t))
	other := pgtest.Store(t, peer.pool)
	otherState, err := peer.svc.Exit(ctx, other)
	if err != nil || otherState.Phase != "connected" {
		t.Fatalf("tenant leakage %+v %v", otherState, err)
	}
	if _, err = f.pool.Exec(ctx, `UPDATE store_exit SET phase='disconnected',completed_at=now() WHERE true`); err != nil {
		t.Fatal(err)
	}
	if state, err := f.svc.Exit(ctx, st.ID); err != nil || state.Phase != "disconnected" {
		t.Fatalf("completed disconnect: %+v %v", state, err)
	}
	if _, err := f.svc.Get(ctx, st.ID); err != nil {
		t.Fatalf("disconnect removed preferences: %v", err)
	}
}

func TestStoreExitRevokesDevelopmentResources(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	st, err := f.svc.Create(ctx, f.user, "Developer exit")
	if err != nil {
		t.Fatal(err)
	}
	peer := fixtureWithPool(t, pgtest.IsolatedPool(t))
	_, err = peer.svc.Create(ctx, peer.user, "Other developer")
	if err != nil {
		t.Fatal(err)
	}
	for _, fixture := range []*fixture{f, peer} {
		id := pgtest.Store(t, fixture.pool)
		exec := func(query string, args ...any) {
			t.Helper()
			if _, e := fixture.pool.Exec(ctx, query, args...); e != nil {
				t.Fatal(e)
			}
		}

		exec(`INSERT INTO developer_grants(id,user_id,device_name,scopes,access_hash,refresh_hash,access_expires_at,expires_at,created_at,last_used_at) VALUES(gen_random_uuid(),$1,'test',ARRAY['theme.read'],sha256($2::uuid::text::bytea),sha256(($2::uuid::text||'refresh')::bytea),now()+interval '1 hour',now()+interval '30 days',now(),now())`, fixture.user, id)
		exec(`INSERT INTO developer_attempts(device_hash,user_code_hash,device_name,scopes,state,user_id,expires_at,next_poll_at) VALUES(sha256($2::uuid::text::bytea),sha256(($2::uuid::text||'code')::bytea),'test',ARRAY['theme.read'],'approved',$1,now()+interval '10 minutes',now())`, fixture.user, id)
		exec(`WITH t AS (INSERT INTO themes(name,role) VALUES('test','unpublished') RETURNING *) INSERT INTO preview_sessions(theme_id,kind,token_hash,expires_at) SELECT id,'editor',sha256($1::uuid::text::bytea),now()+interval '1 hour' FROM t`, id)
		exec(`INSERT INTO theme_uploads(id,source_theme_id,target_theme_id,base_revision_id,target_base_version,digest,request_hash) SELECT gen_random_uuid(),id,id,gen_random_uuid(),1,sha256('x'::bytea),sha256('y'::bytea) FROM themes WHERE true`)
	}
	if _, err = f.svc.RequestExit(ctx, audit.Actor{StoreID: st.ID, UserID: f.user}, true); err != nil {
		t.Fatal(err)
	}
	var revoked bool
	var attempts, previews, uploads int
	if err = f.pool.QueryRow(ctx, `SELECT revoked,(SELECT count(*) FROM developer_attempts WHERE state='approved'),(SELECT count(*) FROM preview_sessions WHERE true),(SELECT count(*) FROM theme_uploads WHERE state IN ('prepared','transferring')) FROM developer_grants WHERE true`).Scan(&revoked, &attempts, &previews, &uploads); err != nil || !revoked || attempts+previews+uploads != 0 {
		t.Fatalf("exit retained development access: %v %d %d %d %v", revoked, attempts, previews, uploads, err)
	}
	if err = peer.pool.QueryRow(ctx, `SELECT revoked FROM developer_grants WHERE true`).Scan(&revoked); err != nil || revoked {
		t.Fatalf("other tenant changed: %v %v", revoked, err)
	}
}
