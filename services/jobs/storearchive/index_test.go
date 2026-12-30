package storearchive

import (
	"archive/zip"
	"bytes"
	"crypto/sha256"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"tabcommerce.io/platform/exportzip"
	"tabcommerce.io/platform/pgtest"
	"tabcommerce.io/platform/sealedbox"
)

// Reproduce an inventory larger than the legacy manifest with real 1 KiB
// objects. Reuse one backing inode so the test only needs one media directory.
func TestIndexedStoreArchiveLargeLibrary(t *testing.T) {
	ctx := t.Context()
	src, dst := pgtest.PristinePool(t), pgtest.PristinePool(t)
	id := pgtest.Store(t, src)
	key, err := sealedbox.GenerateKey()
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("SEALING_KEY", key.Encode())
	t.Setenv("PAYMENTS_SEALING_KEY", "")
	t.Setenv("MEDIA_R2_PUBLIC_BUCKET", "")
	root := t.TempDir()
	t.Setenv("ASSETS_DIR", root)
	payload := bytes.Repeat([]byte("x"), 1024)
	digest := sha256.Sum256(payload)
	prefix := fmt.Sprintf("media/%s/%x/", id, digest)
	if _, err = src.Exec(ctx, `INSERT INTO commerce.media_files(filename,mime_type,storage_key,size_bytes,sha256)
		SELECT filename,'image/jpeg',$1::text||filename,1024,$2
		FROM (SELECT 'small-photo-'||i::text||'.jpg' AS filename FROM generate_series(1,20000) i) files`, prefix, digest[:]); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	legacy := filepath.Join(dir, "v2.zip")
	if err = Export(ctx, src, id.String(), legacy, "legacy", "", []byte(key.Encode())); err == nil || err.Error() != "exit manifest too large" {
		t.Fatalf("legacy inventory: %v", err)
	}
	if _, err = os.Stat(legacy); !os.IsNotExist(err) {
		t.Fatalf("published partial export: %v", err)
	}
	mediaDir := filepath.Join(root, prefix)
	if err = os.MkdirAll(mediaDir, 0700); err != nil {
		t.Fatal(err)
	}
	seed := filepath.Join(root, "seed")
	if err = os.WriteFile(seed, payload, 0600); err != nil {
		t.Fatal(err)
	}
	for i := 1; i <= 20000; i++ {
		if err = os.Link(seed, filepath.Join(mediaDir, fmt.Sprintf("small-photo-%d.jpg", i))); err != nil {
			t.Fatal(err)
		}
	}
	check, err := CheckUpgradeExport(ctx, src, id.String(), "", []byte(key.Encode()))
	if err != nil || check.Version != exportzip.IndexedVersion || check.Bytes == 0 {
		t.Fatalf("automatic upgrade preflight: %+v %v", check, err)
	}
	path := filepath.Join(dir, "store.zip")
	if err = ExportVersion(ctx, src, id.String(), path, "indexed", "", []byte(key.Encode()), exportzip.IndexedVersion); err != nil {
		t.Fatal(err)
	}
	if err = os.RemoveAll(mediaDir); err != nil {
		t.Fatal(err)
	}
	z, err := zip.OpenReader(path)
	if err != nil {
		t.Fatal(err)
	}
	defer z.Close()
	var pages int
	for _, item := range z.File {
		if item.Name == "bundle.json" || item.Name == "manifest.json" {
			if item.UncompressedSize64 > 256<<10 {
				t.Fatalf("expanded root: %s (%d bytes)", item.Name, item.UncompressedSize64)
			}
		}
		if item.Name == exportzip.PageName(pages) {
			pages++
		}
	}
	if pages < 80 {
		t.Fatalf("only %d index pages", pages)
	}
	t.Setenv("ASSETS_DIR", t.TempDir())
	if err = Restore(ctx, dst, id.String(), path, key, key, nil, nil, false); err != nil {
		t.Fatal(err)
	}
	report, err := Summary(ctx, dst)
	if err != nil || report.MediaFiles != 20000 || !report.Quarantined {
		t.Fatalf("restored inventory: %+v, %v", report, err)
	}
	if err = Open(ctx, dst, id.String(), false); err != nil {
		t.Fatal(err)
	}
	again := filepath.Join(dir, "copy.zip")
	if err = ExportVersion(ctx, dst, id.String(), again, "second", "", []byte(key.Encode()), exportzip.IndexedVersion); err != nil {
		t.Fatal(err)
	}
	check, err = VerifyFile(again, id.String(), []byte(key.Encode()), exportzip.IndexedVersion)
	if err != nil || check.Job != "second" || check.Schema != exportzip.MaxSchema || check.Digest == report.ManifestSHA256 {
		t.Fatalf("second backup: %+v %v", check, err)
	}
	for _, i := range []int{1, 256, 20000} {
		got, err := os.ReadFile(filepath.Join(os.Getenv("ASSETS_DIR"), prefix, fmt.Sprintf("small-photo-%d.jpg", i)))
		if err != nil || !bytes.Equal(got, payload) {
			t.Fatalf("library entry %d: %v", i, err)
		}
	}
}
