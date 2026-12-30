package stores

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"tabcommerce.io/api/internal/modules/themes"
	"tabcommerce.io/domain/commerce/nativesource"
	"tabcommerce.io/platform/assetstore"
	"tabcommerce.io/platform/pgtest"
)

func TestConfigurationExportExcludesCredentials(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	st, err := f.svc.Create(ctx, f.user, "Export store")
	if err != nil {
		t.Fatal(err)
	}
	f.svc.deps.PrepareThemeExport = func(_ context.Context, id uuid.UUID) (ThemeArchive, error) {
		if id != st.ID {
			t.Fatal("wrong tenant")
		}
		return fixedArchive("themes"), nil
	}
	write, err := f.svc.Export(ctx, st.ID)
	if err != nil {
		t.Fatal(err)
	}
	var buffer bytes.Buffer
	if err = write(ctx, &buffer); err != nil {
		t.Fatal(err)
	}
	out := buffer.Bytes()
	z, err := zip.NewReader(bytes.NewReader(out), int64(len(out)))
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, file := range z.File {
		r, _ := file.Open()
		b, _ := io.ReadAll(r)
		r.Close()
		text := string(b)
		if file.Name == "store.json" {
			var config struct {
				ID   uuid.UUID `json:"id"`
				Name string    `json:"name"`
			}
			if err := json.Unmarshal(b, &config); err != nil || config.ID != st.ID || config.Name != "Export store" {
				t.Fatalf("export lost the store's identity: %+v %v", config, err)
			}
			// A store connects to no site: neither a site address nor a site identity is exported.
			found = !strings.Contains(text, "wordpress_url") && !strings.Contains(text, "source_id")
		}
		if strings.Contains(text, "secret") || strings.Contains(text, "verified_at") {
			t.Fatalf("credential state in %s", file.Name)
		}
	}
	if !found {
		t.Fatal("public store configuration missing")
	}
}

type fixedArchive string

func (a fixedArchive) WriteTo(_ context.Context, w io.Writer) error {
	_, err := io.WriteString(w, string(a))
	return err
}

func exportMembers(t *testing.T, svc *Service, store uuid.UUID) map[string][]byte {
	t.Helper()
	write, err := svc.Export(t.Context(), store)
	if err != nil {
		t.Fatal(err)
	}
	var body bytes.Buffer
	if err = write(t.Context(), &body); err != nil {
		t.Fatal(err)
	}
	z, err := zip.NewReader(bytes.NewReader(body.Bytes()), int64(body.Len()))
	if err != nil {
		t.Fatal(err)
	}
	files := map[string][]byte{}
	for _, f := range z.File {
		r, err := f.Open()
		if err != nil {
			t.Fatal(err)
		}
		b, err := io.ReadAll(r)
		r.Close()
		if err != nil {
			t.Fatal(err)
		}
		if _, dup := files[f.Name]; dup {
			t.Fatal("duplicate member", f.Name)
		}
		files[f.Name] = b
	}
	return files
}

