package renderworker

import (
	"testing"
	"testing/fstest"
)

func files(content map[string]string) fstest.MapFS {
	root := fstest.MapFS{}
	for name, body := range content {
		root[name] = &fstest.MapFile{Data: []byte(body)}
	}
	return root
}

const meminfo16G = "MemTotal:       16303620 kB\nMemFree:         1000000 kB\n"

// The machine is what the process's cgroup allows, not what the host has: a
// 512 MiB / 1 CPU container on a 20-core host renders for one CPU and 512 MiB.
func TestMachineReadsCgroupQuotaAndMemoryLimit(t *testing.T) {
	for name, c := range map[string]struct {
		files  map[string]string
		cpus   int
		memory int64
	}{
		"cgroup v2, own namespace (default Docker)": {map[string]string{
			"proc/meminfo":             meminfo16G,
			"proc/self/cgroup":         "0::/\n",
			"proc/self/mountinfo":      "1433 1422 0:30 / /sys/fs/cgroup ro,nosuid,nodev,noexec,relatime - cgroup2 cgroup rw,nsdelegate,memory_recursiveprot\n",
			"sys/fs/cgroup/cpu.max":    "100000 100000\n",
			"sys/fs/cgroup/memory.max": "536870912\n",
		}, 1, 512 << 20},
		"cgroup v2, a fractional quota rounds up": {map[string]string{
			"proc/meminfo":             meminfo16G,
			"proc/self/cgroup":         "0::/\n",
			"proc/self/mountinfo":      "1433 1422 0:30 / /sys/fs/cgroup ro - cgroup2 cgroup rw\n",
			"sys/fs/cgroup/cpu.max":    "250000 100000\n",
			"sys/fs/cgroup/memory.max": "max\n",
		}, 3, 16303620 << 10},
		"cgroup v2, the limit sits on a group above the process's": {map[string]string{
			"proc/meminfo":        meminfo16G,
			"proc/self/cgroup":    "0::/system.slice/merqa.service/main\n",
			"proc/self/mountinfo": "30 23 0:26 / /sys/fs/cgroup rw - cgroup2 cgroup2 rw\n",
			"sys/fs/cgroup/system.slice/merqa.service/main/cpu.max":    "max 100000\n",
			"sys/fs/cgroup/system.slice/merqa.service/main/memory.max": "max\n",
			"sys/fs/cgroup/system.slice/merqa.service/cpu.max":         "200000 100000\n",
			"sys/fs/cgroup/system.slice/merqa.service/memory.max":      "1073741824\n",
		}, 2, 1 << 30},
		"cgroup v1, host namespace (Docker on a v1 host)": {map[string]string{
			"proc/meminfo":     meminfo16G,
			"proc/self/cgroup": "5:cpu,cpuacct:/docker/abc\n9:memory:/docker/abc\n",
			"proc/self/mountinfo": "40 39 0:35 /docker/abc /sys/fs/cgroup/cpu,cpuacct ro - cgroup cgroup rw,cpu,cpuacct\n" +
				"44 39 0:39 /docker/abc /sys/fs/cgroup/memory ro - cgroup cgroup rw,memory\n",
			"sys/fs/cgroup/cpu,cpuacct/cpu.cfs_quota_us":  "150000\n",
			"sys/fs/cgroup/cpu,cpuacct/cpu.cfs_period_us": "100000\n",
			"sys/fs/cgroup/memory/memory.limit_in_bytes":  "536870912\n",
		}, 2, 512 << 20},
		// Fly Machines: the controllers are on v1 without limits, v2 is mounted
		// with none; the VM itself is the limit.
		"cgroup v1 and v2 without limits (Fly Machine)": {map[string]string{
			"proc/meminfo":     "MemTotal:         472532 kB\n",
			"proc/self/cgroup": "9:memory:/\n4:cpu,cpuacct:/\n0::/\n",
			"proc/self/mountinfo": "25 24 0:22 / /sys/fs/cgroup/unified rw - cgroup2 cgroup2 rw\n" +
				"27 24 0:24 / /sys/fs/cgroup/cpu,cpuacct rw - cgroup cgroup rw,cpu,cpuacct\n" +
				"31 24 0:28 / /sys/fs/cgroup/memory rw - cgroup cgroup rw,memory\n",
			"sys/fs/cgroup/cpu,cpuacct/cpu.cfs_quota_us":  "-1\n",
			"sys/fs/cgroup/cpu,cpuacct/cpu.cfs_period_us": "100000\n",
			"sys/fs/cgroup/memory/memory.limit_in_bytes":  "9223372036854771712\n",
		}, 20, 472532 << 10},
		"nothing readable": {map[string]string{}, 20, 0},
	} {
		t.Run(name, func(t *testing.T) {
			if m := readMachine(files(c.files), 20); m.CPUs != c.cpus || m.Memory != c.memory {
				t.Fatalf("machine %+v, want %d CPUs and %d bytes", m, c.cpus, c.memory)
			}
		})
	}
}
