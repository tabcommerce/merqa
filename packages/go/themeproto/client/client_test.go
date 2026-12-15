package client_test

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"testing"

	"tabcommerce.io/themeproto"
	"tabcommerce.io/themeproto/client"
	"tabcommerce.io/themeproto/rendertest"
	"tabcommerce.io/themeproto/values"
)

// Digests of JSON marshalled directly from Validate, CollectRefs, CollectDataPlan,
// CollectFontHandles, TranslatableContent, schema extraction and the three local
// Renderer methods, in that order. Keep the public tests independent of Liquid.
func TestEveryOperationMatchesTheRecordedResult(t *testing.T) {
	pool := rendertest.New(t)
	ctx := client.WithExecutor(t.Context(), pool.Run)
	file, err := os.ReadFile("testdata/recorded.sha256")
	if err != nil {
		t.Fatal(err)
	}
	want := strings.Fields(string(file))
	for i, tc := range []struct{ root, id string }{{"../../starter/theme", "hero"}, {"testdata/nested-blocks", "stack"}} {
		t.Run(tc.id, func(t *testing.T) {
			r := themeproto.FSReader{Root: tc.root}
			n := i * 9
			check := func(v any, err error) {
				t.Helper()
				if err != nil {
					t.Fatal(err)
				}
				data, err := json.Marshal(v)
				if err != nil {
					t.Fatal(err)
				}
				if got := fmt.Sprintf("%x", sha256.Sum256(data)); got != want[n] {
					t.Errorf("record %d: got %s %.120s, want %s", n, got, data, want[n])
				}
				n++
			}
			check(client.Validate(ctx, r, nil))
			p, err := client.Prepare(ctx, r, "index", nil)
			check(p.Refs, err)
			check(p.Plan, nil)
			check(p.Fonts, nil)
			check(client.Translatable(ctx, r))
			check(client.Schemas(ctx, r))
			check(client.RenderPage(ctx, r, "index", nil))
			check(client.RenderSection(ctx, r, "index", tc.id, nil))
			check(client.RenderSections(ctx, r, "index", []string{tc.id}, nil))
		})
	}
	for _, check := range []bool{false, true} {
		results, err := client.Email(ctx, []client.EmailTemplate{{Subject: "Hi {{name}}", HTML: "<p>{{name}}</p>"}, {Subject: "Bad", HTML: "{% include 'x' %}"}}, values.Bindings{"name": "Ada"}, check)
		if err != nil || len(results) != 2 || results[0].Error != "" || results[1].Error == "" || (!check && (results[0].Subject != "Hi Ada" || results[0].HTML != "<p>Ada</p>")) || check && results[0].HTML != "" {
			t.Fatalf("email: %+v %v", results, err)
		}
	}
}
func TestUnknownAndOversizedRequestsAreRefused(t *testing.T) {
	pool := rendertest.New(t)
	for _, raw := range []string{`{"protocol":5,"operation":"unknown"}`, `{"protocol":5,"operation":"validate","unexpected":true}`, `{"protocol":5,"operation":"validate","paths":[` + strings.Repeat(`"x",`, themeproto.MaxFiles) + `"x"]}`} {
		if _, err := pool.Run(t.Context(), "local", func() ([]byte, error) { return []byte(raw), nil }); err == nil {
			t.Fatal("invalid request accepted")
		}
	}
	if _, err := client.Prepare(t.Context(), themeproto.NoopReader{}, "index", nil); err == nil {
		t.Fatal("missing executor accepted")
	}
	for _, raw := range []string{`{"unexpected":true}`, strings.Repeat("x", themeproto.MaxResultBytes+1)} {
		ctx := client.WithExecutor(t.Context(), func(context.Context, string, func() ([]byte, error)) ([]byte, error) { return []byte(raw), nil })
		if _, err := client.Validate(ctx, themeproto.NoopReader{}, nil); err == nil {
			t.Fatal("invalid response accepted")
		}
	}
}

func TestImmutableResultsAreScopedAndCopied(t *testing.T) {
	type version struct {
		themeproto.Reader
		themeproto.MemoStore
	}
	pool := rendertest.New(t)
	calls := 0
	ctx := client.WithExecutor(t.Context(), func(ctx context.Context, s string, build func() ([]byte, error)) ([]byte, error) {
		calls++
		return pool.Run(ctx, s, build)
	})
	base := themeproto.FSReader{Root: "testdata/nested-blocks"}
	r := &version{Reader: base}
	for i := 0; i < 2; i++ {
		p, err := client.Prepare(ctx, r, "index", nil)
		if err != nil || len(p.Refs) != 2 || p.Refs[0].ID != "1" {
			t.Fatalf("prepare: %+v %v", p, err)
		}
		p.Refs[0].ID = "mutation"
		files, err := client.Schemas(ctx, r)
		if err != nil || len(files["sections/stack.liquid"].Static) == 0 {
			t.Fatalf("schemas: %v", err)
		}
		delete(files, "sections/stack.liquid")
	}
	if calls != 2 {
		t.Fatalf("wanted two calls, got %d", calls)
	}
	for _, chain := range [][]string{{"ca", "us"}, {"us", "ca"}} {
		if _, err := client.Prepare(ctx, r, "index", chain); err != nil {
			t.Fatal(err)
		}
	}
	other := &version{Reader: base}
	if _, err := client.Prepare(ctx, other, "index", nil); err != nil {
		t.Fatal(err)
	}
	overlay := themeproto.OverlayReader{Base: r, Files: map[string][]byte{"templates/index.json": []byte(`{"sections":{},"order":[]}`)}}
	p, err := client.Prepare(ctx, overlay, "index", nil)
	if err != nil || len(p.Refs) != 0 || calls != 6 {
		t.Fatalf("overlay: %+v calls %d %v", p, calls, err)
	}
}