func TestExportManifestAndOwnership(t *testing.T) {
	f := newFixture(t)
	otherFixture := fixtureWithPool(t, pgtest.IsolatedPool(t))
	a, b := pgtest.Store(t, f.pool), pgtest.Store(t, otherFixture.pool)
	assets := assetstore.Dir{Root: t.TempDir()}
	ts := themes.New(themes.Deps{DB: f.pool, Assets: assets})
	f.svc.deps.PrepareThemeExport = func(ctx context.Context, store uuid.UUID) (ThemeArchive, error) { return ts.PrepareExport(ctx, store) }
	staff := uuid.New()
	for _, fixture := range []*fixture{f, otherFixture} {
		exportSQL(t, fixture, `INSERT INTO users(id,email,name,password_hash) VALUES($1,$2,'Shared employee','fixture')`, staff, staff.String()+"@example.test")
	}
	t.Cleanup(func() { f.pool.Exec(context.Background(), `DELETE FROM users WHERE id=$1`, staff) })
	foreign := []string{"ForeignCanary", b.String()}

	for _, v := range []struct {
		id   uuid.UUID
		name string
	}{{a, "OwnMarket"}, {b, "ForeignCanaryMarket"}} {
		f := map[uuid.UUID]*fixture{a: f, b: otherFixture}[v.id]
		role, family := uuid.New(), uuid.New()
		exportSQL(t, f, `UPDATE stores SET password_message=$1 WHERE singleton`, v.name+" Welcome")
		exportSQL(t, f, `INSERT INTO notification_template_texts(key,language,subject,html) VALUES('customer_invoice','ja',$1,'<p>Saved</p>')`, v.name+" Japanese")
		exportSQL(t, f, `INSERT INTO notification_templates(key,subject,html) VALUES('order',$1,'<p>Hello</p>')`, v.name+" Order")
		exportSQL(t, f, `INSERT INTO feed_id_rules(base,meta_key,plugin,evidence) VALUES('meta',$1,'woo-product-feed-pro','plugin')`, v.name+"_Merchant")
		exportSQL(t, f, `INSERT INTO store_payment_connections(provider,live,generation,status,provider_account_id,bound_at) VALUES('stripe',false,1,'connected',$1,now())`, v.name+" Account")
		exportSQL(t, f, `INSERT INTO merchant_media_usage(allocated_bytes) VALUES(120)`)
		mirrorSHA := sha256.Sum256([]byte(v.name + " image"))
		exportSQL(t, f, `INSERT INTO merchant_media_uploads(id,request_id,content_type,body_bytes,source_sha256,state,reserved_at,expires_at,public_key) VALUES(gen_random_uuid(),gen_random_uuid(),'image/png',120,$1,'ready',now(),now()+interval '2 minutes',$2)`, mirrorSHA[:], "stores/"+v.id.String()+"/uploads/"+v.name+".png")
		exportSQL(t, f, `INSERT INTO merchant_media_retention(state,entitled,observed_at) VALUES('active',true,now())`)
		exportSQL(t, f, `INSERT INTO memberships(user_id,role) VALUES($1,'owner')`, f.user)
		exportSQL(t, f, `INSERT INTO session_buffer(bucket_start,channel,source,landing,device,country,sessions,cart_sessions) VALUES('2026-01-01','direct','', '/a','desktop','US',3,1), ('2026-01-01','direct','', '/b','desktop','US',4,0)`)
		exportSQL(t, f, `INSERT INTO team_roles(id,name) VALUES($1,$2)`, role, v.name+" Role")
		exportSQL(t, f, `INSERT INTO team_members(user_id,role,role_id) VALUES($1,'custom',$2)`, staff, role)
		exportSQL(t, f, `INSERT INTO font_families(id,scope,handle,name,category,fallback,license,source) VALUES($1,'store','custom_example',$2,'display','serif','merchant','upload')`, family, v.name+" Font")
		body := []byte(v.name + " unique font bytes")
		sha := sha256.Sum256(body)
		if err := assets.Put(sha, body); err != nil {
			t.Fatal(err)
		}
		exportSQL(t, f, `INSERT INTO font_faces(family_id,style,weight,subset,sha256,size,format) VALUES($1,'normal',400,'all',$2,$3,'woff')`, family, sha[:], len(body))
		if v.id == b {
			foreign = append(foreign, role.String(), family.String(), hex.EncodeToString(sha[:]), base64.StdEncoding.EncodeToString(body))
		}
		if _, err := f.pool.Exec(t.Context(), `INSERT INTO store_markets( markets) VALUES(jsonb_build_array(jsonb_build_object('id','root','name',$1::text),jsonb_build_object('id','child','name','Child','inheritance',jsonb_build_object('shipping','inherit'))))`, v.name); err != nil {
			t.Fatal(err)
		}
		if _, err := f.pool.Exec(t.Context(), `INSERT INTO shipping_options(id,market_id,position,enabled,title,rates) VALUES(1,'root',1,true,$1,'[]')`, v.name+" Shipping"); err != nil {
			t.Fatal(err)
		}
	}
	files := exportMembers(t, f.svc, a)
	var manifest struct {
		Files     map[string]string `json:"files"`
		StoreID   uuid.UUID         `json:"store_id"`
		Integrity map[string]struct {
			Bytes  int64
			SHA256 string
		} `json:"integrity"`
	}
	if err := json.Unmarshal(files["manifest.json"], &manifest); err != nil {
		t.Fatal("manifest", err)
	}
	if len(files) != len(manifest.Files) {
		t.Fatal("manifest count", len(files), len(manifest.Files))
	}
	if manifest.StoreID != a || len(manifest.Integrity) != len(files)-1 {
		t.Fatal("owner archive missing tenant-bound member receipts")
	}
	for name, body := range files {
		if name != "manifest.json" {
			r := manifest.Integrity[name]
			if r.Bytes != int64(len(body)) || r.SHA256 != fmt.Sprintf("%x", sha256.Sum256(body)) {
				t.Fatal("wrong uncompressed member digest", name)
			}
		}
		if manifest.Files[name] == "" {
			t.Fatal("undocumented member", name)
		}
		for _, needle := range foreign {
			if bytes.Contains(body, []byte(needle)) {
				t.Fatal("foreign data in", name)
			}
		}
	}
	var notifications struct {
		Texts []struct {
			Key, Language, Subject, HTML string
			UpdatedAt                    string `json:"updated_at"`
		} `json:"template_texts"`
	}
	if err := json.Unmarshal(files["notifications.json"], &notifications); err != nil || len(notifications.Texts) != 1 {
		t.Fatalf("missing language text: %v", err)
	}
	text := notifications.Texts[0]
	if text.Key != "customer_invoice" || text.Language != "ja" || text.Subject != "OwnMarket Japanese" || text.HTML != "<p>Saved</p>" || text.UpdatedAt == "" {
		t.Fatalf("exported text: %+v", text)
	}
	for name, value := range map[string]string{
		"preferences.json": "OwnMarket Welcome", "notifications.json": "OwnMarket Order",
		"customer-events.json": "OwnMarket_Merchant", "payments.json": "OwnMarket Account",
		"media.json": "OwnMarket.png", "staff.json": "OwnMarket Role",
		"fonts.json": "OwnMarket Font", "content.json": base64.StdEncoding.EncodeToString([]byte("OwnMarket unique font bytes")),
	} {
		if !bytes.Contains(files[name], []byte(value)) {
			t.Fatal("missing store data", name)
		}
	}
	if !strings.Contains(string(files["markets.json"]), "inherit") || !strings.Contains(string(files["shipping.json"]), `"market_name": "OwnMarket"`) {
		t.Fatal("missing inheritance or resolved shipping market")
	}
}

func exportSQL(t *testing.T, f *fixture, query string, args ...any) {
	t.Helper()
	if _, err := f.pool.Exec(t.Context(), query, args...); err != nil {
		t.Fatal(err)
	}
}

