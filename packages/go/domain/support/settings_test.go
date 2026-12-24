package support

import (
	"errors"
	"testing"

	"github.com/google/uuid"
	"tabcommerce.io/platform/pgtest"
)

func TestConcurrentSettings(t *testing.T) {
	s := New(pgtest.PristinePool(t), t.TempDir())
	ctx, owner := t.Context(), uuid.New()
	type result struct {
		settings Settings
		err      error
	}
	results := make(chan result, 2)
	write := func(c SettingsCommand) {
		settings, err := s.UpdateSettings(ctx, owner, c)
		results <- result{settings, err}
	}
	open := SettingsCommand{Enabled: true, IdempotencyKey: "open"}
	go write(open)
	go write(open)
	for range 2 {
		got := <-results
		if got.err != nil || got.settings != (Settings{Enabled: true, Version: 1}) {
			t.Fatal(got)
		}
	}
	go write(SettingsCommand{ExpectedVersion: 1, IdempotencyKey: "close-a"})
	go write(SettingsCommand{ExpectedVersion: 1, IdempotencyKey: "close-b"})
	a, b := <-results, <-results
	if a.err != nil {
		a, b = b, a
	}
	if a.err != nil || a.settings != (Settings{Version: 2}) || !errors.Is(b.err, ErrConflict) {
		t.Fatal(a, b)
	}
}

func TestLinkedAccess(t *testing.T) {
	db := pgtest.PristinePool(t)
	ctx := t.Context()
	s := New(db, t.TempDir())
	owner, app := uuid.New(), uuid.New()
	_, err := db.Exec(ctx, `WITH token AS (
 INSERT INTO integration_tokens(kind,id,name,token_hash,scopes,created_at,expires_at,quota_window)
 VALUES('app',gen_random_uuid(),'support',sha256('access'),'{support.read,support.reply}',now(),now()+interval '1 hour',now()) RETURNING id)
 INSERT INTO external_apps(id,client_id,name,metadata,manifest_digest,scopes,token_id,family_hash,refresh_hash)
 SELECT $1,'https://example.org/app','support','{}',sha256('{}'),'{support.read,support.reply}',id,sha256('family'),sha256('refresh') FROM token`, app)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.UpdateSettings(ctx, owner, SettingsCommand{Enabled: true, InstallationID: uuid.NewString(), IdempotencyKey: "missing"}); !errors.Is(err, ErrConflict) {
		t.Fatal("unknown app", err)
	}
	cmd := SettingsCommand{Enabled: true, InstallationID: app.String(), IdempotencyKey: "linked"}
	got, err := s.UpdateSettings(ctx, owner, cmd)
	if err != nil || !got.Enabled || got.InstallationID != app.String() {
		t.Fatal(got, err)
	}
	if ok, e := s.Enabled(ctx); !ok || e != nil {
		t.Fatal(e)
	}
	if _, e := s.UpdateSettings(ctx, owner, SettingsCommand{Enabled: true, IdempotencyKey: "linked"}); !errors.Is(e, ErrConflict) {
		t.Fatal("changed intent", e)
	}
	if _, e := db.Exec(ctx, "UPDATE external_apps SET scopes='{support.read}'"); e != nil {
		t.Fatal(e)
	}
	got, err = s.Settings(ctx)
	if err != nil || got.Enabled || got.Version != 2 || got.InstallationID != "" {
		t.Fatal(got, err)
	}
	if _, e := s.UpdateSettings(ctx, owner, SettingsCommand{Enabled: true, ExpectedVersion: 2, IdempotencyKey: "independent"}); e != nil {
		t.Fatal(e)
	}
	if _, e := db.Exec(ctx, "UPDATE external_apps SET scopes='{products.read}'"); e != nil {
		t.Fatal(e)
	}
	if ok, e := s.Enabled(ctx); !ok || e != nil {
		t.Fatal("independent access lost", e)
	}
}
