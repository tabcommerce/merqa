// Package exportgate lets the archive command share a running store's memory
// budget. It stays apart from membudget so the render command links no network code.
package exportgate

import (
	"context"
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"syscall"
	"time"

	"tabcommerce.io/platform/membudget"
)

const exportSocket = "memory.sock"

// A Linux sockaddr_un permits only 107 path bytes. A descriptor keeps
// long private directories addressable without symlinks in a shared /tmp.
func socketPath(dir string) (string, func(), error) {
	path := filepath.Join(dir, exportSocket)
	if runtime.GOOS != "linux" || len(path) <= 107 {
		return path, func() {}, nil
	}
	f, err := os.Open(dir)
	if err != nil {
		return "", nil, err
	}
	return filepath.Join("/proc/self/fd", strconv.Itoa(int(f.Fd())), exportSocket), func() { f.Close() }, nil
}

// Listen serves a single operation in the private runtime lease directory.
// No archive bytes, credentials or requests to execute commands cross it.
// A connection owns its reservation until EOF, including abnormal CLI exit.
func Listen(ctx context.Context, b *membudget.Budget, dir string) (func(), error) {
	if dir == "" {
		return func() {}, nil
	}
	path, closeDir, err := socketPath(dir)
	if err != nil {
		return nil, err
	}
	listening := false
	defer func() {
		if !listening {
			closeDir()
		}
	}()
	if info, err := os.Lstat(path); err == nil && info.Mode()&os.ModeSocket != 0 {
		// A killed predecessor can leave the socket inode behind.
		conn, err := net.DialTimeout("unix", path, time.Second)
		if err == nil {
			conn.Close()
		} else if errors.Is(err, syscall.ECONNREFUSED) {
			if err = os.Remove(path); err != nil {
				return nil, err
			}
		}
	}
	l, err := net.Listen("unix", path)
	if err != nil {
		return nil, err
	}
	listening = true
	run, cancel := context.WithCancel(ctx)
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			go serveExport(run, b, c)
		}
	}()
	return func() { cancel(); l.Close(); closeDir() }, nil
}

func serveExport(parent context.Context, b *membudget.Budget, c net.Conn) {
	defer c.Close()
	ctx, cancel := context.WithCancel(parent)
	defer cancel()
	go func() { var buf [1]byte; c.Read(buf[:]); cancel() }()
	release, err := b.Acquire(ctx, 48<<20, membudget.Background, 5*time.Second)
	if err != nil {
		return
	}
	defer release()
	if _, err = c.Write([]byte{1}); err == nil {
		<-ctx.Done()
	}
}

// Export joins the online store before opening a database pool. An offline
// maintenance command has no server to compete with.
func Export(ctx context.Context, dir string) (func(), error) {
	if dir == "" {
		return func() {}, nil
	}
	wait, cancel := context.WithTimeout(ctx, 6*time.Second)
	defer cancel()
	path, closeDir, err := socketPath(dir)
	if errors.Is(err, os.ErrNotExist) {
		return func() {}, nil
	}
	if err != nil {
		return nil, err
	}
	defer closeDir()
	c, err := new(net.Dialer).DialContext(wait, "unix", path)
	if errors.Is(err, os.ErrNotExist) || errors.Is(err, syscall.ECONNREFUSED) {
		return func() {}, nil
	}
	if err != nil {
		return nil, err
	}
	closeConn := func() { c.Close() }
	stop := context.AfterFunc(wait, closeConn)
	var ack [1]byte
	_, err = io.ReadFull(c, ack[:])
	if !stop() || err != nil || ack[0] != 1 {
		c.Close()
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, membudget.ErrBusy
	}
	return closeConn, nil
}
