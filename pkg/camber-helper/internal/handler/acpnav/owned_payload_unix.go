//go:build darwin || linux

package acpnav

import "syscall"

func ownedAvailableBytes(path string) (uint64, error) {
	var fs syscall.Statfs_t
	err := syscall.Statfs(path, &fs)
	return fs.Bavail * uint64(fs.Bsize), err
}
