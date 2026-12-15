package client_test

import (
	"context"
	"encoding/json"
	"slices"
	"testing"

	"tabcommerce.io/themeproto"
	"tabcommerce.io/themeproto/client"
)

type countedVersion struct {
	themeproto.NoopReader
	themeproto.MemoStore
	lists, reads int
}

func (r *countedVersion) ListFiles(_ context.Context, prefix string) ([]string, error) {
	r.lists++
	if prefix == "templates" {
		return []string{"templates/index.json"}, nil
	}
	return nil, nil
}

func (r *countedVersion) GetThemeFile(context.Context, string) ([]byte, error) {
	r.reads++
	return []byte("{}"), nil
}

func TestSessionReusesFrozenThemeAcrossHeldAndFreshWorkers(t *testing.T) {
	r := new(countedVersion)
	ctx := client.WithExecutor(t.Context(), func(context.Context, string, func() ([]byte, error)) ([]byte, error) {
		t.Fatal("expected session")
		return nil, nil
	})
	var first string
	calls := 0
	ctx = client.WithSessionExecutor(client.WithWorkerReuse(ctx), func(_ context.Context, _ string, open func() (string, func(bool) ([]byte, error), error)) ([]byte, error) {
		key, build, err := open()
		if err != nil {
			return nil, err
		}
		if first == "" {
			first = key
		}
		if key == "" || key != first {
			t.Fatal("snapshot changed")
		}
		held := calls == 1
		raw, err := build(held)
		if err != nil {
			return nil, err
		}
		var req client.Request
		if err := json.Unmarshal(raw, &req); err != nil {
			t.Fatal(err)
		}
		if req.Snapshot != key || req.Held != held {
			t.Fatal("incorrect snapshot reference")
		}
		if !held {
			sent := themeproto.Snapshot{Files: req.Files, Paths: req.Paths, Assets: req.Assets, FileURLs: req.FileURLs}
			if sent.Key() != key {
				t.Fatal("digest does not name transmitted snapshot")
			}
		}
		if held {
			if len(req.Files)+len(req.Paths)+len(req.Assets)+len(req.FileURLs) != 0 {
				t.Fatal("held request included files")
			}
		} else if string(req.Files["templates/index.json"]) != "{}" || len(req.Paths) != 1 {
			t.Fatal("missing snapshot on fresh worker")
		}
		calls++
		return []byte("{}"), nil
	})
	for range 3 {
		if _, err := client.RenderPage(ctx, r, "index", nil); err != nil {
			t.Fatal(err)
		}
	}
	if calls != 3 || r.reads != 1 || r.lists != 9 {
		t.Fatalf("calls=%d reads=%d lists=%d", calls, r.reads, r.lists)
	}
}

func TestCachedPlanAndSchemaOwnAllNestedSlices(t *testing.T) {
	r := new(countedVersion)
	calls := 0
	ctx := client.WithExecutor(t.Context(), func(_ context.Context, _ string, build func() ([]byte, error)) ([]byte, error) {
		if _, err := build(); err != nil {
			return nil, err
		}
		calls++
		return []byte(`{"prepared":{"fonts":["font"],"plan":{"version":1,"selections":[{"path":[{"key":"title"}]}]}},"schemas":{"x":{"groups":["group"],"json":"e30=","static":[{"id":"block"}]}}}`), nil
	})
	for range 2 {
		p, err := client.Prepare(ctx, r, "index", nil)
		if err != nil {
			t.Fatal(err)
		}
		if p.Fonts[0] != "font" || p.Plan.Version != 1 || p.Plan.Selections[0].Path[0].Key != "title" {
			t.Fatal("shared plan or fonts")
		}
		p.Fonts[0] = ""
		p.Plan.Version = 0
		p.Plan.Selections[0].Path[0].Key = ""
		p.Plan.Selections[0].Path = nil
		schemas, err := client.Schemas(ctx, r)
		if err != nil {
			t.Fatal(err)
		}
		s := schemas["x"]
		if s.Groups[0] != "group" || string(s.JSON) != "{}" || s.Static[0].ID != "block" {
			t.Fatal("shared schema")
		}
		s.Groups[0] = ""
		s.JSON[0] = 0
		s.Static[0].ID = ""
	}
	if calls != 2 || r.reads != 1 {
		t.Fatalf("calls=%d reads=%d", calls, r.reads)
	}
}

func TestOneShotValidationKeepsExplicitPathsSeparate(t *testing.T) {
	r := new(countedVersion)
	var sent client.Request
	ctx := client.WithExecutor(t.Context(), func(_ context.Context, _ string, build func() ([]byte, error)) ([]byte, error) {
		raw, err := build()
		if err != nil {
			return nil, err
		}
		sent = client.Request{}
		return []byte("{}"), json.Unmarshal(raw, &sent)
	})
	for _, paths := range [][]string{nil, {}, {"templates/only.json"}, nil} {
		if _, err := client.Validate(ctx, r, paths); err != nil {
			t.Fatal(err)
		}
		if sent.Held || sent.Snapshot != "" {
			t.Fatal("one-shot worker received a session identifier")
		}
		want := paths
		if want == nil {
			want = []string{"templates/index.json"}
		}
		if !slices.Equal(sent.Paths, want) || len(sent.Files) != len(want) {
			t.Fatalf("validation paths %v, want %v", sent.Paths, want)
		}
	}
	if r.reads != 2 {
		t.Fatalf("expected one full snapshot and one explicit read, got %d", r.reads)
	}
}
