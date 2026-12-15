package bootstrap

import (
	"encoding/json"
	"fmt"
	"testing"

	"github.com/google/uuid"
	"tabcommerce.io/platform/eventbus"
	"tabcommerce.io/platform/pgtest"
	"tabcommerce.io/platform/pgtest/roletest"
	"tabcommerce.io/platform/riverqueue"
)

func TestEnrolledAdminRedirectsUseNativeSource(t *testing.T) {
	w := storeFixtureWithPool(t, pgtest.PristinePool(t))
	if err := eventbus.Initialize(t.Context(), w.db, eventbus.Topic); err != nil {
		t.Fatal(err)
	}
	if err := riverqueue.Migrate(t.Context(), w.db, w.sc.Logger); err != nil {
		t.Fatal(err)
	}

	w.sc.DB = roletest.Committed(t, w.db, "../../../../db/roles/api.sql", "redirects_admin_")
	w.router = newRouter(w.sc)
	exec := func(sql string, args ...any) {
		t.Helper()
		if _, err := w.db.Exec(t.Context(), sql, args...); err != nil {
			t.Fatal(err)
		}
	}
	exec(`INSERT INTO commerce.storefront_redirect_versions(source_id,last_id,revision) VALUES ($1,1,3)`, w.store)
	exec(`INSERT INTO commerce.storefront_redirects(source_id,id,source_path,target,kind,resource_id) VALUES ($1,1,'/former/','/current/','manual',0)`, w.store)
	request := func(method, path, body string, want int) (string, int) {
		t.Helper()
		r := w.admin(method, "/api/v1/storefront-urls"+path, body)
		if r.Code != want {
			t.Fatalf("%s %s: %d %s; want %d", method, path, r.Code, r.Body, want)
		}
		if want != 200 {
			return "", 0
		}
		var envelope struct {
			Data struct {
				Version   string
				Redirects []struct{ Target string }
			}
		}
		if err := json.Unmarshal(r.Body.Bytes(), &envelope); err != nil {
			t.Fatal(err)
		}
		if len(envelope.Data.Redirects) > 0 && envelope.Data.Redirects[0].Target != "/current/" {
			t.Fatal("wrong redirect target")
		}
		return envelope.Data.Version, len(envelope.Data.Redirects)
	}
	old, count := request("GET", "", "", 200)
	if len(old) != 64 || count != 1 {
		t.Fatal("missing PG redirect")
	}
	body := func(version, fields string) string {
		return fmt.Sprintf(`{"expected_version":%q,"idempotency_key":%q,%s}`, version, uuid.NewString(), fields)
	}
	// Unknown route occupancy must not be inferred from an empty mirror or from Woo.
	request("POST", "/redirect", body(old, `"source":"/new","target":"/target"`), 503)
	version, count := request("POST", "/delete", body(old, `"ids":["1"]`), 200)
	if version == old || count != 0 {
		t.Fatal("delete did not publish")
	}

	request("POST", "/delete", body(old, `"ids":["1"]`), 409)

	if got, n := request("GET", "", "", 200); got != version || n != 0 {
		t.Fatal("pairing changed native redirects")
	}
}
