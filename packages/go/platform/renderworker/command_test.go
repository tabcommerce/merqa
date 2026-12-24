package renderworker

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func TestDevelopmentRendererOverrideAndInstalledSibling(t *testing.T) {
	dir := t.TempDir()
	exe := filepath.Join(dir, "merqa-server")
	override := filepath.Join(dir, "candidate")
	t.Setenv("MERQA_RENDER_BIN", override)
	got, err := resolveProgram(exe, "dev")
	if err != nil || got != override {
		t.Fatalf("development: %q %v", got, err)
	}
	t.Setenv("PATH", filepath.Dir(override))
	got, err = resolveProgram(exe, "release")
	name := "merqa-render"
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	if err != nil || got != filepath.Join(dir, name) {
		t.Fatalf("installed: %q %v", got, err)
	}
}

func TestSourceFreeDevelopmentUsesLockedRenderer(t *testing.T) {
	root := t.TempDir()
	t.Setenv("MERQA_RENDER_BIN", "")
	work := filepath.Join(root, "go.work")
	t.Setenv("GOWORK", work)
	if err := os.WriteFile(work, []byte("go 1.26.0\n"), 0600); err != nil {
		t.Fatal(err)
	}
	packaging := filepath.Join(root, "packaging")
	if err := os.Mkdir(packaging, 0700); err != nil {
		t.Fatal(err)
	}
	script := filepath.Join(packaging, "fetch-artifacts.mjs")
	code := `import fs from 'node:fs'
 const [key,dest]=process.argv.slice(2)
 fs.mkdirSync(dest)
 fs.writeFileSync(dest+'/merqa-render',key,{mode:0o700})`
	if err := os.WriteFile(script, []byte(code), 0600); err != nil {
		t.Fatal(err)
	}
	for _, suffix := range []string{"exe/server", "server.test"} {
		exe := filepath.Join(root, "go-build123", "b001", suffix)
		if err := os.MkdirAll(filepath.Dir(exe), 0700); err != nil {
			t.Fatal(err)
		}
		got, err := resolveProgram(exe, "dev")
		if err != nil {
			t.Fatal(err)
		}
		b, err := os.ReadFile(got)
		if err != nil || string(b) != "merqa-render-"+runtime.GOOS+"-"+runtime.GOARCH {
			t.Fatalf("fetch %q: %s %v", got, b, err)
		}
		if err := os.WriteFile(script, []byte("process.exit(1)"), 0600); err != nil {
			t.Fatal(err)
		}
		if _, err := resolveProgram(exe, "dev"); err == nil {
			t.Fatal("used stale renderer after lock verification failed")
		}
		if err := os.WriteFile(script, []byte(code), 0600); err != nil {
			t.Fatal(err)
		}
	}
}

func TestExtensionCapabilityIsOptIn(t *testing.T) {
	if description().AppExtensionsVersion != 0 || extensionDescription().AppExtensionsVersion != 2 {
		t.Fatal("only a renderer implementing app extensions can receive app source")
	}
}
