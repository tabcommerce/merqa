// Package rendertest runs real, one-shot workers in tests without linking the engine.
package rendertest

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"tabcommerce.io/themeproto"
	"tabcommerce.io/themeproto/client"
)

type Pool struct {
	program string
	slots   chan struct{}
}

func locate(t testing.TB) string {
	t.Helper()
	if path := os.Getenv("MERQA_RENDER_BIN"); path != "" {
		return path
	}
	name := "merqa-render"
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	work, err := exec.Command("go", "env", "GOWORK").Output()
	if err != nil {
		t.Fatal(err)
	}
	root := filepath.Dir(strings.TrimSpace(string(work)))
	key := "merqa-render-" + runtime.GOOS + "-" + runtime.GOARCH
	dir := filepath.Join(t.TempDir(), "renderer")
	cmd := exec.Command("node", filepath.Join(root, "packaging", "fetch-artifacts.mjs"), key, dir)
	if b, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("load pinned renderer: %v: %s", err, b)
	}
	return filepath.Join(dir, name)
}

// Context installs a real worker for tests that call services directly
// without the application's HTTP server or command bootstrap.
func Context(t testing.TB) context.Context {
	t.Helper()
	return client.WithExecutor(t.Context(), New(t).Run)
}

func New(t testing.TB) *Pool {
	t.Helper()
	p := &Pool{program: locate(t), slots: make(chan struct{}, 2)}
	raw, err := p.execute(t.Context(), nil, "--describe")
	var d themeproto.Description
	if err != nil || json.Unmarshal(raw, &d) != nil || d.Protocol != themeproto.WorkerProtocol || d.BuildID == "" {
		t.Fatalf("merqa-render --describe: %v %.256s", err, raw)
	}
	return p
}

func (p *Pool) Run(ctx context.Context, _ string, build func() ([]byte, error)) ([]byte, error) {
	select {
	case p.slots <- struct{}{}:
		defer func() { <-p.slots }()
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	input, err := build()
	if err != nil {
		return nil, err
	}
	if len(input) > themeproto.MaxWireBytes {
		return nil, fmt.Errorf("oversized request")
	}
	return p.execute(ctx, input, "--merqa-render-worker-v1", "--render-worker-cpu=4", "--render-worker-memory=402653184")
}
func (p *Pool) execute(ctx context.Context, input []byte, args ...string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, p.program, args...)
	cmd.Env = []string{"GOMAXPROCS=2", "GOMEMLIMIT=256MiB"}
	cmd.Stdin = bytes.NewReader(input)
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	if err = cmd.Start(); err != nil {
		return nil, err
	}
	raw, err := io.ReadAll(io.LimitReader(stdout, themeproto.MaxResultBytes+1))
	if len(raw) > themeproto.MaxResultBytes || err != nil {
		cancel()
		cmd.Wait()
		return nil, fmt.Errorf("invalid worker output")
	}
	return raw, cmd.Wait()
}