func TestExportOriginalPaymentReceipts(t *testing.T) {
	f := newFixture(t)
	f.svc.deps.PrepareThemeExport = func(context.Context, uuid.UUID) (ThemeArchive, error) { return fixedArchive("themes"), nil }
	otherFixture := fixtureWithPool(t, pgtest.IsolatedPool(t))
	own, other := pgtest.Store(t, f.pool), pgtest.Store(t, otherFixture.pool)
	command, capture := uuid.New(), uuid.New() // collide internal IDs across tenants
	for _, store := range []uuid.UUID{own, other} {
		f := map[uuid.UUID]*fixture{own: f, other: otherFixture}[store]
		exportSQL(t, f, `INSERT INTO commerce.payment_captures(id,source,checkout_id,quote_revision,attempt_id,provider,mode,merchant,connection_generation,payment_reference,currency,captured_minor,woo_order_id,original_lines) VALUES($1,'retired_origin','closed',3,2,'stripe','test',$2,4,'pi_old','USD',1088,57,'{"42":{"net":1000,"quantity":2,"taxes":{"7":88}}}')`, capture, store.String())
		exportSQL(t, f, `INSERT INTO commerce.payment_refunds(command_id,receipt_id,actor_id,intent_digest,amount_minor,prior_refunded,lines,kind,state,refund_reference,woo_refund_id) VALUES($1,$2,$3,sha256('intent'),544,0,'{"42":{"quantity":1,"net":500,"taxes":{"7":44}}}','external','projected','bank_old',81)`, command, capture, f.user)
	}
	exportSQL(t, f, `UPDATE commerce.payment_captures SET disputes='{"dp_first":"lost"}',dispute_revision=2 WHERE id=$1`, capture)
	raw := exportMembers(t, f.svc, own)["payments.json"]
	var history struct {
		Captures []struct {
			ID       uuid.UUID
			Source   string
			Disputes map[string]string
			Amount   int64 `json:"captured_minor"`
			Order    int64 `json:"woo_order_id"`
		}
		Refunds []struct {
			Receipt   uuid.UUID `json:"receipt_id"`
			Reference string    `json:"refund_reference"`
			Native    int64     `json:"woo_refund_id"`
			Lines     map[string]struct{ Taxes map[string]int64 }
		}
	}
	if err := json.Unmarshal(raw, &history); err != nil || len(history.Captures) != 1 || len(history.Refunds) != 1 {
		t.Fatalf("missing store receipts: %+v %v", history, err)
	}
	c, r := history.Captures[0], history.Refunds[0]
	if c.ID != capture || c.Source != "retired_origin" || c.Amount != 1088 || c.Order != 57 || c.Disputes["dp_first"] != "lost" || r.Receipt != c.ID || r.Reference != "bank_old" || r.Native != 81 || r.Lines["42"].Taxes["7"] != 44 {
		t.Fatalf("changed receipt/line: %+v %+v", c, r)
	}
	// Closure evidence is scoped to a winding epoch: it is not portable authority after restore.
	for _, forbidden := range []string{other.String(), command.String(), "intent_digest", "dispatch_started", "dispute_revision", "window_", "closed_at"} {
		if bytes.Contains(raw, []byte(forbidden)) {
			t.Fatal("foreign merchant or replay state in export")
		}
	}
}

