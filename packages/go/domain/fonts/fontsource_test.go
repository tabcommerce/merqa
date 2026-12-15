package fonts

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
)

func fontsourceServer(t *testing.T, license string, files map[string][]byte) (*httptest.Server, *int) {
	t.Helper()
	downloads := 0
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/v1/fonts/inter":
			file := func(name string) string {
				return fmt.Sprintf(`{"url":{"woff2":"%s/files/%s.woff2","woff":"x"}}`, srv.URL, name)
			}
			fmt.Fprintf(w, `{"id":"inter","family":"Inter","category":"sans-serif","license":%q,"npmVersion":"5.3.0",
				"weights":[400,700],"styles":["normal","italic"],
				"unicodeRange":{"latin":"U+0000-00FF","latin-ext":"U+0100-02BA","cyrillic":"U+0400-045F"},
				"variants":{
					"400":{"normal":{"latin":%s,"latin-ext":%s,"cyrillic":%s},"italic":{"latin":%s}},
					"700":{"normal":{"latin":%s}},
					"wght":{"normal":{"latin":%s}}}}`,
				license, file("400-latin"), file("400-ext"), file("400-cyr"), file("i400-latin"), file("700-latin"), file("vf"))
		case strings.HasPrefix(r.URL.Path, "/files/"):
			downloads++
			body, ok := files[strings.TrimSuffix(strings.TrimPrefix(r.URL.Path, "/files/"), ".woff2")]
			if !ok {
				http.NotFound(w, r)
				return
			}
			_, _ = w.Write(body)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	return srv, &downloads
}

func TestFontsourceImport(t *testing.T) {
	good := map[string][]byte{"400-latin": fakeFont("wOF2", 500), "400-ext": fakeFont("wOF2", 520), "i400-latin": fakeFont("wOF2", 540), "700-latin": fakeFont("wOF2", 560)}
	srv, downloads := fontsourceServer(t, "OFL-1.1", good)
	host, _ := url.Parse(srv.URL)
	client := Fontsource{HTTP: srv.Client(), API: srv.URL + "/v1/fonts", FileHosts: []string{host.Host}}

	family, err := client.Fetch(context.Background(), "inter")
	if err != nil {
		t.Fatal(err)
	}
	if family.Handle != "inter" || family.Name != "Inter" || family.Category != "sans_serif" || family.Fallback != "sans-serif" || family.License != "OFL-1.1" || family.Source != "fontsource:inter@5.3.0" {
		t.Fatalf("family = %+v", family)
	}
	// latin and latin-ext only; no cyrillic, no variable-axis file.
	var got []string
	for _, f := range family.Faces {
		got = append(got, fmt.Sprintf("%s %d %s %s", f.Style, f.Weight, f.Subset, f.UnicodeRange))
		if f.Format != "woff2" || f.SHA256 != sha256.Sum256(f.Body) {
			t.Errorf("face %+v: format or hash", f.Subset)
		}
	}
	want := []string{"normal 400 latin U+0000-00FF", "normal 400 latin-ext U+0100-02BA", "italic 400 latin U+0000-00FF", "normal 700 latin U+0000-00FF"}
	if strings.Join(got, "|") != strings.Join(want, "|") || *downloads != 4 {
		t.Fatalf("faces = %v (downloads %d), want %v", got, *downloads, want)
	}
	if source, err := client.Source(context.Background(), "inter"); err != nil || source != family.Source {
		t.Fatalf("Source = %q, %v", source, err)
	}

	// A license the library does not accept: nothing is downloaded.
	srv2, downloads2 := fontsourceServer(t, "proprietary", good)
	host2, _ := url.Parse(srv2.URL)
	if _, err := (Fontsource{HTTP: srv2.Client(), API: srv2.URL + "/v1/fonts", FileHosts: []string{host2.Host}}).Fetch(context.Background(), "inter"); err == nil || !strings.Contains(err.Error(), "licensed") || *downloads2 != 0 {
		t.Fatalf("license: err %v, downloads %d", err, *downloads2)
	}

	// A file that is not a font fails the whole family.
	bad := map[string][]byte{"400-latin": []byte("<html>not a font</html>" + strings.Repeat(" ", 60)), "400-ext": good["400-ext"], "i400-latin": good["i400-latin"], "700-latin": good["700-latin"]}
	srv3, _ := fontsourceServer(t, "OFL-1.1", bad)
	host3, _ := url.Parse(srv3.URL)
	if _, err := (Fontsource{HTTP: srv3.Client(), API: srv3.URL + "/v1/fonts", FileHosts: []string{host3.Host}}).Fetch(context.Background(), "inter"); err == nil || !strings.Contains(err.Error(), "not a WOFF") {
		t.Fatalf("bad file: %v", err)
	}

	// Files only from the allowed hosts, ids only in Fontsource's shape.
	if _, err := (Fontsource{HTTP: srv.Client(), API: srv.URL + "/v1/fonts", FileHosts: []string{"cdn.example"}}).Fetch(context.Background(), "inter"); err == nil || !strings.Contains(err.Error(), "not allowed") {
		t.Fatalf("file host: %v", err)
	}
	if _, err := client.Fetch(context.Background(), "../etc"); err == nil {
		t.Fatal("bad id accepted")
	}
}

