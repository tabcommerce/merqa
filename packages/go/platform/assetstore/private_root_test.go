package assetstore

import (
	"os"
	"path/filepath"
	"testing"
)

func TestFunctionArtifactsCannotSharePublicAssets(t *testing.T) {
	root := t.TempDir()
	public := filepath.Join(root, "public")
	if err := os.Mkdir(public, 0700); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(root, "linked")
	if err := os.Symlink(public, link); err != nil {
		t.Fatal(err)
	}
	for _, dir := range []string{public, filepath.Join(public, "functions"), root, filepath.Join(link, "new")} {
		if err := ValidatePrivateRoot(dir, public); err == nil {
			t.Errorf("unsafe directory accepted: %s", dir)
		}
	}
	for _, dir := range []string{"", filepath.Join(root, "private")} {
		if err := ValidatePrivateRoot(dir, public); err != nil {
			t.Errorf("safe directory refused: %v", err)
		}
	}
}
