//go:build linux

package main

import "syscall"

const tmpfsMagic = 0x01021994 // Linux TMPFS_MAGIC

func tmpfsAvailable() bool {
	var info syscall.Statfs_t
	if err := syscall.Statfs("/tmp", &info); err != nil {
		return false
	}
	return info.Type == tmpfsMagic && info.Bsize > 0 && info.Bavail >= (4<<30)/uint64(info.Bsize)
}
