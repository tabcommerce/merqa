package bootstrap

import (
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"tabcommerce.io/platform/pgtest"
	"tabcommerce.io/platform/sealedbox"
	"tabcommerce.io/storefront/internal/svc"
)

// sectionsRouter is the real origin router for a store on the Atelier
// starter that sells from its own tables, and redirects /old/.
func sectionsRouter(t *testing.T) (http.Handler, string) {
	t.Helper()
	db := pgtest.Pool(t)
	key, err := sealedbox.GenerateKey()
	if err != nil {
		t.Fatal(err)
	}
	host := uuid.NewString() + ".test"
	store, _ := seedStore(t, db, host, "Demo")
	seedManualRedirect(t, db, store, "/old/", "/renamed/")
	sc := &svc.ServiceContext{Config: svc.Config{Environment: "development", PreviewDomain: "preview.test", AdminOrigin: "https://admin.test"}, Logger: slog.New(slog.NewTextHandler(io.Discard, nil)), DB: db, Now: time.Now, SealingKey: key}
	modules := NewModules(sc)

	return withTestWorker(t, NewRouter(sc, modules)), host
}

func sectionGet(router http.Handler, method, target string) *httptest.ResponseRecorder {
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, httptest.NewRequest(method, target, nil))
	return rec
}

// section-rendering.md: requests are bounded and answer HTML or JSON.
func TestSectionRequestsAreBounded(t *testing.T) {
	router, host := sectionsRouter(t)
	base := "http://" + host + "/"
	for _, query := range []string{"section_id=hero&sections=header", "sections=a,b,c,d,e,f", "section_id=../x", "section_id=", "sections=hero,,header"} {
		if rec := sectionGet(router, http.MethodGet, base+"?"+query); rec.Code != http.StatusBadRequest {
			t.Errorf("%s: %d, want 400", query, rec.Code)
		}
	}
	page := sectionGet(router, http.MethodGet, base)
	single := sectionGet(router, http.MethodGet, base+"?section_id=hero")
	if single.Code != http.StatusOK || !strings.HasPrefix(single.Header().Get("Content-Type"), "text/html") || !strings.HasPrefix(single.Body.String(), `<`) || !strings.Contains(page.Body.String(), single.Body.String()) {
		t.Fatalf("section_id=hero: %d %q, not the page's fragment", single.Code, single.Header().Get("Content-Type"))
	}
	if strings.Contains(single.Body.String(), "<html") {
		t.Fatal("a section answer must not carry the layout")
	}
	if rec := sectionGet(router, http.MethodGet, base+"?section_id=nope"); rec.Code != http.StatusNotFound {
		t.Errorf("unknown section_id: %d, want 404", rec.Code)
	}
	list := sectionGet(router, http.MethodGet, base+"?sections=hero,header,nope")
	var got map[string]*string
	if list.Code != http.StatusOK || !strings.HasPrefix(list.Header().Get("Content-Type"), "application/json") || json.Unmarshal(list.Body.Bytes(), &got) != nil {
		t.Fatalf("sections: %d %q %s", list.Code, list.Header().Get("Content-Type"), list.Body.String())
	}
	if len(got) != 3 || got["nope"] != nil || got["hero"] == nil || got["header"] == nil || !strings.Contains(page.Body.String(), *got["header"]) {
		t.Errorf("sections JSON: %v", got)
	}
}

func TestSectionRequestsRefusePrivatePages(t *testing.T) {
	router, host := sectionsRouter(t)
	for _, path := range []string{"/account", "/cart", "/checkout/order-received/7/?key=k&"} {
		sep := "?"
		if strings.Contains(path, "?") {
			sep = ""
		}
		rec := sectionGet(router, http.MethodGet, "http://"+host+path+sep+"section_id=header")
		if rec.Code != http.StatusNotFound || strings.Contains(rec.Body.String(), "merqa-section") {
			t.Errorf("%s: %d, want a bare 404", path, rec.Code)
		}
	}
	// Other methods get exactly what the page gets.
	page := sectionGet(router, http.MethodPost, "http://"+host+"/")
	if rec := sectionGet(router, http.MethodPost, "http://"+host+"/?section_id=hero"); rec.Code != page.Code || strings.Contains(rec.Body.String(), "merqa-section") {
		t.Errorf("POST with section_id: %d, page POST %d", rec.Code, page.Code)
	}
}

func TestSectionRequestsFollowPageRedirects(t *testing.T) {
	router, host := sectionsRouter(t)
	rec := sectionGet(router, http.MethodGet, "http://"+host+"/old/?section_id=hero")
	if rec.Code != http.StatusMovedPermanently || rec.Header().Get("Location") != "/renamed/?section_id=hero" {
		t.Fatalf("redirect: %d %q", rec.Code, rec.Header().Get("Location"))
	}
}

func TestSectionResponsesUsePageCacheRules(t *testing.T) {
	router, host := sectionsRouter(t)
	for _, query := range []string{"section_id=hero", "sections=hero,header"} {
		rec := sectionGet(router, http.MethodGet, "http://"+host+"/?"+query)
		if rec.Code != http.StatusOK {
			t.Fatalf("%s: %d", query, rec.Code)
		}
		if got := rec.Header().Get("Cache-Control"); got != sectionGet(router, http.MethodGet, "http://"+host+"/").Header().Get("Cache-Control") {
			t.Errorf("%s: Cache-Control %q", query, got)
		}
		if rec.Header().Get("Cache-Tag") == "" || rec.Header().Get("X-Robots-Tag") != "noindex" || rec.Header().Get("X-Theme-Version") == "" {
			t.Errorf("%s: headers %v", query, rec.Header())
		}
	}
}
