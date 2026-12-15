package bootstrap

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"syscall"
	"time"

	"tabcommerce.io/platform/config"
	"tabcommerce.io/platform/enginemetrics"
	"tabcommerce.io/platform/fence"
	"tabcommerce.io/platform/storeidentity"
	"tabcommerce.io/platform/wake"
	"tabcommerce.io/server/cmd/exitstatus"
)

// childEnv is all a child process inherits: its own NAME_ settings and a few
// process-wide ones. SSL_CERT_FILE and SSL_CERT_DIR are the paths Go reads its
// root certificates from, so an operator's private CA is trusted by the child
// as it is by the parent; they carry paths, never key material.
func childEnv(name string, env []string) []string {
	prefix := strings.ToUpper(name) + "_"
	filtered := make([]string, 0)
	for _, pair := range env {
		key, _, ok := strings.Cut(pair, "=")
		if ok && key != "PAYMENTS_WORK_HINT_PIPE" && key != "PAYMENTS_METRICS_PIPE" && (strings.HasPrefix(key, prefix) || key == "PATH" || key == "TZ" || key == "LOG_LEVEL" || key == "MERQA_STORE_ID" || key == "SSL_CERT_FILE" || key == "SSL_CERT_DIR") {
			filtered = append(filtered, pair)
		}
	}
	return filtered
}

// held files stay open in the child for its whole life and are never read.
func child(ctx context.Context, name string, slot fence.Ownership, hint func(), held []*os.File, extra ...string) error {
	executable, err := os.Executable()
	if err != nil {
		return err
	}
	cmd := exec.CommandContext(ctx, executable, name)
	cmd.Env = childEnv(name, append(os.Environ(), extra...))
	if hint != nil {
		reader, writer, err := os.Pipe()
		if err != nil {
			return err
		}
		defer reader.Close()
		defer writer.Close()
		cmd.Env = append(cmd.Env, "PAYMENTS_WORK_HINT_PIPE=1")
		cmd.ExtraFiles = []*os.File{writer}
		go wake.ReadWorkPipe(reader, hint)
	}
	// Inherited pipes precede the witness files. The work pipe, when present, stays on fd 3.
	if metrics := enginemetrics.FromContext(ctx); metrics != nil {
		reader, writer, err := os.Pipe()
		if err != nil {
			return err
		}
		defer reader.Close()
		defer writer.Close()
		cmd.Env = append(cmd.Env, "PAYMENTS_METRICS_PIPE=1")
		cmd.ExtraFiles = append(cmd.ExtraFiles, writer)
		go func() {
			var p enginemetrics.Payment
			for binary.Read(reader, binary.LittleEndian, &p) == nil {
				metrics.Payment(p)
			}
		}()
	}
	cmd.ExtraFiles = append(cmd.ExtraFiles, held...)
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	protectChild(cmd)
	cmd.Cancel = func() error { return cmd.Process.Signal(syscall.SIGTERM) }
	cmd.WaitDelay = 30 * time.Second
	// Linux ties the parent-death signal to the spawning thread.
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	err = cmd.Run()
	if ctx.Err() != nil {
		return nil
	}
	if err == nil {
		return fmt.Errorf("%s exited unexpectedly", name)
	}
	var exit *exec.ExitError
	if errors.As(err, &exit) {
		switch exit.ExitCode() {
		case exitstatus.RuntimeLeaseLost:
			return &fence.LostError{Slot: slot.Slot, Epoch: slot.Epoch}
		case 2:
			return fmt.Errorf("%s: %w", name, storeidentity.ErrArgument)
		case 3:
			return fmt.Errorf("%s: %w", name, storeidentity.ErrIdentity)
		}
	}
	return fmt.Errorf("%s: %w", name, err)
}

func probeChild(ctx context.Context, envKey, defaultAddr string) error {
	address := config.String(envKey, defaultAddr)
	req, err := http.NewRequestWithContext(ctx, "GET", "http://"+address+"/healthz", nil)
	if err != nil {
		return err
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode/100 != 2 {
		return fmt.Errorf("child unhealthy")
	}
	return nil
}
