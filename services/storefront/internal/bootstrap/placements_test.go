package bootstrap

import (
	"io"
	"log/slog"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"tabcommerce.io/platform/pgtest"
	"tabcommerce.io/platform/sealedbox"
	"tabcommerce.io/storefront/internal/svc"
)

func TestStorefrontCheckoutNotices(t *testing.T) {
	t.Setenv("EDGE_ORIGIN_SECRET", "")
	db := pgtest.PristinePool(t)
	pgtest.Store(t, db)
	if _, err := db.Exec(t.Context(), `INSERT INTO domains(host,kind,is_primary) VALUES ('shop.test','custom',true);
 INSERT INTO users(email,name,password_hash) VALUES ('xa@example.org','test','hash');
 INSERT INTO memberships(user_id,role) SELECT id,'owner' FROM users WHERE email='xa@example.org';
 INSERT INTO integration_tokens(kind,id,name,token_hash,scopes,created_at,expires_at,quota_window)
 VALUES('app',gen_random_uuid(),'demo',sha256('mq_at_example'),'{products.read}',now(),now()+interval '1 hour',now());
 INSERT INTO external_apps(client_id,name,metadata,manifest_digest,metafield_namespace,scopes,token_id,family_hash,refresh_hash,installer_id)
 SELECT 'https://example.org/app','demo','{}',sha256('{}'),'app_demo',scopes,id,sha256('family'),sha256('mq_rt_example'),(SELECT id FROM users WHERE email='xa@example.org') FROM integration_tokens WHERE kind='app';
 INSERT INTO external_app_releases(app_id,manifest_digest,active,high_water)
 SELECT id,manifest_digest,'{"client_id":"https://example.org/app","sequence":1,"version":"v1","asset_url":"https://example.org/assets/","files":{"blocks/help.liquid":"{{ product.title }}","checkout/shipping.txt":"Ships on weekdays","checkout/script.txt":"<script>evil</script>"}}',1 FROM external_apps;
 INSERT INTO external_app_placements(slot,revision,draft,published,request_key,request_digest)
 SELECT 'checkout',1,'[{"secret":"draft"}]',jsonb_build_array(
 jsonb_build_object('installation_id',id,'target','checkout.shipping','path','checkout/shipping.txt'),
 jsonb_build_object('installation_id',id,'target','checkout.shipping','path','checkout/script.txt'),
 jsonb_build_object('installation_id',id,'target','checkout.shipping','path','blocks/help.liquid')),'one',sha256('one') FROM external_apps`); err != nil {
		t.Fatal(err)
	}
	key, err := sealedbox.GenerateKey()
	if err != nil {
		t.Fatal(err)
	}
	sc := &svc.ServiceContext{Config: svc.Config{Environment: "development", Secure: true, AssetsDir: t.TempDir()}, DB: db, SealingKey: key, Now: time.Now, Logger: slog.New(slog.NewTextHandler(io.Discard, nil))}
	router := NewRouter(sc, NewModules(sc))
	for _, v := range []struct {
		host, query string
		status      int
		body        string
	}{
		{"shop.test", "target=checkout.shipping", 200, `{"data":["Ships on weekdays"]}`},
		{"shop.test", "target=checkout.summary", 200, `{"data":[]}`},
		{"shop.test", "target=theme.block", 400, ""},
		{"shop.test", "target=checkout.summary&slot=theme", 400, ""},
		{"shop.test", "target=checkout.summary&target=checkout.shipping", 400, ""},
		{"unknown.test", "target=checkout.shipping", 404, ""},
	} {
		w := httptest.NewRecorder()
		r := httptest.NewRequest("GET", "https://"+v.host+"/api/storefront/v1/checkout/notices?"+v.query, nil)
		router.ServeHTTP(w, r)
		if w.Code != v.status || (v.body != "" && (strings.TrimSpace(w.Body.String()) != v.body || !strings.Contains(w.Header().Get("Cache-Control"), "no-store"))) {
			t.Fatalf("%v: %d %s", v, w.Code, w.Body.String())
		}
	}
}
