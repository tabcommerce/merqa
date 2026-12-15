package integrations

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"tabcommerce.io/api/internal/persistence/postgres/sqlc"
)

func seedApp(t *testing.T, s *Service, user uuid.UUID) (string, uuid.UUID) {
	t.Helper()
	raw := "mq_at_" + strings.Repeat("x", 43)
	id := uuid.New()
	_, e := s.deps.DB.Exec(t.Context(), `WITH token AS (INSERT INTO integration_tokens(kind,id,name,token_hash,scopes,created_at,expires_at,quota_window)
 VALUES('app',$1,'demo',$2,'{products.read,orders.read}',now(),now()+interval '1 hour',now()) RETURNING id)
 INSERT INTO external_apps(client_id,name,metadata,manifest_digest,scopes,token_id,family_hash,refresh_hash,installer_id)
 SELECT 'https://example.org/app','demo','{}',sha256('{}'),'{products.read}',id,sha256('family'),sha256('refresh'),$3 FROM token`, id, digest(raw), user)
	if e != nil {
		t.Fatal(e)
	}
	return raw, id
}

func TestAppTokenAdmissionMatchesOwnerKey(t *testing.T) {
	s, db, user, store, now := fixture(t)
	ctx := t.Context()
	owner, e := s.Create(ctx, user, store, CreateRequest{ID: uuid.New(), Name: "owner", Scopes: []string{"products.read"}, ExpiresAt: now.Add(24 * time.Hour)})
	if e != nil {
		t.Fatal(e)
	}
	raw, id := seedApp(t, s, user)
	begin := func(key, scope string) (Admission, error) { return s.Begin(ctx, key, scope, "probe", uuid.New()) }
	if _, e := begin(raw, "orders.read"); !errors.Is(e, ErrScope) {
		t.Fatal(e)
	}
	if _, e := begin("mq_rt_"+strings.Repeat("x", 64), ""); !errors.Is(e, ErrUnauthorized) {
		t.Fatal(e)
	}
	var xmin string
	for i := range 2 {
		a, e := begin(raw, "products.read")
		if e != nil || a.InstallationID == nil || a.ClientID == nil || a.ID != id || a.UserID != uuid.Nil || len(a.Scopes) != 1 {
			t.Fatal("admission", e)
		}
		var version string
		if e = db.QueryRow(ctx, `SELECT xmin::text FROM external_apps WHERE confirmed`).Scan(&version); e != nil || i == 1 && version != xmin {
			t.Fatal("confirmation writes", e)
		}
		xmin = version
	}
	var rate *RateError
	if _, e = begin(raw, ""); !errors.As(e, &rate) {
		t.Fatal("app concurrency", e)
	}
	a, e := begin(owner.Token, "")
	if e != nil || a.InstallationID != nil || a.ClientID != nil || a.UserID != user {
		t.Fatal("owner admission", e)
	}
	s.Finish(ctx, a, 200)
	if _, e = db.Exec(ctx, `UPDATE integration_requests SET finished_at=now(),status=200 WHERE token_id=$1`, id); e != nil {
		t.Fatal(e)
	}
	if _, e = db.Exec(ctx, `UPDATE integration_tokens SET quota_used=120,quota_window=date_trunc('minute',now()) WHERE id=$1`, id); e != nil {
		t.Fatal(e)
	}
	if _, e = begin(raw, ""); !errors.As(e, &rate) {
		t.Fatal("app quota", e)
	}
	if _, e = begin(owner.Token, ""); e != nil {
		t.Fatal("owner quota", e)
	}
	if _, e = db.Exec(ctx, "UPDATE integration_tokens SET expires_at=now() WHERE id=$1", id); e != nil {
		t.Fatal(e)
	}
	if _, e = begin(raw, ""); !errors.Is(e, ErrUnauthorized) {
		t.Fatal("expired", e)
	}
}

func TestAppRowsAreNotOwnerIntegrations(t *testing.T) {
	s, db, user, store, now := fixture(t)
	ctx := t.Context()
	_, id := seedApp(t, s, user)
	if rows, e := s.List(ctx, user, store); e != nil || len(rows) != 0 {
		t.Fatal(e)
	}
	if _, e := s.Get(ctx, user, store, id); !errors.Is(e, ErrNotFound) {
		t.Fatal(e)
	}
	if _, e := s.Update(ctx, user, store, id, UpdateRequest{Name: "other", Scopes: []string{"products.read"}, ExpectedRevision: 1}); !errors.Is(e, ErrNotFound) {
		t.Fatal(e)
	}
	if _, e := s.Rotate(ctx, user, store, id, RotateRequest{ExpectedRevision: 1, ExpiresAt: now.Add(24 * time.Hour)}); !errors.Is(e, ErrNotFound) {
		t.Fatal(e)
	}
	if e := s.Revoke(ctx, user, store, id); !errors.Is(e, ErrNotFound) {
		t.Fatal(e)
	}
	if e := s.Delete(ctx, user, store, id); !errors.Is(e, ErrNotFound) {
		t.Fatal(e)
	}
	if n, e := sqlc.New(db).CountActiveIntegrationTokens(ctx, stamp(*now)); e != nil || n != 0 {
		t.Fatal(n, e)
	}
}

func TestInstallationFollowsTheStore(t *testing.T) {
	s, db, user, _, _ := fixture(t)
	raw, _ := seedApp(t, s, user)
	ctx := t.Context()
	if _, e := db.Exec(ctx, "DELETE FROM memberships WHERE user_id=$1", user); e != nil {
		t.Fatal(e)
	}
	if _, e := s.Begin(ctx, raw, "", "probe", uuid.New()); !errors.Is(e, ErrUnauthorized) {
		t.Fatal(e)
	}
	if _, e := db.Exec(ctx, `WITH u AS (INSERT INTO users(email,name,password_hash) VALUES ('next@example.org','next','hash') RETURNING id) INSERT INTO memberships(user_id,role) SELECT id,'owner' FROM u`); e != nil {
		t.Fatal(e)
	}
	if _, e := s.Begin(ctx, raw, "", "probe", uuid.New()); e != nil {
		t.Fatal(e)
	}
}
