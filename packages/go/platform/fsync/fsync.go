// Package fsync flushes written files to stable storage.
package fsync

import (
	"os"
	"testing"
)

// File flushes f, a file or a directory, to stable storage.
//
// Test binaries skip the flush. What they write lives in temporary
// directories, and the flush is the slowest thing they do: on macOS
// os.File.Sync is F_FULLFSYNC, milliseconds for every file.
func File(f *os.File) error {
	if testing.Testing() {
		return nil
	}
	return f.Sync()
}
