//go:build linux

package renderworker

import (
	"bufio"
	"bytes"
	"io/fs"
	"math"
	"os"
	"path"
	"runtime"
	"runtime/debug"
	"strconv"
	"strings"
)

// ThisMachine reads what this process may use: the CPU quota and memory
// limit of its cgroup (v1 and v2), the physical memory, and its GOMEMLIMIT.
func ThisMachine() Machine {
	m := readMachine(os.DirFS("/"), runtime.NumCPU())
	if limit := debug.SetMemoryLimit(-1); limit < math.MaxInt64 {
		m.GoLimit = limit
	}
	return m
}

// readMachine reads the machine from root, the file system at "/". Whatever
// cannot be read leaves the fallback: cpus, and unknown memory.
func readMachine(root fs.FS, cpus int) Machine {
	m := Machine{CPUs: max(cpus, 1)}
	if raw, err := fs.ReadFile(root, "proc/meminfo"); err == nil {
		for line := range strings.Lines(string(raw)) {
			if fields := strings.Fields(line); len(fields) >= 2 && fields[0] == "MemTotal:" {
				if kb, err := strconv.ParseInt(fields[1], 10, 64); err == nil {
					m.Memory = kb << 10
				}
			}
		}
	}
	quota, memory := cgroupLimits(root)
	if quota > 0 {
		m.CPUs = max(1, min(m.CPUs, int(math.Ceil(quota))))
	}
	if memory > 0 && (m.Memory == 0 || memory < m.Memory) {
		m.Memory = memory
	}
	return m
}

// cgroupLimits reports the CPU quota (in CPUs) and the memory limit (in
// bytes) that apply to this process, 0 for one that is not set. A limit may
// sit on the process's own group or on any group above it, and a host may
// mount cgroup v2, v1 or both (Fly Machines), so every mounted hierarchy is
// read from the process's group up to the mount.
func cgroupLimits(root fs.FS) (cpus float64, memory int64) {
	groups := map[string]string{} // controller ("" for v2) → the process's group
	if raw, err := fs.ReadFile(root, "proc/self/cgroup"); err == nil {
		for line := range strings.Lines(string(raw)) {
			if parts := strings.SplitN(strings.TrimSpace(line), ":", 3); len(parts) == 3 {
				for controller := range strings.SplitSeq(parts[1], ",") {
					groups[controller] = parts[2]
				}
			}
		}
	}
	raw, err := fs.ReadFile(root, "proc/self/mountinfo")
	if err != nil {
		return 0, 0
	}
	least := func(have *float64, value float64) {
		if value > 0 && (*have == 0 || value < *have) {
			*have = value
		}
	}
	bytesLimit := float64(0)
	scanner := bufio.NewScanner(bytes.NewReader(raw))
	for scanner.Scan() {
		// 36 35 0:30 <root> <mount point> <options> [tags] - <type> <source> <super options>
		before, after, ok := strings.Cut(scanner.Text(), " - ")
		left, right := strings.Fields(before), strings.Fields(after)
		if !ok || len(left) < 5 || len(right) < 3 {
			continue
		}
		mountRoot, mountPoint := left[3], left[4]
		switch right[0] {
		case "cgroup2":
			each(root, mountRoot, mountPoint, groups[""], func(dir string) {
				if fields := strings.Fields(read(root, dir, "cpu.max")); len(fields) == 2 {
					least(&cpus, ratio(fields[0], fields[1]))
				}
				least(&bytesLimit, number(read(root, dir, "memory.max")))
			})
		case "cgroup":
			for controller := range strings.SplitSeq(right[2], ",") {
				switch controller {
				case "cpu":
					each(root, mountRoot, mountPoint, groups["cpu"], func(dir string) {
						least(&cpus, ratio(read(root, dir, "cpu.cfs_quota_us"), read(root, dir, "cpu.cfs_period_us")))
					})
				case "memory":
					each(root, mountRoot, mountPoint, groups["memory"], func(dir string) {
						least(&bytesLimit, number(read(root, dir, "memory.limit_in_bytes")))
					})
				}
			}
		}
	}
	// cgroup v1 writes "no limit" as the largest page-aligned number.
	if bytesLimit >= 1<<62 {
		bytesLimit = 0
	}
	return cpus, int64(bytesLimit)
}

// each calls visit with the process's group directory in one mounted
// hierarchy and every directory above it, up to the mount point. group is the
// path /proc/self/cgroup gives; mountRoot is the part of it the mount hides.
func each(root fs.FS, mountRoot, mountPoint, group string, visit func(dir string)) {
	// A group outside what is mounted (another cgroup namespace) leaves only
	// the mount's own directory to read.
	rel, inside := strings.CutPrefix(group, strings.TrimSuffix(mountRoot, "/"))
	if group == "" || !inside || (rel != "" && rel[0] != '/') {
		rel = ""
	}
	top := path.Clean(mountPoint)
	for dir := path.Join(top, rel); ; dir = path.Dir(dir) {
		visit(dir)
		if dir == top || dir == "/" || dir == "." {
			return
		}
	}
}

func read(root fs.FS, dir, name string) string {
	raw, err := fs.ReadFile(root, strings.TrimPrefix(path.Join(dir, name), "/"))
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(raw))
}

// number parses a limit; "max", -1 and anything unreadable are 0, no limit.
func number(raw string) float64 {
	n, err := strconv.ParseFloat(raw, 64)
	if err != nil || n <= 0 {
		return 0
	}
	return n
}

// ratio is quota over period in CPUs, 0 without a quota.
func ratio(quota, period string) float64 {
	q, p := number(quota), number(period)
	if q == 0 || p == 0 {
		return 0
	}
	return q / p
}
