package storeexit

import (
	"bytes"
	"encoding/hex"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"tabcommerce.io/platform/pgtest"
	"tabcommerce.io/platform/sealedbox"
)

func TestPortableOwnerRestoreCLI(t *testing.T) {
	ctx := t.Context()
	f := newArchiveFixture(t)
	id := pgtest.Store(t, f.db)
	file, raw := f.media(id, partBytes+1)
	f.builder.Indexed = true
	f.exec(ownerRequest)
	f.build(nil)
	slot := f.slot(id)
	dir := t.TempDir()
	prefix := archivePrefix(id, slot.Generation)
	for _, k := range f.objects.keys(prefix) {
		if err := os.WriteFile(filepath.Join(dir, strings.TrimPrefix(k, prefix)), f.objects.bodies[k], 0600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Remove(file); err != nil {
		t.Fatal(err)
	}
	target := pgtest.PristinePool(t)
	key, err := sealedbox.GenerateKey()
	if err != nil {
		t.Fatal(err)
	}
	bin := filepath.Join(t.TempDir(), "merqa-server")
	if out, err := exec.CommandContext(ctx, "go", "build", "-trimpath", "-o", bin, "../../../../server/cmd/merqa-server").CombinedOutput(); err != nil {
		t.Fatalf("build: %v %s", err, out)
	}
	restore := func(receipt string) ([]byte, error) {
		cmd := exec.CommandContext(ctx, bin, "store", "restore-portable", "--in", dir, "--manifest-sha256", receipt)
		cmd.Dir = filepath.Dir(bin)
		cmd.Env = []string{"HOME=" + cmd.Dir, "MERQA_STORE_ID=" + id.String(), "POSTGRES_DSN=" + target.Config().ConnString(), "SEALING_KEY=" + key.Encode()}
		return cmd.CombinedOutput()
	}
	if _, err = restore(strings.Repeat("0", 64)); err == nil {
		t.Fatal("accepted wrong digest")
	}
	sum := hex.EncodeToString(slot.Manifest)
	last := libraryPartName(0, 1)
	if err = os.Remove(filepath.Join(dir, last)); err != nil {
		t.Fatal(err)
	}
	if _, err = restore(sum); err == nil {
		t.Fatal("accepted missing library part")
	}
	if err = os.WriteFile(filepath.Join(dir, last), f.objects.bodies[prefix+last], 0600); err != nil {
		t.Fatal(err)
	}
	out, err := restore(sum)
	if err != nil {
		t.Fatalf("portable restore: %v %s", err, out)
	}
	var report struct {
		Digest      string `json:"manifest_sha256"`
		Quarantined bool   `json:"quarantined"`
	}
	if err = json.Unmarshal(out, &report); err != nil || !report.Quarantined || report.Digest != sum {
		t.Fatalf("receipt: %s %v", out, err)
	}
	if replay, err := restore(sum); err != nil || !bytes.Equal(out, replay) {
		t.Fatalf("restore replay: %s %v", replay, err)
	}
	var objects string
	if err = target.QueryRow(ctx, "SELECT report->>'objects' FROM public.store_restore_state WHERE quarantined").Scan(&objects); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(filepath.Join(objects, "library", "0"))
	if err != nil || digest(b) != digest(raw) {
		t.Fatalf("reassembled library: %v", err)
	}
}
