package renderworker

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func describedWorker(t *testing.T, description string) *Pool {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("shell fixture")
	}
	program := filepath.Join(t.TempDir(), "merqa-render")
	if description != "" {
		if err := os.WriteFile(program, []byte("#!/bin/sh\n[ \"$1\" = --describe ] || exit 72\necho '"+description+"'\n"), 0700); err != nil {
			t.Fatal(err)
		}
	}
	return &Pool{config: Config{Program: program}}
}
func TestHandshakeAcceptsAnotherBuildOfTheSameProtocol(t *testing.T) {
	if err := describedWorker(t, `{"release":"1","protocol":5,"theme_contract":1,"build_id":"another"}`).handshake(); err != nil {
		t.Fatal(err)
	}
}
func TestHandshakeRefusesAnotherProtocol(t *testing.T) {
	for _, test := range []struct{ description, want string }{
		{`{"release":"1","protocol":4,"theme_contract":1,"build_id":"other"}`, "protocol 4"},
		{"garbage", "unknown"}, {"{}", "malformed"}, {"", "unavailable"},
	} {
		err := describedWorker(t, test.description).handshake()
		if err == nil || !strings.Contains(err.Error(), "protocol 5") || !strings.Contains(err.Error(), test.want) {
			t.Errorf("%v", err)
		}
	}
}
