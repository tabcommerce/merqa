package bootstrap

import (
	"crypto/sha256"
	"encoding/hex"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	platformhttp "tabcommerce.io/platform/http"

	"github.com/google/uuid"

	"tabcommerce.io/domain/siteverification"
	"tabcommerce.io/platform/pgtest"
	"tabcommerce.io/platform/sealedbox"
	"tabcommerce.io/storefront/internal/modules/pages"
	"tabcommerce.io/storefront/internal/svc"
	"tabcommerce.io/storefront/internal/testutil/nativefixture"
)

func TestHomeVerificationTags(t *testing.T) {
	db := pgtest.Pool(t)
	key, _ := sealedbox.GenerateKey()
	host := "v-" + uuid.NewString() + ".test"
	_, themeID := seedStore(t, db, host, "Demo")
	sc := &svc.ServiceContext{Config: svc.Config{Environment: "development", PreviewDomain: "preview.test", AdminOrigin: "https://admin.test", AssetsBaseURL: "https://assets.test"}, Logger: slog.New(slog.NewTextHandler(io.Discard, nil)), DB: db, Now: time.Now, SealingKey: key}
	server := httptest.NewServer(withTestWorker(t, NewRouter(sc, NewModules(sc))))
	t.Cleanup(server.Close)
	client := server.Client()
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	get := func(t *testing.T, host, path string, status int) (string, http.Header) {
		t.Helper()
		req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, server.URL+path, nil)
		if err != nil {
			t.Fatal(err)
		}
		req.Host = host
		resp, err := client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		body, err := io.ReadAll(resp.Body)
		if err != nil {
			t.Fatal(err)
		}
		if resp.StatusCode != status {
			t.Fatalf("expected %d, got %d: %s", status, resp.StatusCode, body)
		}
		return string(body), resp.Header
	}
	head := func(status int) string {
		t.Helper()
		body, _ := get(t, host, "/", status)
		h, _, ok := strings.Cut(body, "</head>")
		if !ok {
			t.Fatalf("missing home page head at status %d", status)
		}
		return h
	}
	before := head(200)
	if _, err := db.Exec(t.Context(), `INSERT INTO site_verification_tags(name,content) VALUES('google-site-verification','one'),('google-site-verification','two')`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(t.Context(), `INSERT INTO edge_cache_state(generation) VALUES(1) ON CONFLICT (singleton) DO UPDATE SET generation=edge_cache_state.generation+1`); err != nil {
		t.Fatal(err)
	}
	after := head(200)
	for _, v := range []string{"one", "two"} {
		tag := `<meta name="google-site-verification" content="` + v + `">`
		if strings.Count(after, tag) != 1 {
			t.Fatalf("missing or duplicate %s", v)
		}
		after = strings.Replace(after, tag, "", 1)
	}
	if after != before {
		t.Fatal("unrelated head bytes changed")
	}
	token := strings.ReplaceAll(uuid.NewString(), "-", "")
	hash := sha256.Sum256([]byte(token))
	if _, err := db.Exec(t.Context(), `INSERT INTO preview_sessions(theme_id,token_hash,kind,expires_at) VALUES($1,$2,'editor',now()+interval '1 hour')`, themeID, hash[:]); err != nil {
		t.Fatal(err)
	}
	alias := "alias-" + host
	if _, err := db.Exec(t.Context(), `UPDATE domains SET is_primary=true WHERE host=$1`, host); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(t.Context(), `INSERT INTO domains(host,kind) VALUES($1,'custom')`, alias); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name, host, path string
		status           int
	}{
		{"preview", token + ".preview.test", "/", http.StatusOK},
		{"search", host, "/search", http.StatusOK},
		{"alias redirect", alias, "/", http.StatusMovedPermanently},
	} {
		t.Run(tc.name, func(t *testing.T) {
			body, headers := get(t, tc.host, tc.path, tc.status)
			if strings.Contains(body, "google-site-verification") {
				t.Fatal("response included a store verification tag")
			}
			if tc.host == alias {
				if location := headers.Get("Location"); location != "http://"+host+"/" {
					t.Fatalf("alias redirected to %q", location)
				}
			} else if !strings.Contains(body, "</head>") {
				t.Fatal("missing rendered page head")
			}
			if tc.name == "preview" {
				scripts := regexp.MustCompile(`<script src="(/__merqa/[^"]+)"`).FindAllStringSubmatch(body, -1)
				if !slices.ContainsFunc(scripts, func(m []string) bool { return m[1] == "/__merqa/form.js" }) {
					t.Fatal("the editor preview does not load the form script a newly added form section needs")
				}
				for _, m := range scripts {
					get(t, tc.host, m[1], http.StatusOK)
				}
			}
		})
	}
	if _, err := db.Exec(t.Context(), `UPDATE stores SET password_enabled=true,password='fixture' WHERE singleton`); err != nil {
		t.Fatal(err)
	}
	locked := head(401)
	if strings.Count(locked, `<meta name="google-site-verification"`) != 2 {
		t.Fatal("password response omitted public home proofs")
	}
}

