package acpproxy

import (
	"syscall"
	"unsafe"
)

// F_GETPATH returns the spelling on the mounted filesystem, including on
// case-sensitive APFS volumes. Opening for events avoids reading file data.
func diskWorkspacePath(path string) string {
	fd, err := syscall.Open(path, syscall.O_EVTONLY|syscall.O_CLOEXEC, 0)
	if err != nil {
		return path
	}
	defer syscall.Close(fd)
	var buf [1024]byte
	_, _, errno := syscall.Syscall(syscall.SYS_FCNTL, uintptr(fd), syscall.F_GETPATH, uintptr(unsafe.Pointer(&buf[0])))
	if errno == 0 {
		for i, b := range buf {
			if b == 0 {
				return string(buf[:i])
			}
		}
	}
	return path
}