func TestExportSecretCanaries(t *testing.T) {
	f := newFixture(t)
	ctx := t.Context()
	st, err := f.svc.Create(ctx, f.user, "Canary shop")
	if err != nil {
		t.Fatal(err)
	}
	id := st.ID
	ts := themes.New(themes.Deps{DB: f.pool, Assets: assetstore.Dir{Root: filepath.Join(t.TempDir(), "assets")}})
	th, err := ts.InstallStarter(ctx, id, "Canary theme")
	if err != nil {
		t.Fatal(err)
	}
	f.svc.deps.PrepareThemeExport = func(ctx context.Context, id uuid.UUID) (ThemeArchive, error) { return ts.PrepareExport(ctx, id) }

	// Exercise each credential family in storage, including independently sealed
	// versions, hashes and legacy/free-text locations that an unrestricted row
	// serialization would reveal. Keep raw, JSON bytea and base64 canaries.
	forbidden := map[string][][]byte{}
	remember := func(label string, b []byte) []byte {
		forbidden[label] = append(forbidden[label], b, []byte(hex.EncodeToString(b)), []byte(base64.StdEncoding.EncodeToString(b)), []byte(base64.RawURLEncoding.EncodeToString(b)))
		return b
	}
	marker := func(label string) string {
		return string(remember(label, []byte("PRIVATE-"+label+"-"+uuid.NewString())))
	}
	hash := func(label string) []byte { v := sha256.Sum256([]byte(marker(label))); return remember(label, v[:]) }
	seal := func(label, text string) []byte {
		v, err := f.admin.Public().Seal([]byte(text))
		if err != nil {
			t.Fatal(err)
		}
		return remember(label, v)
	}
	secret := func(label string) []byte { return seal(label, marker(label)) }
	exec := func(q string, args ...any) { t.Helper(); exportSQL(t, f, q, args...) }
	exec(`UPDATE stores SET password=$1,password_token=$2 WHERE singleton`, marker("store-password"), hash("store-cookie"))
	exec(`UPDATE users SET password_hash=$2 WHERE id=$1`, f.user, marker("account-hash"))
	exec(`INSERT INTO sessions(user_id,token_hash,expires_at) VALUES($1,$2,now())`, f.user, hash("session"))
	exec(`INSERT INTO account_codes(user_id,purpose,code_hash,created_at,expires_at) VALUES($1,'reset',$2,now(),now()+interval '1 day')`, f.user, hash("account-recovery"))
	exec(`INSERT INTO meta_conversion_settings(pixel_id,sealed_token,enabled,state,test_event_code) VALUES('123',$1,true,'active',$2)`, secret("meta-purchase"), marker("conversion-test-code"))
	mail := fmt.Sprintf(`{"provider":"smtp","host":"smtp.example.test","port":587,"username":"shop","api_key":%q,"password":%q}`, marker("mail-provider"), marker("smtp-password"))
	exec(`INSERT INTO notification_settings(sealed_config) VALUES($1)`, seal("mail-envelope", mail))
	exec(`INSERT INTO notification_deliveries(event_id,template,recipient,provider_id,failure_reason,order_id) VALUES(gen_random_uuid(),'order',$1,$2,$3,8242)`, marker("recipient"), marker("provider-message"), marker("provider-error"))
	exec(`INSERT INTO review_settings(admin_key,storefront_key) VALUES($1,$2)`, secret("reviews-admin"), secret("reviews-storefront"))
	exec(`INSERT INTO application_installations(id,creator_id,name,topics,desired_state,revision,config,created_at,updated_at)
 VALUES(gen_random_uuid(),$1,'Webhooks',ARRAY['product.changed'],'active',1,$2,now(),now())`, f.user, seal("webhook-envelope", fmt.Sprintf(`{"secret":%q,"url":%q}`, marker("webhook-signing"), marker("webhook-private-url"))))
	t.Cleanup(func() {
		f.pool.Exec(context.Background(), `DELETE FROM application_installations WHERE true`)
	})
	exec(`INSERT INTO integration_tokens(id,user_id,name,scopes,token_hash,created_at,expires_at,quota_window) VALUES(gen_random_uuid(),$1,'Reporting',ARRAY['products.read'],$2,now(),now(),now())`, f.user, hash("integration"))
	exec(`WITH token AS (
 INSERT INTO integration_tokens(kind,id,name,token_hash,scopes,created_at,expires_at,quota_window)
 VALUES('app',gen_random_uuid(),'Demo',$1,'{products.read}',now(),now()+interval '1 hour',now()) RETURNING id,scopes)
 INSERT INTO external_apps(client_id,name,metadata,manifest_digest,scopes,token_id,family_hash,refresh_hash,previous_refresh_hash)
 SELECT 'https://app.example/client','Demo','{}',sha256('{}'),scopes,id,$2,$3,$4 FROM token`,
		hash("app-access"), hash("app-family"), hash("app-refresh"), hash("app-previous"))
	exec(`INSERT INTO store_payment_connections(provider,live,status,state_hash,session_hash,initiated_by,state_expires_at) VALUES('stripe',false,'pending_oauth',$1,$2,$3,now())`, hash("payment-state"), hash("payment-session"), f.user)
	region := uuid.New()
	regionOrigin := "https://" + marker("regional-origin") + ".example.test"
	exec(`INSERT INTO regional_nodes(id,name,region,origin,token_hash) VALUES($1,'West region','west',$2,$3)`, region, regionOrigin, hash("regional-auth"))
	exec(`INSERT INTO regional_assignments(desired_node_id,active_node_id) VALUES($1,$1)`, region)
	t.Cleanup(func() {
		f.pool.Exec(context.Background(), `DELETE FROM regional_assignments WHERE true`)
		f.pool.Exec(context.Background(), `DELETE FROM regional_nodes WHERE id=$1`, region)
	})
	exec(`INSERT INTO team_invitations(email,role,token_hash,expires_at,created_by) VALUES('member@example.test','staff',$1,now(),$2)`, hash("invite"), f.user)
	exec(`INSERT INTO preview_sessions(theme_id,token_hash,kind,custom_data_grant,expires_at) VALUES($1,$2,'editor',$3,now())`, th.ID, hash("preview-token"), marker("preview-grant"))
	host := "host-" + id.String() + ".test"
	exec(`INSERT INTO custom_domains(host,token,records) VALUES($1,$2,jsonb_build_array($3::text))`, host, marker("dns-token"), marker("dns-challenge"))
	t.Cleanup(func() { f.pool.Exec(context.Background(), `DELETE FROM custom_domains WHERE host=$1`, host) })
	exec(`INSERT INTO audit_events(action,resource_type,resource_id,outcome,changes,error) VALUES('app.save','application',$1,'failed',jsonb_build_object('payload',$2::text),$3)`, marker("legacy-resource"), marker("legacy-audit"), marker("legacy-error"))

	device := uuid.New()
	exec(`INSERT INTO developer_attempts(device_hash,user_code_hash,device_name,scopes,user_id,expires_at,next_poll_at) VALUES($1,$2,'Local CLI','{}',$3,now(),now())`, hash("cli-device"), hash("cli-code"), f.user)
	exec(`INSERT INTO developer_grants(id,user_id,device_name,scopes,access_hash,refresh_hash,access_expires_at,expires_at,created_at,last_used_at) VALUES($1,$2,'Local CLI','{}',$3,$4,now(),now(),now(),now())`, device, f.user, hash("cli-access"), hash("cli-refresh"))
	exec(`INSERT INTO developer_refresh_history(token_hash,grant_id) VALUES($1,$2)`, hash("cli-old-refresh"), device)

	write, err := f.svc.Export(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	var archive bytes.Buffer
	if err = write(ctx, &archive); err != nil {
		t.Fatal(err)
	}
	check := func(name string, b []byte) {
		t.Helper()
		for label, forms := range forbidden {
			for _, v := range forms {
				if bytes.Contains(b, v) {
					t.Fatalf("%s leaks %s", name, label)
				}
			}
		}
	}
	var scan func(string, []byte)
	scan = func(name string, b []byte) {
		t.Helper()
		check(name, b)
		z, err := zip.NewReader(bytes.NewReader(b), int64(len(b)))
		if err != nil {
			t.Fatal(err)
		}
		for _, file := range z.File {
			r, err := file.Open()
			if err != nil {
				t.Fatal(err)
			}
			body, err := io.ReadAll(r)
			r.Close()
			if err != nil {
				t.Fatal(err)
			}
			check("member name", []byte(file.Name))
			if strings.HasSuffix(file.Name, ".zip") {
				scan(file.Name, body)
			} else {
				check(file.Name, body)
			}
			if file.Name == "content.json" {
				var rows []struct {
					Body []byte `json:"content_base64"`
				}
				if err := json.Unmarshal(body, &rows); err != nil {
					t.Fatal(err)
				}
				for _, r := range rows {
					check("decoded content.json file body", r.Body)
				}
			}
			if file.Name == "integrations.json" && !bytes.Contains(body, []byte("https://app.example/client")) {
				t.Fatal("missing external app metadata")
			}
			if file.Name == "preferences.json" && !bytes.Contains(body, []byte("West region")) {
				t.Fatal("missing assigned region name")
			}
			if file.Name == "notifications.json" && !bytes.Contains(body, []byte(`"order_id": 8242`)) {
				t.Fatal("missing delivery order link")
			}
			if file.Name == "notifications.json" && !bytes.Contains(body, []byte(`"configured": true`)) {
				t.Fatal("configured mail transport missing")
			}
		}
	}
	scan("outer archive", archive.Bytes())
}

func TestLargeStoreExport(t *testing.T) {
	f := newFixture(t)
	store := pgtest.Store(t, f.pool)
	ctx := t.Context()
	ts := themes.New(themes.Deps{DB: f.pool, Assets: assetstore.Dir{Root: t.TempDir()}})
	if _, err := ts.InstallStarter(ctx, store, "Large fixture"); err != nil {
		t.Fatal(err)
	}
	f.svc.deps.PrepareThemeExport = func(ctx context.Context, id uuid.UUID) (ThemeArchive, error) { return ts.PrepareExport(ctx, id) }
	const n = 65537
	exportSQL(t, f, `INSERT INTO audit_events(action,resource_type,resource_id,outcome) SELECT 'theme.save','theme',i::text,'succeeded' FROM generate_series(1,$1::integer) i`, n)
	file, err := os.CreateTemp(t.TempDir(), "large-*.zip")
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	start := time.Now()
	write, err := f.svc.Export(ctx, store)
	if err != nil {
		t.Fatal(err)
	}
	if err = write(ctx, file); err != nil {
		t.Fatal(err)
	}
	elapsed := time.Since(start)
	stat, err := file.Stat()
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("%d audit events plus starter theme and history: %d ZIP bytes in %s", n, stat.Size(), elapsed)
	z, err := zip.NewReader(file, stat.Size())
	if err != nil {
		t.Fatal(err)
	}
	for _, member := range z.File {
		if member.Name == "audit.json" {
			r, err := member.Open()
			if err != nil {
				t.Fatal(err)
			}
			defer r.Close()
			var data struct{ Events []struct{ ID int64 } }
			if err = json.NewDecoder(r).Decode(&data); err != nil {
				t.Fatal(err)
			}
			if len(data.Events) != n {
				t.Fatalf("delivered %d of %d", len(data.Events), n)
			}
			for i := 1; i < n; i++ {
				if data.Events[i-1].ID >= data.Events[i].ID {
					t.Fatal("repeated or unordered page", i)
				}
			}
			return
		}
	}
	t.Fatal("audit.json missing")
}

func TestExportHistoricalContent(t *testing.T) {
	f := newFixture(t)
	id := pgtest.Store(t, f.pool)
	ctx := t.Context()
	ts := themes.New(themes.Deps{DB: f.pool, ContentObjects: assetstore.NewDirectoryThemeObjects(t.TempDir()), Assets: assetstore.Dir{Root: t.TempDir()}})
	f.svc.deps.PrepareThemeExport = func(ctx context.Context, id uuid.UUID) (ThemeArchive, error) { return ts.PrepareExport(ctx, id) }
	themeID, rev := uuid.New(), uuid.New()
	body := []byte("Historical stylesheet " + rev.String())
	sum := sha256.Sum256(body)
	if err := ts.StageFiles(ctx, id, map[string][]byte{"assets/removed.css": body}); err != nil {
		t.Fatal(err)
	}
	exportSQL(t, f, `INSERT INTO themes(id,name,role,version) VALUES($1,'Main','main',2)`, themeID)
	tx, err := f.pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)
	if _, err = tx.Exec(ctx, `INSERT INTO theme_revisions(id,theme_id,theme_version,source,digest) VALUES($1,$2,1,'save',$3)`, rev, themeID, sum[:]); err != nil {
		t.Fatal(err)
	}
	if _, err = tx.Exec(ctx, `INSERT INTO theme_revision_files(revision_id,path,sha256,size) VALUES($1,'assets/removed.css',$2,$3), ($1,'assets/duplicate.css',$2,$3)`, rev, sum[:], len(body)); err != nil {
		t.Fatal(err)
	}
	if err = tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	files := exportMembers(t, f.svc, id)
	for _, v := range []string{rev.String(), "assets/removed.css", "assets/duplicate.css", hex.EncodeToString(sum[:])} {
		if !bytes.Contains(files["theme-history.json"], []byte(v)) {
			t.Fatal("missing historical file metadata", v)
		}
	}
	var content []struct {
		Hash string `json:"sha256"`
		Body []byte `json:"content_base64"`
	}
	if err := json.Unmarshal(files["content.json"], &content); err != nil {
		t.Fatal(err)
	}
	if len(content) != 1 || content[0].Hash != hex.EncodeToString(sum[:]) || !bytes.Equal(content[0].Body, body) {
		t.Fatal("historical bytes were lost or duplicated")
	}
}

