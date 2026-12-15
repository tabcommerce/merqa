//go:build linux

package fence

import (
	"bytes"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/google/uuid"
)

const witnessPrefix, witnessSuffix = "lease-", ".lock"

// bootID names the running kernel instance. It is not namespaced: every
// container on a host reads the same value, and it changes on each boot.
var bootID = func() (string, error) {
	b, err := os.ReadFile("/proc/sys/kernel/random/boot_id")
	id := strings.TrimSpace(string(b))
	if err == nil && len(id) < 32 {
		err = errNoWitness
	}
	return id, err
}

// Only local filesystems where flock is kernel-wide and (device, inode) names
// one file: ext2/3/4, XFS, Btrfs, tmpfs, ZFS. Overlay, network and FUSE
// filesystems are excluded.
func localFilesystem(kind int64) bool {
	switch kind {
	case 0xEF53, 0x58465342, 0x9123683E, 0x01021994, 0x2FC12FC1:
		return true
	}
	return false
}

func witnessSupported(dir string) bool {
	var fs syscall.Statfs_t
	_, err := bootID()
	return err == nil && syscall.Statfs(dir, &fs) == nil && localFilesystem(int64(fs.Type))
}

func witnessPath(dir, holder string) string {
	return filepath.Join(dir, witnessPrefix+holder+witnessSuffix)
}

func witnessRecord(boot string, st *syscall.Stat_t) []byte {
	return fmt.Appendf(nil, "merqa-lease-witness 1\nboot %s\ndev %d\nino %d\n", boot, uint64(st.Dev), st.Ino)
}

func lockNow(f *os.File) error {
	return syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
}

func createWitness(dir, holder string) (*os.File, error) {
	boot, err := bootID()
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	var fs syscall.Statfs_t
	if err := syscall.Statfs(dir, &fs); err != nil {
		return nil, err
	}
	if !localFilesystem(int64(fs.Type)) {
		return nil, fmt.Errorf("%w: unsupported filesystem type %#x", errNoWitness, int64(fs.Type))
	}
	path := witnessPath(dir, holder)
	// A successor sweeping the directory may briefly lock or remove a file
	// that is not locked yet. Lock first, then confirm the name still leads
	// to the locked file.
	for attempt := 0; attempt < 20; attempt++ {
		f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o600)
		if err != nil {
			return nil, err
		}
		var held, named syscall.Stat_t
		if lockNow(f) == nil && syscall.Fstat(int(f.Fd()), &held) == nil &&
			syscall.Stat(path, &named) == nil && held.Dev == named.Dev && held.Ino == named.Ino {
			if err := f.Truncate(0); err == nil {
				_, err = f.WriteAt(witnessRecord(boot, &held), 0)
			}
			if err != nil {
				_ = os.Remove(path)
				_ = f.Close()
				return nil, err
			}
			return f, nil
		}
		_ = f.Close()
		time.Sleep(10 * time.Millisecond)
	}
	return nil, fmt.Errorf("%w: could not lock %s", errNoWitness, filepath.Base(path))
}

// lockExitedWitness returns the holder's file, locked, only when this kernel
// issued the holder's lock on this same file and no process holds it now.
func lockExitedWitness(dir, holder string) (*os.File, error) {
	// The holder comes from the database and becomes part of a file name.
	if id, err := uuid.Parse(holder); err != nil || id.String() != holder {
		return nil, errNoWitness
	}
	boot, err := bootID()
	if err != nil {
		return nil, err
	}
	f, err := os.OpenFile(witnessPath(dir, holder), os.O_RDWR, 0)
	if err != nil {
		return nil, err
	}
	var fs syscall.Statfs_t
	var st syscall.Stat_t
	err = syscall.Fstatfs(int(f.Fd()), &fs)
	if err == nil && !localFilesystem(int64(fs.Type)) {
		err = errNoWitness
	}
	if err == nil {
		err = lockNow(f)
		if err == syscall.EWOULDBLOCK {
			err = ErrRunning
		}
	}
	if err == nil {
		err = syscall.Fstat(int(f.Fd()), &st)
	}
	if err == nil {
		var record []byte
		record, err = io.ReadAll(io.NewSectionReader(f, 0, 512))
		if err == nil && !bytes.Equal(record, witnessRecord(boot, &st)) {
			err = errNoWitness
		}
	}
	if err != nil {
		_ = f.Close()
		return nil, err
	}
	return f, nil
}

func sweepWitnesses(dir string) {
	names, err := filepath.Glob(filepath.Join(dir, witnessPrefix+"*"+witnessSuffix))
	if err != nil {
		return
	}
	for _, name := range names {
		f, err := os.OpenFile(name, os.O_RDWR, 0)
		if err != nil {
			continue
		}
		var held, named syscall.Stat_t
		if lockNow(f) == nil && syscall.Fstat(int(f.Fd()), &held) == nil &&
			syscall.Stat(name, &named) == nil && held.Dev == named.Dev && held.Ino == named.Ino {
			_ = os.Remove(name)
		}
		_ = f.Close()
	}
}