// metaServer serves one Fontsource family ("inter", one latin file) whose
// family name and latin unicode range are the given strings.
func metaServer(t *testing.T, family, latinRange string) (Fontsource, *int) {
	t.Helper()
	downloads := 0
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/fonts/inter":
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"id": "inter", "family": family, "category": "sans-serif", "license": "OFL-1.1", "npmVersion": "5.3.0",
				"unicodeRange": map[string]string{"latin": latinRange},
				"variants":     map[string]any{"400": map[string]any{"normal": map[string]any{"latin": map[string]any{"url": map[string]string{"woff2": srv.URL + "/files/400-latin.woff2"}}}}},
			})
		case "/files/400-latin.woff2":
			downloads++
			_, _ = w.Write(fakeFont("wOF2", 500))
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	host, _ := url.Parse(srv.URL)
	return Fontsource{HTTP: srv.Client(), API: srv.URL + "/v1/fonts", FileHosts: []string{host.Host}}, &downloads
}

func TestFontsourceRejectsUnsafeUnicodeRange(t *testing.T) {
	ctx := context.Background()
	client, _ := metaServer(t, "Inter", "U+0000-00FF, U+0131, U+0152-0153, U+02BB-02BC, U+4??")
	family, err := client.Fetch(ctx, "inter")
	if err != nil || len(family.Faces) != 1 || family.Faces[0].UnicodeRange != "U+0000-00FF, U+0131, U+0152-0153, U+02BB-02BC, U+4??" {
		t.Fatalf("valid range: %+v, %v", family.Faces, err)
	}
	for _, bad := range []string{
		"U+0000-00FF;} body{color:red",
		"U+0000-00FF</style><script>alert(1)</script>",
		"U+0000-00FF,",
		"0000-00FF",
		"U+0000-00FF\nfont-family: x",
		"U+" + strings.Repeat("0", 7),
		strings.Repeat("U+0041, ", 2000) + "U+0042",
	} {
		client, _ := metaServer(t, "Inter", bad)
		if _, err := client.Fetch(ctx, "inter"); err == nil || !strings.Contains(err.Error(), "unicode range") {
			t.Errorf("range %.40q: err = %v", bad, err)
		}
	}
	// A family name with markup or CSS syntax fails the import as well.
	for _, bad := range []string{`Inter</style><script>`, `Inter"; }`, "Inter\x00", `Inter\`, "Inter{x}"} {
		client, downloads := metaServer(t, bad, "U+0000-00FF")
		if _, err := client.Fetch(ctx, "inter"); err == nil || *downloads != 0 {
			t.Errorf("name %q: err = %v, downloads %d", bad, err, *downloads)
		}
	}
}

// A file URL on an allowed host that redirects elsewhere fails: the host is
// checked again for every redirect, and the other host is never fetched.
func TestFontsourceRefusesCrossHostRedirect(t *testing.T) {
	ctx := context.Background()
	elsewhere := 0
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		elsewhere++
		_, _ = w.Write(fakeFont("wOF2", 500))
	}))
	t.Cleanup(other.Close)

	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/fonts/inter":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"id": "inter", "family": "Inter", "category": "sans-serif", "license": "OFL-1.1", "npmVersion": "5.3.0",
				"unicodeRange": map[string]string{"latin": "U+0000-00FF"},
				"variants":     map[string]any{"400": map[string]any{"normal": map[string]any{"latin": map[string]any{"url": map[string]string{"woff2": srv.URL + "/files/400-latin.woff2"}}}}},
			})
		case "/files/400-latin.woff2":
			http.Redirect(w, r, other.URL+"/400-latin.woff2", http.StatusFound)
		case "/v1/fonts/moved":
			http.Redirect(w, r, other.URL+"/v1/fonts/moved", http.StatusFound)
		case "/files/same-host.woff2":
			_, _ = w.Write(fakeFont("wOF2", 500))
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	host, _ := url.Parse(srv.URL)
	client := Fontsource{HTTP: srv.Client(), API: srv.URL + "/v1/fonts", FileHosts: []string{host.Host}}

	if _, err := client.Fetch(ctx, "inter"); err == nil || !strings.Contains(err.Error(), "not allowed") {
		t.Fatalf("file redirect: err = %v", err)
	}
	if _, err := client.Source(ctx, "moved"); err == nil || !strings.Contains(err.Error(), "not allowed") {
		t.Fatalf("metadata redirect: err = %v", err)
	}
	if elsewhere != 0 {
		t.Fatalf("the redirect target was fetched %d times", elsewhere)
	}
	// The caller's client is not changed.
	if srv.Client().CheckRedirect != nil {
		t.Fatal("CheckRedirect set on the caller's client")
	}
}