// The push channel tables are dropped (migration 156): the export names none of their collections and
// keeps the Tag Manager container, the Conversions API setting (never its token) and the product ID rule.
func TestExportOmitsPushChannelTables(t *testing.T) {
	f := newFixture(t)
	store := pgtest.Store(t, f.pool)
	ts := themes.New(themes.Deps{DB: f.pool, Assets: assetstore.Dir{Root: t.TempDir()}})
	f.svc.deps.PrepareThemeExport = func(ctx context.Context, store uuid.UUID) (ThemeArchive, error) { return ts.PrepareExport(ctx, store) }
	exportSQL(t, f, `INSERT INTO google_tag_containers(container_id) VALUES('GTM-EXPORT1')`)
	exportSQL(t, f, `INSERT INTO meta_conversion_settings(pixel_id,sealed_token,enabled,state) VALUES('4242',$1,true,'active')`, []byte("never-exported-token"))
	exportSQL(t, f, `INSERT INTO feed_id_rules(base,prefix,plugin,evidence) VALUES('id','gla_','google-listings-and-ads','plugin')`)
	files := exportMembers(t, f.svc, store)
	if _, ok := files["channels.json"]; ok {
		t.Fatal("channels.json still exported")
	}
	var events map[string]json.RawMessage
	if err := json.Unmarshal(files["customer-events.json"], &events); err != nil {
		t.Fatal(err)
	}
	for _, gone := range []string{"google", "google_feeds", "google_sync_preferences", "meta_catalog"} {
		if _, ok := events[gone]; ok {
			t.Errorf("collection %s still exported", gone)
		}
	}
	body := string(files["customer-events.json"])
	if !strings.Contains(body, "GTM-EXPORT1") || !strings.Contains(body, `"4242"`) || !strings.Contains(body, `"gla_"`) || strings.Contains(body, "never-exported-token") {
		t.Fatalf("customer-events.json: %s", body)
	}
}

// archiveBucket is the private exit bucket as the API sees it: signed GET only.
type archiveBucket struct {
	bodies    map[string][]byte
	opened    []string
	afterOpen func()
}

func (b *archiveBucket) Open(_ context.Context, key string) (io.ReadCloser, int64, error) {
	b.opened = append(b.opened, key)
	body, ok := b.bodies[key]
	if !ok {
		return nil, 0, fmt.Errorf("no object %s", key)
	}
	if b.afterOpen != nil {
		b.afterOpen()
	}
	return io.NopCloser(bytes.NewReader(body)), int64(len(body)), nil
}

