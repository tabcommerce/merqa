//go:build linux

package renderworker

import (
	"fmt"
	"os"
	"strconv"
	"strings"

	"golang.org/x/sys/unix"
)

// measures: this platform can tell what a worker holds.
const measures = true

// addressSlack is the address space a worker may reserve beyond the memory it
// may hold: the Go runtime reserves heap address space ahead of using it.
const addressSlack = 128 << 20

// limit bounds the calling process, a worker, before it reads a request. The
// limits need no privilege: a process may always lower its own.
//
//   - memory: its private writable memory (RLIMIT_DATA) may grow by memory
//     bytes and its address space (RLIMIT_AS) by a little more. Past that the
//     kernel refuses and the Go runtime ends the process.
//   - CPU time: cpu seconds for its whole life (RLIMIT_CPU).
//   - files: 64 descriptors, and nothing may be written to a file
//     (RLIMIT_NOFILE, RLIMIT_FSIZE); no core dump (RLIMIT_CORE).
//
// When the machine itself runs out of memory, the kernel ends a worker before
// any other process of the store (oom_score_adj).
func limit(cpu uint64, memory int64) error {
	pages, err := statm(0)
	if err != nil {
		return err
	}
	size, data := uint64(pages[0]), uint64(pages[5])
	for _, l := range []struct {
		resource int
		value    uint64
	}{
		{unix.RLIMIT_DATA, data + uint64(memory)},
		{unix.RLIMIT_AS, size + uint64(memory) + addressSlack},
		{unix.RLIMIT_CPU, cpu},
		{unix.RLIMIT_NOFILE, 64},
		{unix.RLIMIT_FSIZE, 0},
		{unix.RLIMIT_CORE, 0},
	} {
		if err := lower(l.resource, l.value); err != nil {
			return err
		}
	}
	// Raising its own score needs no privilege; a kernel that refuses leaves
	// the default, which the limits above do not depend on.
	_ = os.WriteFile("/proc/self/oom_score_adj", []byte("1000"), 0)
	return nil
}

// lower sets a limit no higher than the one the process already has.
func lower(resource int, value uint64) error {
	var now unix.Rlimit
	if err := unix.Getrlimit(resource, &now); err != nil {
		return err
	}
	value = min(value, now.Cur)
	return unix.Setrlimit(resource, &unix.Rlimit{Cur: value, Max: value})
}

// held reports the memory process pid holds that no other process shares, in
// bytes: what ending it gives back. -1 when it cannot be told.
func held(pid int) int64 {
	pages, err := statm(pid)
	if err != nil {
		return -1
	}
	return max(pages[1]-pages[2], 0)
}

// statm reads /proc/<pid>/statm (pid 0: the caller) in bytes: total size,
// resident, shared, text, lib, data.
func statm(pid int) ([6]int64, error) {
	var out [6]int64
	name := "/proc/self/statm"
	if pid != 0 {
		name = "/proc/" + strconv.Itoa(pid) + "/statm"
	}
	raw, err := os.ReadFile(name)
	if err != nil {
		return out, err
	}
	fields := strings.Fields(string(raw))
	if len(fields) < len(out) {
		return out, fmt.Errorf("unexpected %s", name)
	}
	page := int64(os.Getpagesize())
	for i := range out {
		n, err := strconv.ParseInt(fields[i], 10, 64)
		if err != nil {
			return out, fmt.Errorf("unexpected %s", name)
		}
		out[i] = n * page
	}
	return out, nil
}
