package supportfiles

import (
	"context"
	"os"
	"os/exec"
	"runtime"
	"time"
)

// qpdf needs a seekable input. Unlink the private file before writing a byte,
// pass only its descriptor, and keep Linux uploads in shared memory.
func validPDF(data []byte) bool {
	dir := ""
	if runtime.GOOS == "linux" {
		dir = "/dev/shm"
	}
	f, err := os.CreateTemp(dir, "merqa-support-")
	if err != nil {
		return false
	}
	defer f.Close()
	if os.Remove(f.Name()) != nil {
		return false
	}
	if _, err = f.Write(data); err != nil {
		return false
	}
	if _, err = f.Seek(0, 0); err != nil {
		return false
	}
	tool, err := exec.LookPath("qpdf")
	if err != nil {
		return false
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	args := []string{"--suppress-recovery", "--check", "/dev/fd/3"}
	if runtime.GOOS == "linux" {
		// Distribution builds can predate qpdf's configurable parser limits.
		// Bound decompression and parsing in the child process.
		args = append([]string{"--as=268435456", "--", tool}, args...)
		tool = "prlimit"
	} else {
		args = append([]string{"--global", "--parser-max-nesting=100", "--parser-max-container-size=200000", "--max-stream-filters=8", "--"}, args...)
	}
	cmd := exec.CommandContext(ctx, tool, args...)
	cmd.Env = []string{"LC_ALL=C"}
	cmd.ExtraFiles = []*os.File{f}
	return cmd.Run() == nil
}