// Covers the owner archive only: App Data has no attachments on this baseline.
func TestScopedArchiveAndAttachmentDownload(t *testing.T) {
	ctx, pool := context.Background(), pgtest.Pool(t)
	peerDB, fencedDB := pgtest.IsolatedPool(t), pgtest.IsolatedPool(t)
	a, b, fenced := pgtest.Store(t, pool), pgtest.Store(t, peerDB), pgtest.Store(t, fencedDB)
	pools := map[uuid.UUID]*pgxpool.Pool{a: pool, b: peerDB, fenced: fencedDB}
	bucket := &archiveBucket{bodies: map[string][]byte{}}
	archives := func(id uuid.UUID) Archives { return Archives{DB: pools[id], Objects: bucket} }
	exec := func(store uuid.UUID, query string, args ...any) {
		t.Helper()
		if _, err := pools[store].Exec(ctx, query, args...); err != nil {
			t.Fatal(err)
		}
	}
	// Each store has one owner; ownerOf is who the session of a request to that store belongs to.
	ownerOf := map[uuid.UUID]uuid.UUID{}
	for _, store := range []uuid.UUID{a, b, fenced} {
		var user uuid.UUID
		if err := pools[store].QueryRow(ctx, `INSERT INTO users(email,name,password_hash) VALUES($1,'Owner','x') RETURNING id`, "archive-"+uuid.NewString()+"@example.test").Scan(&user); err != nil {
			t.Fatal(err)
		}
		exec(store, `INSERT INTO memberships(user_id,role) VALUES($1,'owner')`, user)
		t.Cleanup(func() { _, _ = pools[store].Exec(context.Background(), `DELETE FROM users WHERE id=$1`, user) })
		ownerOf[store] = user
	}
	key := func(store, generation uuid.UUID, name string) string {
		return "exit/stores/" + store.String() + "/" + generation.String() + "/" + name
	}
	// publish stands in for Jobs: it records a generation's objects and makes it the store's archive.
	publish := func(store uuid.UUID, manifest, part, rows string) uuid.UUID {
		t.Helper()
		generation := uuid.New()
		for name, body := range map[string]string{"manifest.json": manifest, part: rows} {
			sum := sha256.Sum256([]byte(body))
			exec(store, `INSERT INTO commerce.exit_archive_objects(generation,name,bytes,sha256,gc_after) VALUES($1,$2,$3,$4,now())`, generation, name, len(body), sum[:])
			bucket.bodies[key(store, generation, name)] = []byte(body)
		}
		sum := sha256.Sum256([]byte(manifest))
		exec(store, `UPDATE commerce.exit_archives SET state='ready',generation=$1,verified_generation=$1,manifest_sha256=$2,archive_bytes=$3,archive_files=2,ready_at=now(),expires_at=now()+interval '1 hour' WHERE state='requested'`, generation, sum[:], len(manifest)+len(rows))
		return generation
	}
	read := func(store, request uuid.UUID, name string) (string, error) {
		object, err := archives(store).Open(ctx, store, ownerOf[store], request, name)
		if err != nil {
			return "", err
		}
		body, err := io.ReadAll(object.Body)
		if closeErr := object.Body.Close(); err == nil {
			err = closeErr
		}
		return string(body), err
	}
	refused := func(why string, store, request uuid.UUID, name string) {
		t.Helper()
		before := len(bucket.opened)
		if body, err := read(store, request, name); err != ErrArchiveNotFound || body != "" || len(bucket.opened) != before {
			t.Fatalf("%s: body=%q err=%v, object reads %d", why, body, err, len(bucket.opened)-before)
		}
	}

	if _, err := archives(a).Get(ctx, a, ownerOf[a]); err != ErrArchiveNotFound {
		t.Fatalf("archive before any request: %v", err)
	}
	first, err := archives(a).Request(ctx, a, ownerOf[a])
	if err != nil || first.State != "requested" || first.RequestID == uuid.Nil {
		t.Fatalf("request: %+v %v", first, err)
	}
	if again, err := archives(a).Request(ctx, a, ownerOf[a]); err != nil || again.RequestID != first.RequestID {
		t.Fatalf("a queued request was replaced: %+v %v", again, err)
	}
	refused("not generated yet", a, first.RequestID, "manifest.json")
	other, err := archives(b).Request(ctx, b, ownerOf[b])
	if err != nil {
		t.Fatal(err)
	}
	genA := publish(a, "manifest-A", "app-data.json.part-000001", "rows-A")
	genB := publish(b, "manifest-B", "only-b.json.part-000001", "rows-B")

	wantManifest := sha256.Sum256([]byte("manifest-A"))
	ready, err := archives(a).Get(ctx, a, ownerOf[a])
	if err != nil || ready.State != "ready" || ready.RequestID != first.RequestID || ready.Files != 2 || ready.Bytes != 16 || ready.ManifestSHA256 != hex.EncodeToString(wantManifest[:]) || ready.ExpiresAt == nil {
		t.Fatalf("generated archive: %+v %v", ready, err)
	}
	// Both stores hold a member of the same name; each reads only its own.
	for store, want := range map[uuid.UUID][2]string{a: {first.RequestID.String(), "manifest-A"}, b: {other.RequestID.String(), "manifest-B"}} {
		if body, err := read(store, uuid.MustParse(want[0]), "manifest.json"); err != nil || body != want[1] {
			t.Fatalf("own manifest: %q %v", body, err)
		}
	}
	if body, err := read(a, first.RequestID, "app-data.json.part-000001"); err != nil || body != "rows-A" {
		t.Fatalf("own volume: %q %v", body, err)
	}
	// Another store's owner, and a user who owns nothing, are nobody here: no request, no status, no object read.
	for _, stranger := range []uuid.UUID{ownerOf[b], uuid.New()} {
		before := len(bucket.opened)
		if _, err := archives(a).Open(ctx, a, stranger, first.RequestID, "manifest.json"); err != ErrArchiveNotFound || len(bucket.opened) != before {
			t.Fatalf("non-owner download: %v, object reads %d", err, len(bucket.opened)-before)
		}
		if got, err := archives(a).Get(ctx, a, stranger); err != ErrArchiveNotFound {
			t.Fatalf("non-owner status: %+v %v", got, err)
		}
		if got, err := archives(a).Request(ctx, a, stranger); err != ErrArchiveNotFound {
			t.Fatalf("non-owner request: %+v %v", got, err)
		}
	}
	if kept, err := archives(a).Get(ctx, a, ownerOf[a]); err != nil || kept.RequestID != first.RequestID || kept.State != "ready" {
		t.Fatalf("a non-owner's request changed the archive: %+v %v", kept, err)
	}
	// Ownership is checked again after the object has been read: a session resolved before the
	// owner was suspended or removed releases no byte, and has no access afterwards.
	for _, revoke := range []string{`UPDATE memberships SET suspended_at=now() `, `DELETE FROM memberships `} {
		bucket.afterOpen = func() { exec(a, revoke) }
		opened := len(bucket.opened)
		if body, err := read(a, first.RequestID, "manifest.json"); err != ErrArchiveNotFound || body != "" || len(bucket.opened) != opened+1 {
			t.Fatalf("ownership lost during the object read: %q, %v", body, err)
		}
		bucket.afterOpen = nil
		refused("no longer an owner", a, first.RequestID, "manifest.json")
		if got, err := archives(a).Get(ctx, a, ownerOf[a]); err != ErrArchiveNotFound {
			t.Fatalf("status after losing ownership: %+v %v", got, err)
		}
		exec(a, `DELETE FROM memberships WHERE true`)
		exec(a, `INSERT INTO memberships(user_id,role) VALUES($1,'owner')`, ownerOf[a])
		if body, err := read(a, first.RequestID, "manifest.json"); err != nil || body != "manifest-A" {
			t.Fatalf("restored owner: %q %v", body, err)
		}
	}
	refused("another store's request", b, first.RequestID, "manifest.json")
	refused("request of another store", a, other.RequestID, "manifest.json")
	refused("unknown request", a, uuid.New(), "manifest.json")
	refused("another store's member name", a, first.RequestID, "only-b.json.part-000001")
	refused("path into another generation", a, first.RequestID, genB.String()+"/manifest.json")
	refused("traversal", a, first.RequestID, "../../"+b.String()+"/"+genB.String()+"/manifest.json")
	refused("unrecorded name", a, first.RequestID, "manifest.json.part-000001")
	refused("empty name", a, first.RequestID, "")

	// The recorded digest and length, not the bucket, decide what a download may deliver.
	volume := key(a, genA, "app-data.json.part-000001")
	for _, wrong := range []string{"rows-B", "rows", "rows-A and more"} {
		bucket.bodies[volume] = []byte(wrong)
		if body, err := read(a, first.RequestID, "app-data.json.part-000001"); err == nil || body != "" {
			t.Fatalf("delivered %q for a volume recorded as rows-A", body)
		}
	}
	bucket.bodies[volume] = []byte("rows-A")

	if kept, err := archives(a).Request(ctx, a, ownerOf[a]); err != nil || kept.RequestID != first.RequestID || kept.State != "ready" {
		t.Fatalf("a fresh archive was regenerated: %+v %v", kept, err)
	}
	exec(a, `UPDATE commerce.exit_archives SET expires_at=now()-interval '1 second' WHERE true`)
	refused("expired", a, first.RequestID, "manifest.json")
	if expired, err := archives(a).Get(ctx, a, ownerOf[a]); err != nil || expired.State != "withdrawn" || expired.Reason != "expired" {
		t.Fatalf("expired archive: %+v %v", expired, err)
	}
	next, err := archives(a).Request(ctx, a, ownerOf[a])
	if err != nil || next.State != "requested" || next.RequestID == first.RequestID || next.ManifestSHA256 != "" {
		t.Fatalf("request after expiry: %+v %v", next, err)
	}
	refused("superseded request", a, first.RequestID, "manifest.json")
	refused("new request before generation", a, next.RequestID, "manifest.json")

	// What Jobs' RevokeExitArchives leaves behind when personal data is erased.
	bucket.afterOpen = func() {
		exec(b, `UPDATE commerce.exit_archives SET state='withdrawn',reason='erasure',generation=NULL,manifest_sha256=NULL,archive_bytes=NULL,archive_files=NULL,ready_at=NULL,expires_at=NULL WHERE true`)
	}
	if body, err := read(b, other.RequestID, "manifest.json"); err != ErrArchiveNotFound || body != "" {
		t.Fatalf("erased during object read: %q, %v", body, err)
	}
	bucket.afterOpen = nil
	refused("withdrawn by erasure", b, other.RequestID, "manifest.json")
	if gone, err := archives(b).Get(ctx, b, ownerOf[b]); err != nil || gone.State != "withdrawn" || gone.Reason != "erasure" {
		t.Fatalf("erased archive: %+v %v", gone, err)
	}
	// An erasure fence on a store that never asked is not an owner request.
	exec(fenced, `INSERT INTO commerce.exit_archives(request_id,state,reason) VALUES(gen_random_uuid(),'withdrawn','erasure')`)
	if _, err := archives(fenced).Get(ctx, fenced, ownerOf[fenced]); err != ErrArchiveNotFound {
		t.Fatalf("fence shown as a request: %v", err)
	}
	if fresh, err := archives(fenced).Request(ctx, fenced, ownerOf[fenced]); err != nil || fresh.State != "requested" {
		t.Fatalf("request over a fence: %+v %v", fresh, err)
	}
}

