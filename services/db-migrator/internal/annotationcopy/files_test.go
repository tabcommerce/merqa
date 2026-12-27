package annotationcopy

import (
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

func TestRecognizeAnnotationLedger(t *testing.T) {
	const dir = "../../../../db/migrations"
	raw, err := os.ReadFile(dir + ".sum")
	if err != nil {
		t.Fatal(err)
	}
	var original strings.Builder
	for _, line := range strings.Split(strings.TrimSpace(string(raw)), "\n") {
		hash, name, _ := strings.Cut(line, "  ")
		version, err := strconv.Atoi(name[:6])
		if err != nil {
			t.Fatal(err)
		}
		if version == 60 || version > 72 {
			continue
		}
		if version > 60 {
			version--
		}
		fmt.Fprintf(&original, "%s  %06d%s\n", hash, version, name[6:])
	}
	sum := filepath.Join(t.TempDir(), "source.sum")
	if err := os.WriteFile(sum, []byte(original.String()), 0600); err != nil {
		t.Fatal(err)
	}
	sql, err := verifiedMedia(dir, sum)
	if err != nil || len(sql) == 0 {
		t.Fatalf("known order history: %v", err)
	}
	if _, err := verifiedMedia(dir, dir+".sum"); err == nil {
		t.Fatal("accepted the mainline history")
	}
	if _, err := verifiedMedia(t.TempDir(), sum); err == nil {
		t.Fatal("accepted missing migrations")
	}
	forged := t.TempDir()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		if !strings.HasSuffix(entry.Name(), ".sql") {
			continue
		}
		path := filepath.Join(forged, entry.Name())
		source, err := filepath.Abs(filepath.Join(dir, entry.Name()))
		if err != nil {
			t.Fatal(err)
		}
		if entry.Name() == "000060_shared_media.up.sql" {
			err = os.WriteFile(path, []byte("SELECT 1;"), 0600)
		} else {
			err = os.Symlink(source, path)
		}
		if err != nil {
			t.Fatal(err)
		}
	}
	if _, err := verifiedMedia(forged, sum); err == nil {
		t.Fatal("accepted a substituted shared media migration")
	}
}
