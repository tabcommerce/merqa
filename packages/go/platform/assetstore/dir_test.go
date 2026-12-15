package assetstore

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestPublicAssetsReadableBySeparateWebServer(t *testing.T) {
	for _, existing := range []bool{false, true} {
		name := "new asset"
		if existing {
			name = "existing private asset"
		}
		t.Run(name, func(t *testing.T) {
			dir := Dir{Root: t.TempDir()}
			body := []byte("body { color: black; }")
			sum := sha256.Sum256(body)
			path := filepath.Join(dir.Root, hex.EncodeToString(sum[:]))
			if existing {
				if err := os.WriteFile(path, body, 0600); err != nil {
					t.Fatal(err)
				}
			}
			if err := dir.Put(sum, body); err != nil {
				t.Fatal(err)
			}
			info, err := os.Stat(path)
			if err != nil {
				t.Fatal(err)
			}
			if info.Mode().Perm() != 0644 {
				t.Fatalf("public asset mode = %04o; separate Nginx user needs read access", info.Mode().Perm())
			}
			got, err := os.ReadFile(path)
			if err != nil || sha256.Sum256(got) != sum {
				t.Fatalf("asset content changed: %v", err)
			}
		})
	}
}

func TestPutRepairsCorruptExistingBody(t *testing.T) {
	d := Dir{Root: t.TempDir()}
	body := []byte("verified asset")
	sum := sha256.Sum256(body)
	if err := d.Put(sum, body); err != nil {
		t.Fatal(err)
	}
	p, err := d.Path(hex.EncodeToString(sum[:]))
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(p, []byte("corrupt"), 0644); err != nil {
		t.Fatal(err)
	}
	if err = d.Put(sum, body); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(p)
	if err != nil || string(got) != string(body) {
		t.Fatalf("corrupt hash path retained: %q %v", got, err)
	}
}

func TestPrivateBodiesAreReadableOnlyByTheService(t *testing.T) {
	root := filepath.Join(t.TempDir(), "functions")
	d := Dir{Root: root, Private: true}
	body := []byte("private artifact")
	sum := sha256.Sum256(body)
	for _, repair := range []bool{false, true} {
		if repair {
			if err := os.Chmod(root, 0755); err != nil {
				t.Fatal(err)
			}
		}
		if err := d.Put(sum, body); err != nil {
			t.Fatal(err)
		}
		p, err := d.Path(hex.EncodeToString(sum[:]))
		if err != nil {
			t.Fatal(err)
		}
		for path, mode := range map[string]os.FileMode{root: 0700, p: 0600} {
			info, err := os.Stat(path)
			if err != nil || info.Mode().Perm() != mode {
				t.Fatalf("mode for %s: %v %v", path, info, err)
			}
		}
	}
	if err := d.Delete("../outside"); err == nil {
		t.Fatal("accepted a path instead of a digest")
	}
	if err := d.Delete(hex.EncodeToString(sum[:])); err != nil {
		t.Fatal(err)
	}
	if err := d.Delete(hex.EncodeToString(sum[:])); err != nil {
		t.Fatal(err)
	}
	if _, err := d.Path(hex.EncodeToString(sum[:])); !os.IsNotExist(err) {
		t.Fatalf("artifact still present: %v", err)
	}
}

func TestPrivateUsageCountsOrphansAndCollectionKeepsTrackedBodies(t *testing.T) {
	d := Dir{Root: t.TempDir(), Private: true}
	now := time.Now().UTC()
	old := now.Add(-8 * 24 * time.Hour)
	knownBody, orphanBody, youngBody := []byte("known"), []byte("orphan"), []byte("young")
	known, orphan, young := sha256.Sum256(knownBody), sha256.Sum256(orphanBody), sha256.Sum256(youngBody)
	for _, v := range []struct {
		sum  [32]byte
		body []byte
	}{{known, knownBody}, {orphan, orphanBody}, {young, youngBody}} {
		if err := d.Put(v.sum, v.body); err != nil {
			t.Fatal(err)
		}
	}
	knownHex, orphanHex := hex.EncodeToString(known[:]), hex.EncodeToString(orphan[:])
	knownPath, _ := d.Path(knownHex)
	orphanPath, _ := d.Path(orphanHex)
	if err := os.Chtimes(knownPath, old, old); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(orphanPath, old, old); err != nil {
		t.Fatal(err)
	}
	tmp := filepath.Join(d.Root, ".put-interrupted")
	if err := os.WriteFile(tmp, []byte("unfinished"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(tmp, old, old); err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256([]byte("new"))
	size, err := d.ProjectedSize(hex.EncodeToString(sum[:]), 3)
	if err != nil || size != int64(len(knownBody)+len(orphanBody)+len(youngBody)+len("unfinished")+3) {
		t.Fatalf("untracked bytes excluded: %d %v", size, err)
	}
	if err := d.CollectUntracked([]string{knownHex}, now.Add(-7*24*time.Hour)); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(knownPath); err != nil {
		t.Fatal("tracked body collected", err)
	}
	if _, err := os.Stat(orphanPath); !os.IsNotExist(err) {
		t.Fatalf("orphan retained: %v", err)
	}
	if _, err := d.Path(hex.EncodeToString(young[:])); err != nil {
		t.Fatal("young orphan collected", err)
	}
	if _, err := os.Stat(tmp); !os.IsNotExist(err) {
		t.Fatalf("interrupted write retained: %v", err)
	}
}

func TestPrivateOrphanRechecksAgeAfterScan(t *testing.T) {
	d := Dir{Root: t.TempDir(), Private: true}
	path := filepath.Join(d.Root, ".put-stale")
	if err := os.WriteFile(path, []byte("old"), 0600); err != nil {
		t.Fatal(err)
	}
	cutoff := time.Now().Add(-time.Hour)
	if err := os.Chtimes(path, cutoff, cutoff); err != nil {
		t.Fatal(err)
	}
	names, err := d.OldPrivateEntries(cutoff.Add(time.Second))
	if err != nil || len(names) != 1 {
		t.Fatalf("names=%v err=%v", names, err)
	}
	if err := os.WriteFile(path, []byte("new"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := d.DeleteOldPrivateEntry(names[0], cutoff.Add(time.Second)); err != nil {
		t.Fatal(err)
	}
	if b, err := os.ReadFile(path); err != nil || string(b) != "new" {
		t.Fatalf("replaced entry=%q err=%v", b, err)
	}
}
