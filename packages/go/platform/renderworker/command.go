package renderworker

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"tabcommerce.io/themeproto"
)

// Release builds stamp the host and renderer independently.
var build = "dev"

var release = "dev"

const versionFlag = "--describe"

func description() themeproto.Description {
	return themeproto.Description{Release: release, Protocol: themeproto.WorkerProtocol, ThemeContract: themeproto.ContractVersion, BuildID: build}
}

var active atomic.Pointer[themeproto.Description]

// Runtime reports the sibling identified at startup. Before a pool is opened
// (e.g. protocol-only tests), use the local build's advertised capabilities.
func Runtime() themeproto.Description {
	if d := active.Load(); d != nil {
		return *d
	}
	return description()
}

// Command serves renderers without app extensions. Serve checks the numeric
// limits and installs them before reading any input.
func Command(handle func([]byte) ([]byte, error)) int {
	return command(handle, description())
}

func extensionDescription() themeproto.Description {
	d := description()
	d.AppExtensionsVersion = 2
	return d
}

// CommandWithAppExtensions opts in to per-request theme packages. The worker
// must isolate them from cached snapshots and report rendered package IDs
// for completed pages (app extension protocol 2).
func CommandWithAppExtensions(handle func([]byte) ([]byte, error)) int {
	return command(handle, extensionDescription())
}

func command(handle func([]byte) ([]byte, error), desc themeproto.Description) int {
	args := os.Args[1:]
	if len(args) == 1 && args[0] == versionFlag {
		if err := json.NewEncoder(os.Stdout).Encode(desc); err != nil {
			return 72
		}
		return 0
	}
	if !IsWorker(args) {
		return 72
	}
	args = args[1:]
	if len(args) > 0 && args[0] == sessionFlag {
		args = args[1:]
	}
	if len(args) != 2 || !strings.HasPrefix(args[0], cpuFlag) || !strings.HasPrefix(args[1], memoryFlag) {
		return 72
	}
	return Serve(handle)
}

func (p *Pool) handshake() error {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, p.config.Program, versionFlag)
	cmd.Env = p.env
	cmd.WaitDelay = 500 * time.Millisecond
	output := &limitedOutput{max: 4096, cancel: cancel}
	cmd.Stdout = output
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("merqa-render unavailable at %s (host protocol %d, renderer protocol unknown): %w", p.config.Program, themeproto.WorkerProtocol, err)
	}
	var d themeproto.Description
	dec := json.NewDecoder(&output.buffer)
	dec.DisallowUnknownFields()
	if dec.Decode(&d) != nil || dec.Decode(new(any)) != io.EOF || d.Protocol <= 0 || d.ThemeContract <= 0 || strings.TrimSpace(d.BuildID) == "" || strings.TrimSpace(d.Release) == "" {
		return fmt.Errorf("malformed merqa-render --describe at %s (host protocol %d, renderer protocol unknown)", p.config.Program, themeproto.WorkerProtocol)
	}
	if d.Protocol != themeproto.WorkerProtocol {
		return fmt.Errorf("merqa-render version mismatch at %s (host protocol %d, renderer protocol %d)", p.config.Program, themeproto.WorkerProtocol, d.Protocol)
	}
	slog.Info("merqa-render ready", "protocol", d.Protocol, "host_build", build, "renderer_build", d.BuildID)
	active.Store(&d)
	return nil
}

// Program resolves the renderer once, including for server tests that launch
// child processes with a restricted environment.
func Program() (string, error) { return program() }

var program = sync.OnceValues(func() (string, error) {
	exe, err := os.Executable()
	if err != nil {
		return "", err
	}
	return resolveProgram(exe, build)
})

func resolveProgram(exe, build string) (string, error) {
	name := "merqa-render"
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	dir := filepath.Dir(exe)
	sibling := filepath.Join(dir, name)
	if build != "dev" {
		return sibling, nil
	}
	if override := os.Getenv("MERQA_RENDER_BIN"); override != "" {
		return filepath.Abs(override)
	}
	if goRunDir(dir) {
		return buildDevelopmentWorker(name, "")
	}
	// Test executables live in a temporary go-buildNNN/bNNN directory.
	if strings.HasPrefix(filepath.Base(filepath.Dir(dir)), "go-build") &&
		strings.HasSuffix(strings.TrimSuffix(exe, ".exe"), ".test") {
		return buildDevelopmentWorker(name, dir)
	}
	return sibling, nil
}

// go run executes from either go-buildNNN/b001/exe or a Go 1.26
// executable cache entry. Installed commands never search PATH for workers.
func goRunDir(dir string) bool {
	base := filepath.Base(dir)
	parent := filepath.Dir(dir)
	return (base == "exe" && strings.HasPrefix(filepath.Base(filepath.Dir(parent)), "go-build")) ||
		(len(base) == 66 && strings.HasSuffix(base, "-d") && filepath.Base(parent) == base[:2])
}

func buildDevelopmentWorker(name, dir string) (string, error) {
	work, err := exec.Command("go", "env", "GOWORK").Output()
	if err != nil {
		return "", fmt.Errorf("locate go.work for merqa-render: %w", err)
	}
	path := strings.TrimSpace(string(work))
	if !filepath.IsAbs(path) {
		return "", fmt.Errorf("go run requires the Merqa workspace to fetch merqa-render")
	}
	root := filepath.Dir(path)
	if dir == "" {
		dir = filepath.Join(root, "tmp", "dev-bin")
	}
	target := filepath.Join(dir, name)
	// The packaging tool verifies the lock and digest even for cached downloads.
	// Stage on the same filesystem so concurrent go runs never see a partial file.
	if err := os.MkdirAll(dir, 0700); err != nil {
		return "", err
	}
	stage, err := os.MkdirTemp(dir, ".renderer-")
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(stage)
	dest := filepath.Join(stage, "artifact")
	key := "merqa-render-" + runtime.GOOS + "-" + runtime.GOARCH
	cmd := exec.Command("node", filepath.Join(root, "packaging", "fetch-artifacts.mjs"), key, dest)
	if out, err := cmd.CombinedOutput(); err != nil {
		return "", fmt.Errorf("fetch locked %s: %w: %s", key, err, out)
	}
	if err := os.Rename(filepath.Join(dest, name), target); err != nil {
		return "", fmt.Errorf("install %s: %w", key, err)
	}
	return target, nil
}