func TestRenderersOmitInvalidVerificationPair(t *testing.T) {
	valid := siteverification.Tag{Name: "p:domain_verify", Content: "valid-proof"}
	invalid := siteverification.Tag{Name: "msvalidate.01", Content: `broken" <proof`}
	password := func(tags []siteverification.Tag) string {
		return string(pages.BuiltinPasswordPage(pages.PasswordShop{}, pages.PasswordView{VerificationTags: tags}))
	}
	for _, tc := range []struct {
		name   string
		render func([]siteverification.Tag) string
	}{{"home head", siteverification.Head}, {"password page", password}} {
		t.Run(tc.name, func(t *testing.T) {
			baseline := tc.render([]siteverification.Tag{valid})
			if !strings.Contains(baseline, `<meta name="p:domain_verify" content="valid-proof">`) {
				t.Fatal("valid control tag missing")
			}
			if got := tc.render([]siteverification.Tag{invalid, valid}); got != baseline {
				t.Fatal("adding an invalid verification pair changed the rendered HTML")
			}
		})
	}
}

func TestLockedPreviewMedia(t *testing.T) {
	db := pgtest.IsolatedPool(t)
	key, _ := sealedbox.GenerateKey()
	host := "locked.test"
	store, theme := seedStore(t, db, host, "Demo", func(files map[string][]byte) {
		// The default banner hides its cover. Exercise both the cover and rich text.
		files["templates/collection.json"] = []byte(`{"sections":{"banner":{"type":"collection-banner","settings":{"show_image":true,"show_description":true}}},"order":["banner"]}`)
	})
	dir := t.TempDir()
	body := []byte("sample")
	digest := sha256.Sum256(body)
	name := hex.EncodeToString(digest[:]) + "/sample.png"
	if err := os.MkdirAll(dir+"/media/"+hex.EncodeToString(digest[:]), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(dir+"/media/"+name, body, 0600); err != nil {
		t.Fatal(err)
	}
	exec := func(sql string, args ...any) {
		if _, err := db.Exec(t.Context(), sql, args...); err != nil {
			t.Fatal(err)
		}
	}
	exec(`update stores set password_enabled=true,password='password' where singleton`)
	exec(`insert into commerce.media_files(name,url,filename,mime_type,storage_key,size_bytes,sha256) values ('sample',$1,'sample.png','image/png',$2,6,$3)`, "/media/"+name, "media/"+name, digest[:])
	fixture := nativefixture.Store{T: t, DB: db, ID: store}
	product := fixture.Variable("Mug", "mug", "Color", "Red", "Blue")
	variant := fixture.Variant(product, "Red", "8.00", "publish")
	fixture.Variant(product, "Blue", "9.00", "publish")
	cover := fixture.ID64(`INSERT INTO commerce.media_files(url,mime_type) VALUES($1,'image/png') RETURNING id`, "https://locked.test/media/"+name)
	exec(`INSERT INTO commerce.product_media VALUES($1,$2,1)`, product, cover)
	exec(`UPDATE commerce.product_variants SET image_id=$2 WHERE id=$1`, variant, cover)
	hash := sha256.Sum256([]byte("valid"))
	exec(`insert into preview_sessions(theme_id,token_hash,kind,expires_at) values($1,$2,'editor',now()+interval '1 hour')`, theme, hash[:])
	sc := &svc.ServiceContext{Config: svc.Config{Environment: "development", Secure: true, AssetsDir: dir, AssetsBaseURL: "https://assets.test/assets", ShopOrigin: "https://locked.test", AdminOrigin: "https://admin.test"}, Logger: slog.Default(), DB: db, Now: time.Now, SealingKey: key}
	router := withTestWorker(t, NewRouter(sc, NewModules(sc)))
	check := func(token string, status int) {
		r := httptest.NewRequest("GET", "https://locked.test/media/"+name, nil)
		if token != "" {
			r.Host = host + ":9443"
			r = r.WithContext(platformhttp.WithFixedPreview(r.Context(), token))
		}
		w := httptest.NewRecorder()
		router.ServeHTTP(w, r)
		if w.Code != status || !strings.Contains(w.Header().Get("Cache-Control"), "no-store") || (w.Body.String() == "sample") != (status == 200) {
			t.Fatalf("expected %d, received %d %v", status, w.Code, w.Header())
		}
	}
	check("", 401)
	check("bad", 410)
	check("valid", 200)
	ret := httptest.NewRequest("GET", "https://locked.test:9443/checkout?merqa_stripe_return=1", nil)
	redirected := httptest.NewRecorder()
	router.ServeHTTP(redirected, ret.WithContext(platformhttp.WithFixedPreview(ret.Context(), "valid")))
	if redirected.Code != 303 || redirected.Header().Get("Location") != "/__preview/valid/checkout" {
		t.Errorf("unscoped preview redirect %d %q", redirected.Code, redirected.Header().Get("Location"))
	}
	productRequest := httptest.NewRequest("GET", "https://locked.test:9443/products/mug", nil)
	productResponse := httptest.NewRecorder()
	router.ServeHTTP(productResponse, productRequest.WithContext(platformhttp.WithFixedPreview(productRequest.Context(), "valid")))
	if productResponse.Code != 200 || !strings.Contains(productResponse.Body.String(), "https://locked.test:9443/__preview/valid/media/"+name) || strings.Contains(productResponse.Body.String(), "https://locked.test/media/"+name) {
		t.Fatalf("variant media was not scoped, status %d", productResponse.Code)
	}
	// The browser refuses autofocus in the editor's cross-origin frame and reports it as an error.
	if body := productResponse.Body.String(); !strings.Contains(body, "data-search-input") || strings.Contains(body, " autofocus") {
		t.Error("preview markup takes focus on load")
	}
	// Collection and article images and images in rich text are native media too.
	exec(`INSERT INTO commerce.collections(title,slug,mode,storefront_visible,image_id,description) VALUES ('Summer','summer','manual',true,(SELECT id FROM commerce.media_files WHERE url=$1::text),'<p><img src="' || $1 || '?rich=1"></p>')`, "/media/"+name)
	exec(`INSERT INTO commerce.content_entries(kind,title,slug,status,body_html) VALUES ('page','Care','care','publish','<p><img src="' || $1 || '?rich=1"></p>')`, "/media/"+name)
	for path, scoped := range map[string][]string{"/collections/summer": {"", "?rich=1"}, "/pages/care": {"?rich=1"}} {
		r := httptest.NewRequest("GET", "https://locked.test:9443"+path, nil)
		w := httptest.NewRecorder()
		router.ServeHTTP(w, r.WithContext(platformhttp.WithFixedPreview(r.Context(), "valid")))
		if strings.Contains(w.Body.String(), `property="og:image"`) || strings.Contains(w.Body.String(), `rel="canonical"`) {
			t.Errorf("%s advertised preview URLs", path)
		}
		for _, suffix := range scoped {
			if !strings.Contains(w.Body.String(), `src="https://locked.test:9443/__preview/valid/media/`+name+suffix+`"`) {
				t.Errorf("%s status=%d left media %q unscoped", path, w.Code, suffix)
			}
		}
		if strings.Contains(w.Body.String(), `src="/media/`) {
			t.Errorf("%s kept an unscoped image", path)
		}
	}

	for _, path := range []string{"/", "/account", "/checkout", "/?__merqa_seq=1", "/__merqa/section?section=main&path=/&seq=1"} {
		r := httptest.NewRequest("GET", "https://locked.test:9443"+path, nil)
		w := httptest.NewRecorder()
		router.ServeHTTP(w, r.WithContext(platformhttp.WithFixedPreview(r.Context(), "valid")))
		if strings.Contains(path, "seq") {
			if w.Code != 409 {
				t.Errorf("%s sequence got %d", path, w.Code)
			}
			continue
		}
		if w.Code != 200 || !strings.Contains(w.Body.String(), "/__preview/valid/") || !strings.Contains(w.Body.String(), "/__merqa/preview.js") || !strings.Contains(strings.Join(w.Header().Values("Content-Security-Policy"), " "), "worker-src 'none'") || w.Header().Get("Referrer-Policy") != "no-referrer" {
			t.Errorf("%s status=%d scoped=%v bridge=%v", path, w.Code, strings.Contains(w.Body.String(), "/__preview/valid/"), strings.Contains(w.Body.String(), "/__merqa/preview.js"))
		}
	}
	exec("delete from preview_sessions")
	check("valid", 410)
}
