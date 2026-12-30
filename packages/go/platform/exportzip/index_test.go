package exportzip

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"testing"
)

// A v3 index commits to the first page. Each page authenticates its successor.
func TestVerifyPagedArchive(t *testing.T) {
	const id = "00000000-0000-4000-8000-000000000123"
	key := []byte("fixture")
	files := map[string][]byte{"a.part-000001": {1}, "b.part-000001": {2}}
	metadata := Metadata{Format: "merqa/store-export", Version: 3, Job: "daily", Store: id, Engine: "fixture", Schema: MaxSchema, Snapshot: "2026-12-30T06:00:00Z"}
	marshal := func(v any) []byte {
		b, err := json.Marshal(v)
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	members := func(name string) []map[string]any {
		return []map[string]any{{"name": name, "bytes": 1, "sha256": digest(files[name+".part-000001"]), "parts": nil}}
	}
	parts := []Part{}
	for _, name := range []string{"a.part-000001", "b.part-000001"} {
		parts = append(parts, Part{name, 1, digest(files[name])})
	}
	media := make([]MediaFile, 20000)
	for i := range media {
		data := make([]byte, 1024)
		copy(data, fmt.Sprintf("%06d", i))
		sum := digest(data)
		media[i] = MediaFile{Key: "media/" + id + "/" + sum + "/example-long-name.jpg", Size: 1024, SHA256: sum, MIME: "image/jpeg"}
		files[media[i].Key] = data
	}
	if len(marshal(media)) < 4<<20 {
		t.Fatal("fixture fits the legacy root")
	}
	const perPage = 256
	pages := (len(media)+perPage-1)/perPage + 1
	next := ""
	for n := pages - 1; n >= 0; n-- {
		var body []byte
		if n == 0 {
			body = marshal(struct {
				Page  int    `json:"page"`
				Next  string `json:"next_sha256"`
				Parts []Part `json:"parts"`
			}{n, next, parts})
		} else {
			start := (n - 1) * perPage
			body = marshal(struct {
				Page  int         `json:"page"`
				Next  string      `json:"next_sha256"`
				Media []MediaFile `json:"media"`
			}{n, next, media[start:min(start+perPage, len(media))]})
		}
		files[fmt.Sprintf("index-%06d.json", n)] = body
		next = digest(body)
	}
	raw := marshal(struct {
		Metadata
		PartBytes int              `json:"part_bytes"`
		Index     map[string]any   `json:"index"`
		Members   []map[string]any `json:"members"`
		Instance  []map[string]any `json:"instance"`
	}{metadata, 8 << 20, map[string]any{"sha256": next, "pages": pages, "parts": 2, "media": len(media)}, members("a"), members("b")})
	head, mac, err := Header(raw, key)
	if err != nil || len(head) > 1024 {
		t.Fatalf("bounded v3 header: %d bytes, %v", len(head), err)
	}
	files["manifest.json"], files["manifest.mac"], files["bundle.json"] = head, mac, raw
	verify := func() error {
		z := fixtureZIP(t, files)
		meta, _, err := Verify(z, key, nil)
		if err == nil && meta != metadata {
			t.Fatalf("metadata changed: %+v", meta)
		}
		return err
	}
	if err = verify(); err != nil {
		t.Fatal(err)
	}
	files["index-000001.json"] = files["index-000002.json"]
	if err = verify(); !errors.Is(err, ErrCorrupt) {
		t.Fatalf("page substitution accepted: %v", err)
	}
}

func fixtureZIP(t *testing.T, files map[string][]byte, extra ...string) *zip.Reader {
	t.Helper()
	var b bytes.Buffer
	w := zip.NewWriter(&b)
	add := func(name string, data []byte) {
		entry, err := w.CreateHeader(&zip.FileHeader{Name: name, Method: zip.Store})
		if err != nil {
			t.Fatal(err)
		}
		if _, err = entry.Write(data); err != nil {
			t.Fatal(err)
		}
	}
	for name, data := range files {
		add(name, data)
	}
	for _, name := range extra {
		add(name, files[name])
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	z, err := zip.NewReader(bytes.NewReader(b.Bytes()), int64(b.Len()))
	if err != nil {
		t.Fatal(err)
	}
	return z
}

func TestPageBoundariesAndClosure(t *testing.T) {
	for _, n := range []int{0, 1, 255, 256, 257, 512, 513} {
		t.Run(fmt.Sprint(n), func(t *testing.T) {
			media := make([]MediaFile, n)
			parts := make([]Part, 257)
			for i := range parts {
				parts[i].Name = fmt.Sprint(i)
			}
			pages := make(map[string][]byte)
			idx, err := WriteIndex([][]Part{parts[:255], parts[255:]}, media, func(name string, body []byte) error { pages[name] = body; return nil })
			if err != nil {
				t.Fatal(err)
			}
			want := 2 + (n+255)/256
			if idx.Pages != want || len(pages) != want {
				t.Fatalf("got %d pages, want %d", idx.Pages, want)
			}
			check := func() error {
				ordinal := 0
				return idx.Walk(func(name, _ string) ([]byte, error) { return pages[name], nil }, func(p Part) error {
					if p != parts[ordinal] {
						t.Fatalf("part %d out of order", ordinal)
					}
					ordinal++
					return nil
				}, func(_ int, _ MediaFile) error { return nil })
			}
			if err = check(); err != nil {
				t.Fatal(err)
			}
			idx.Pages++
			if !errors.Is(check(), ErrCorrupt) {
				t.Fatal("accepted wrong page count")
			}
			idx.Pages--
			delete(pages, PageName(1))
			if !errors.Is(check(), ErrCorrupt) {
				t.Fatal("accepted missing page")
			}
		})
	}
	if _, err := WriteIndex([][]Part{{{}}}, make([]MediaFile, maxItems), nil); !errors.Is(err, ErrCorrupt) {
		t.Fatal("accepted oversized inventory")
	}
}

func TestHistoricalArchiveVerification(t *testing.T) {
	for _, source := range []struct{ version, schema int }{{1, 59}, {2, 92}, {2, MaxSchema}} {
		t.Run(fmt.Sprintf("v%d-schema-%d", source.version, source.schema), func(t *testing.T) {
			key := []byte("historical sample")
			raw := []byte(fmt.Sprintf(`{"format":"merqa/store-export","format_version":%d,"schema_version":%d,"engine_version":"source","snapshot_at":"2026-01-01T00:00:00Z","store_id":"00000000-0000-4000-8000-000000000123","media":[],"members":[{"name":"a","parts":[{"name":"a.part-000001","bytes":1,"sha256":"%s"}]}],"instance":[{"name":"b","parts":[{"name":"b.part-000001","bytes":1,"sha256":"%s"}]}]}`, source.version, source.schema, digest([]byte("a")), digest([]byte("b"))))
			mac := signature(key, raw, source.version)
			_, head, err := describe(raw, mac, nil)
			if err != nil {
				t.Fatal(err)
			}
			files := map[string][]byte{"a.part-000001": []byte("a"), "b.part-000001": []byte("b"), "bundle.json": raw, "manifest.json": head, "manifest.mac": mac}
			var received []byte
			verify := func() error {
				z := fixtureZIP(t, files)
				_, _, err := Verify(z, key, func(_ string, _ int, body []byte) error { received = append(received, body...); return nil })
				return err
			}
			if err = verify(); err != nil || string(received) != "ab" {
				t.Fatalf("valid archive: %q %v", received, err)
			}
			for _, extra := range []string{"unused.json", "b.part-000001", "manifest.json"} {
				if _, _, err := Verify(fixtureZIP(t, files, extra), key, nil); !errors.Is(err, ErrCorrupt) {
					t.Fatalf("accepted extra entry %s", extra)
				}
			}
			received = nil
			files["a.part-000001"] = []byte("x")
			if err = verify(); !errors.Is(err, ErrCorrupt) || len(received) > 0 {
				t.Fatalf("corrupt part reached verified sink: %q %v", received, err)
			}
		})
	}
}

func TestExportRootLimits(t *testing.T) {
	key := []byte("test key")
	base := []byte(fmt.Sprintf(`{"format":"merqa/store-export","format_version":2,"schema_version":%d,"engine_version":"source","snapshot_at":"2026-01-01T00:00:00Z","store_id":"00000000-0000-4000-8000-000000000123","media":[],"members":[{"name":"a","parts":[{"name":"a.part-000001","bytes":1,"sha256":"%s"}]}],"instance":[{"name":"b","parts":[{"name":"b.part-000001","bytes":1,"sha256":"%s"}]}]}`, MaxSchema, digest([]byte("a")), digest([]byte("b"))))
	for _, n := range []int{4<<20 - 1, 4 << 20, 4<<20 + 1} {
		raw := append(bytes.Clone(base), bytes.Repeat([]byte{' '}, n-len(base))...)
		_, _, err := Header(raw, key)
		if (err == nil) != (n <= 4<<20) {
			t.Fatalf("%d byte bundle: %v", n, err)
		}
	}
}
