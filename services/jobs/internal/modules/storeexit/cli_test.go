package storeexit_test

import (
	"archive/zip"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"tabcommerce.io/platform/exportzip"
	"tabcommerce.io/platform/pgtest"
	"tabcommerce.io/platform/schemaversion"
	"tabcommerce.io/platform/sealedbox"
)

func TestStdoutCarriesOnlyZipAndManifestIsComplete(t *testing.T) {
	binary := filepath.Join(t.TempDir(), "merqa-server")
	if out, err := exec.CommandContext(t.Context(), "go", "build", "-trimpath", "-o", binary, "../../../../server/cmd/merqa-server").CombinedOutput(); err != nil {
		t.Fatalf("build CLI: %v\n%s", err, out)
	}
	db := pgtest.PristinePool(t)
	id := pgtest.Store(t, db)
	key, err := sealedbox.GenerateKey()
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("POSTGRES_DSN", db.Config().ConnString())
	t.Setenv("MERQA_STORE_ID", id.String())
	t.Setenv("SEALING_KEY", key.Encode())
	t.Setenv("PAYMENTS_SEALING_KEY", "")
	t.Setenv("ENGINE_IMAGE", "merqa:test")
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	t.Setenv("HOME", t.TempDir())
	export := func() []byte {
		out, err := exec.CommandContext(t.Context(), binary, "store", "export", "--stdout", "--job", "cli-case", "--slug", "sample").Output()
		if err != nil {
			t.Fatal(err)
		}
		return out
	}
	out := export()
	if len(out) < 22 || !bytes.Equal(out[:4], []byte("PK\x03\x04")) || !bytes.Equal(out[len(out)-22:len(out)-18], []byte("PK\x05\x06")) {
		t.Fatal("stdout has bytes outside the ZIP")
	}
	if _, err := db.Exec(t.Context(), "INSERT INTO commerce.products(id,title,slug,status,product_kind) VALUES(88,'Tea','tea','active','simple')"); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(out, export()) {
		t.Fatal("a retried job changed")
	}
	z, err := zip.NewReader(bytes.NewReader(out), int64(len(out)))
	if err != nil {
		t.Fatal(err)
	}
	meta, _, err := exportzip.Verify(z, []byte(key.Encode()), nil)
	if err != nil || meta.Store != id.String() || meta.Image != "merqa:test" || meta.Shop != "sample" || meta.Job != "cli-case" {
		t.Fatalf("offline verification: %+v %v", meta, err)
	}
	header, err := z.Open("manifest.json")
	if err != nil {
		t.Fatal(err)
	}
	defer header.Close()
	var m struct {
		Format    string
		Version   int    `json:"format_version"`
		Store     string `json:"store_id"`
		Shop, Job string
		Engine    string    `json:"engine_version"`
		Image     string    `json:"engine_image"`
		Schema    int       `json:"schema_version"`
		At        time.Time `json:"snapshot_at"`
		Media     json.RawMessage
		Sealing   struct {
			Fields       []json.RawMessage
			Fingerprints map[string]string
		}
		SHA map[string]string `json:"sha256"`
	}
	if err = json.NewDecoder(header).Decode(&m); err != nil {
		t.Fatal(err)
	}
	if m.Format != "merqa/store-export" || m.Version != 2 || m.Store != id.String() || m.Shop != "sample" || m.Job != "cli-case" || m.Engine == "" || m.Image != "merqa:test" || m.Schema != schemaversion.Head || m.At.IsZero() || len(m.Media) == 0 || len(m.Sealing.Fields) == 0 || m.Sealing.Fingerprints["SEALING_KEY"] == "" || len(m.SHA) != len(z.File)-1 {
		t.Fatal("incomplete export manifest")
	}
	for _, f := range z.File {
		if f.Name == "manifest.json" {
			continue
		}
		r, err := f.Open()
		if err != nil {
			t.Fatal(err)
		}
		h := sha256.New()
		_, err = io.Copy(h, r)
		r.Close()
		if err != nil || m.SHA[f.Name] != hex.EncodeToString(h.Sum(nil)) {
			t.Fatalf("wrong digest for %s", f.Name)
		}
	}
}