func TestOwnerErasureRequestIsDurableAndScoped(t *testing.T) {
	ctx, pool := context.Background(), pgtest.Pool(t)
	peerDB := pgtest.IsolatedPool(t)
	a, b := pgtest.Store(t, pool), pgtest.Store(t, peerDB)
	pools := map[uuid.UUID]*pgxpool.Pool{a: pool, b: peerDB}
	exec := func(store uuid.UUID, query string, args ...any) {
		t.Helper()
		if _, err := pools[store].Exec(ctx, query, args...); err != nil {
			t.Fatal(err)
		}
	}
	ownerOf := map[uuid.UUID]uuid.UUID{}
	for _, store := range []uuid.UUID{a, b} {
		var user uuid.UUID
		if err := pools[store].QueryRow(ctx, `INSERT INTO users(email,name,password_hash) VALUES($1,'Owner','x') RETURNING id`, "erasure-"+uuid.NewString()+"@example.test").Scan(&user); err != nil {
			t.Fatal(err)
		}
		exec(store, `INSERT INTO memberships(user_id,role) VALUES($1,'owner')`, user)
		t.Cleanup(func() { _, _ = pools[store].Exec(context.Background(), `DELETE FROM users WHERE id=$1`, user) })
		ownerOf[store] = user
	}
	erasures := func(id uuid.UUID) Erasures { return Erasures{DB: pools[id]} }
	for _, bad := range []struct {
		email    string
		customer int64
	}{{"", 0}, {"not an address", 0}, {"Name <subject@example.test>", 0}, {"subject@example.test", -1}} {
		if got, err := erasures(a).Request(ctx, a, ownerOf[a], bad.email, bad.customer); err != ErrErasureSubject {
			t.Fatalf("subject %+v: %+v %v", bad, got, err)
		}
	}
	// A customer ID names a customer of this store: the request is bound to the source Storefront writes
	// customer accounts under, with no Woo connection involved.
	source := nativesource.ID(a)
	first, err := erasures(a).Request(ctx, a, ownerOf[a], " Subject@Example.TEST ", 7)
	if err != nil || first.State != "pending" || first.Email != "subject@example.test" || first.CustomerID != 7 || first.ErasedAt != nil || first.CompletedAt != nil || first.Retrying {
		t.Fatalf("request: %+v %v", first, err)
	}
	var bound uuid.UUID
	var by uuid.UUID
	if err := pool.QueryRow(ctx, `SELECT customer_source_id,requested_by FROM commerce.privacy_erasures WHERE id=$1`, first.ID).Scan(&bound, &by); err != nil || bound != source || by != ownerOf[a] {
		t.Fatalf("stored request: source=%s by=%s %v", bound, by, err)
	}
	if again, err := erasures(a).Request(ctx, a, ownerOf[a], "subject@example.test", 7); err != nil || again.ID != first.ID {
		t.Fatalf("an open erasure was duplicated: %+v %v", again, err)
	}
	if other, err := erasures(a).Request(ctx, a, ownerOf[a], "subject@example.test", 0); err != nil || other.ID == first.ID || other.CustomerID != 0 {
		t.Fatalf("a different subject shared a request: %+v %v", other, err)
	}
	// The same subject in another store is that store's own request.
	peer, err := erasures(b).Request(ctx, b, ownerOf[b], "subject@example.test", 0)
	if err != nil || peer.ID == first.ID {
		t.Fatalf("peer request: %+v %v", peer, err)
	}
	// A caller who is not the store's owner learns nothing about it, not even whether it is connected.
	if got, err := erasures(b).Request(ctx, b, ownerOf[a], "", 7); !errors.Is(err, ErrErasureNotFound) {
		t.Fatalf("non-owner probed the store's connection: %+v %v", got, err)
	}
	for _, stranger := range []uuid.UUID{ownerOf[b], uuid.New()} {
		if got, err := erasures(a).Request(ctx, a, stranger, "new@example.test", 0); !errors.Is(err, ErrErasureNotFound) {
			t.Fatalf("non-owner request: %+v %v", got, err)
		}
		if got, err := erasures(a).Request(ctx, a, stranger, "subject@example.test", 7); !errors.Is(err, ErrErasureNotFound) {
			t.Fatalf("non-owner learned of an open request: %+v %v", got, err)
		}
		if got, err := erasures(a).Get(ctx, a, stranger, first.ID); err != ErrErasureNotFound {
			t.Fatalf("non-owner status: %+v %v", got, err)
		}
		if got, err := erasures(a).List(ctx, a, stranger); !errors.Is(err, ErrErasureNotFound) || got != nil {
			t.Fatalf("non-owner list: %+v %v", got, err)
		}
	}
	if got, err := erasures(b).Get(ctx, b, ownerOf[b], first.ID); err != ErrErasureNotFound {
		t.Fatalf("another store's request by id: %+v %v", got, err)
	}
	var strangers int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM commerce.privacy_erasures WHERE email='new@example.test'`).Scan(&strangers); err != nil || strangers != 0 {
		t.Fatalf("a non-owner left %d requests: %v", strangers, err)
	}

	// Progress as Jobs records it.
	exec(a, `UPDATE commerce.privacy_erasures SET state='reviews',attempts=2 WHERE id=$1`, first.ID)
	if got, err := erasures(a).Get(ctx, a, ownerOf[a], first.ID); err != nil || got.State != "erasing" || !got.Retrying {
		t.Fatalf("erasing: %+v %v", got, err)
	}
	exec(a, `UPDATE commerce.privacy_erasures SET state='accounts',attempts=0 WHERE id=$1`, first.ID)
	if got, err := erasures(a).Get(ctx, a, ownerOf[a], first.ID); err != nil || got.State != "erasing" || got.Retrying || got.ErasedAt != nil {
		t.Fatalf("erasing accounts: %+v %v", got, err)
	}
	exec(a, `UPDATE commerce.privacy_erasures SET state='purging',scanned_at=now(),attempts=0 WHERE id=$1`, first.ID)
	if got, err := erasures(a).Get(ctx, a, ownerOf[a], first.ID); err != nil || got.State != "purging" || got.ErasedAt == nil || got.CompletedAt != nil || got.Retrying {
		t.Fatalf("purging: %+v %v", got, err)
	}
	exec(a, `UPDATE commerce.privacy_erasures SET state='completed',completed_at=now(),email='',customer_source_id=NULL,customer_id=NULL WHERE id=$1`, first.ID)
	list, err := erasures(a).List(ctx, a, ownerOf[a])
	if err != nil || len(list) != 2 {
		t.Fatalf("list: %+v %v", list, err)
	}
	for _, e := range list {
		if done := e.ID == first.ID; done != (e.State == "completed") || done != (e.Email == "" && e.CustomerID == 0 && e.CompletedAt != nil) {
			t.Fatalf("listed request: %+v", e)
		}
	}
	// A completed erasure does not block asking again for the same subject.
	if next, err := erasures(a).Request(ctx, a, ownerOf[a], "subject@example.test", 7); err != nil || next.ID == first.ID || next.State != "pending" {
		t.Fatalf("request after completion: %+v %v", next, err)
	}
	exec(a, `INSERT INTO commerce.privacy_erasures(requested_by,email) SELECT $1,'bulk'||n||'@example.test' FROM generate_series(1,98) n`, ownerOf[a])
	if got, err := erasures(a).Request(ctx, a, ownerOf[a], "one-too-many@example.test", 0); err != ErrErasureBusy {
		t.Fatalf("101st open request: %+v %v", got, err)
	}
	if got, err := erasures(b).Request(ctx, b, ownerOf[b], "one-too-many@example.test", 0); err != nil || got.State != "pending" {
		t.Fatalf("another store was limited: %+v %v", got, err)
	}
}
