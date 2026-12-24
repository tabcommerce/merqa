package placements

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/google/uuid"
	"tabcommerce.io/platform/pgtest"
)

const releaseJSON = `{"client_id":"https://example.org/app","sequence":1,"version":"v1","asset_url":"https://example.org/assets/","files":{"blocks/help.liquid":"{{ product.title }}","blocks/banner.liquid":"{% render 'banner' %}","schema/help.json":"{\"name\":\"Help\"}","snippets/banner.liquid":"secret-source","checkout/shipping.txt":"Ships on weekdays"}}`

func TestPlacementTargets(t *testing.T) {
	for _, v := range []struct {
		target, template string
		want             bool
	}{
		{"checkout.summary", "", true},
		{"checkout.shipping", "product", false},
		{"checkout.pay", "", false},
		{"checkout.thank_you", "", true},
		{"theme.block", "product.alt", true},
		{"theme.block", "collection", true},
		{"theme.block", "../layout", false},
		{"theme.block", "checkout", false},
		{"theme.embed", "", true},
	} {
		if validTarget(v.target, v.template) != v.want {
			t.Error(v)
		}
	}
}

func TestPlacementLifecycle(t *testing.T) {
	ctx := t.Context()
	db := pgtest.PristinePool(t)
	s := New(db, false)
	exec := func(query string, args ...any) {
		t.Helper()
		if _, err := db.Exec(ctx, query, args...); err != nil {
			t.Fatal(err)
		}
	}
	exec(`INSERT INTO users(email,name,password_hash) VALUES ('xa@example.org','test','hash');
 INSERT INTO memberships(user_id,role) SELECT id,'owner' FROM users WHERE email='xa@example.org';
 INSERT INTO integration_tokens(kind,id,name,token_hash,scopes,created_at,expires_at,quota_window)
 VALUES('app',gen_random_uuid(),'demo',sha256('mq_at_example'),'{products.read}',now(),now()+interval '1 hour',now());
 INSERT INTO external_apps(client_id,name,metadata,manifest_digest,metafield_namespace,scopes,token_id,family_hash,refresh_hash,installer_id)
 SELECT 'https://example.org/app','demo','{}',sha256('{}'),'app_demo',scopes,id,sha256('family'),sha256('mq_rt_example'),(SELECT id FROM users WHERE email='xa@example.org') FROM integration_tokens WHERE kind='app';`)
	exec("INSERT INTO external_app_releases(app_id,manifest_digest,active,high_water) SELECT id,manifest_digest,$1,1 FROM external_apps", releaseJSON)
	var owner, id, theme uuid.UUID
	if err := db.QueryRow(ctx, "SELECT installer_id,id FROM external_apps").Scan(&owner, &id); err != nil {
		t.Fatal(err)
	}
	if err := db.QueryRow(ctx, "INSERT INTO themes(name,role) VALUES('Example','unpublished') RETURNING id").Scan(&theme); err != nil {
		t.Fatal(err)
	}
	slot := theme.String()
	all, err := s.Catalog(ctx, owner, "", "")
	if err != nil || len(all) != 3 {
		t.Fatal(all, err)
	}
	b, _ := json.Marshal(all)
	if strings.Contains(string(b), "secret-source") || !strings.Contains(string(b), "Help") {
		t.Fatal(string(b))
	}
	filtered, err := s.Catalog(ctx, owner, "theme.block", "product")
	if err != nil || len(filtered) != 2 || filtered[1].Path != "blocks/help.liquid" {
		t.Fatal(filtered, err)
	}
	help := AppPlacement{ID: "help", InstallationID: id, Path: "blocks/help.liquid", Target: "theme.block", Template: "product", Section: "main", Index: 2, Settings: map[string]any{"custom": []any{true, "demo"}}}
	banner := AppPlacement{ID: "banner", InstallationID: id, Path: "blocks/banner.liquid", Target: "theme.embed", Position: "body_end"}
	notice := AppPlacement{ID: "notice", InstallationID: id, Path: "checkout/shipping.txt", Target: "checkout.shipping"}
	save := PlacementCommand{Action: "save", IdempotencyKey: "save", Draft: []AppPlacement{help, banner}}
	get := func(template string, n int) {
		t.Helper()
		batch, err := s.Theme(ctx, theme, template)
		if err != nil || (n == 0 && batch != nil) || (n > 0 && (batch == nil || len(batch.Placements) != n || len(batch.Packages) != 1)) {
			t.Fatal(template, batch, err)
		}
		if batch != nil {
			files := batch.Packages[id.String()].Files
			if files["snippets/banner.liquid"] != "secret-source" || files["checkout/shipping.txt"] != "" {
				t.Fatal(files)
			}
		}
	}
	run := func(c PlacementCommand, want error) PlacementState {
		t.Helper()
		state, err := s.Update(ctx, owner, slot, c)
		if !errors.Is(err, want) {
			t.Fatal(c, err, want)
		}
		return state
	}
	for _, bad := range [][]AppPlacement{{help, help}, {help, notice}, {{ID: "bad", InstallationID: id, Path: "snippets/banner.liquid", Target: "theme.embed", Position: "head"}}, {{ID: "bad", InstallationID: id, Path: "blocks/banner.liquid", Target: "theme.embed", Position: "head", Settings: map[string]any{"field": strings.Repeat("a", 8192)}}}} {
		run(PlacementCommand{Action: "save", IdempotencyKey: "bad", Draft: bad}, ErrInvalid)
	}
	run(save, nil)
	if got := run(save, nil); got.Revision != 1 || len(got.Published) != 0 || got.CanRollback {
		t.Fatal(got)
	}
	run(PlacementCommand{Action: "publish", IdempotencyKey: "save", ExpectedRevision: 1}, ErrConflict)
	preview, err := s.Preview(ctx, owner, slot, PlacementPreview{Target: "theme.block", Template: "product"})
	if err != nil || len(preview) != 1 || preview[0].AppPlacement.Index != 2 {
		t.Fatal(preview, err)
	}
	get("product", 0)
	run(PlacementCommand{Action: "publish", IdempotencyKey: "publish", ExpectedRevision: 1}, nil)
	run(save, ErrConflict)
	get("product", 0)
	exec("UPDATE themes SET role='main' WHERE id=$1", theme)
	get("product", 2)
	get("collection", 1)
	banner.Disabled = true
	run(PlacementCommand{Action: "save", IdempotencyKey: "hide", ExpectedRevision: 2, Draft: []AppPlacement{banner}}, nil)
	get("collection", 1)
	run(PlacementCommand{Action: "publish", IdempotencyKey: "publish2", ExpectedRevision: 3}, nil)
	get("product", 0)
	if got := run(PlacementCommand{Action: "rollback", IdempotencyKey: "undo", ExpectedRevision: 4}, nil); got.CanRollback || len(got.Draft) != 2 {
		t.Fatal(got)
	}
	run(PlacementCommand{Action: "rollback", IdempotencyKey: "twice", ExpectedRevision: 5}, ErrConflict)
	get("product", 2)
	exec("UPDATE external_app_releases SET active=active #- '{files,blocks/help.liquid}'")
	get("product", 1)
	run(PlacementCommand{Action: "publish", IdempotencyKey: "publish3", ExpectedRevision: 5}, ErrInvalid)
	slot = "checkout"
	run(save, ErrInvalid)
	run(PlacementCommand{Action: "save", IdempotencyKey: "save", Draft: []AppPlacement{notice}}, nil)
	run(PlacementCommand{Action: "publish", IdempotencyKey: "publish", ExpectedRevision: 1}, nil)
	if notes, err := s.Checkout(ctx, "checkout.shipping"); err != nil || len(notes) != 1 || notes[0] != "Ships on weekdays" {
		t.Fatal(notes, err)
	}
	exec("UPDATE external_apps SET state='uninstalled',uninstalled_at=now(),purge_at=now(),family_hash=NULL,refresh_hash=NULL; UPDATE integration_tokens SET revoked_at=now() WHERE kind='app'")
	if all, err := s.Catalog(ctx, owner, "", ""); err != nil || len(all) != 0 {
		t.Fatal(all, err)
	}
	if notes, err := s.Checkout(ctx, "checkout.shipping"); err != nil || len(notes) != 0 {
		t.Fatal(notes, err)
	}
	get("product", 0)
	exec("DELETE FROM themes WHERE id=$1", theme)
	if _, err := s.Get(ctx, owner, theme.String()); !errors.Is(err, ErrNotFound) {
		t.Fatal(err)
	}
}
