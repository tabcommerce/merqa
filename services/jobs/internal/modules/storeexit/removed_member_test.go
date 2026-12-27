package storeexit

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"tabcommerce.io/platform/pgtest"
	"tabcommerce.io/platform/schemaversion"
)

// An archive written before migration 26 still carries code-injection.json.
// Its schema version is no longer the server's, and its member set is no
// longer the one restore knows, so restore refuses it as an invalid bundle
// (exit 5) rather than skipping the member.
func TestRejectsArchiveWithRemovedCodeInjectionMember(t *testing.T) {
	f := newArchiveFixture(t)
	id := pgtest.Store(t, f.db)
	b, err := WriteBundle(t.Context(), f.db, id, t.TempDir(), f.builder.Reviews)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(b.Directory, "manifest.json")
	original, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	read := func(change func(*bundleManifest)) error {
		var m bundleManifest
		if err := json.Unmarshal(original, &m); err != nil {
			t.Fatal(err)
		}
		change(&m)
		raw, err := json.Marshal(m)
		if err != nil {
			t.Fatal(err)
		}
		if err = os.WriteFile(path, raw, 0600); err != nil {
			t.Fatal(err)
		}
		root, err := os.OpenRoot(b.Directory)
		if err != nil {
			t.Fatal(err)
		}
		defer root.Close()
		_, err = readManifest(root, id, digest(raw))
		return err
	}
	if err := read(func(m *bundleManifest) {
		for _, member := range m.Members {
			if member.Name == "code-injection.json" {
				t.Fatal("export still writes code-injection.json")
			}
		}
	}); err != nil {
		t.Fatalf("rewritten manifest without change: %v", err)
	}
	old := bundleMember{bundleFile: bundleFile{Name: "code-injection.json", SHA256: digest(nil)}}
	for name, change := range map[string]func(*bundleManifest){
		"previous format": func(m *bundleManifest) { m.FormatVersion = 1 },
		"previous schema": func(m *bundleManifest) { m.SchemaVersion = schemaversion.Head - 1 },
		"removed member": func(m *bundleManifest) {
			m.Members = append(m.Members, old)
			m.Digests[old.Name] = old.SHA256
		},
		"previous archive": func(m *bundleManifest) {
			m.SchemaVersion = schemaversion.Head - 1
			m.Members = append(m.Members, old)
			m.Digests[old.Name] = old.SHA256
		},
	} {
		if err := read(change); !errors.Is(err, ErrInvalidBundle) {
			t.Errorf("%s: %v", name, err)
		}
	}
}
