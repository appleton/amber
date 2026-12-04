package acpproxy

import (
	"path/filepath"
	"strings"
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

// Missing names have no on-disk spelling. Compare those components according
// to their parent volume, including when a reservation spans mkdir or removal.
func withinFoldedWorkspace(workspace, cwd string) bool {
	if !filepath.IsAbs(workspace) || !filepath.IsAbs(cwd) {
		return false
	}
	root := strings.Split(strings.TrimPrefix(workspace, "/"), "/")
	parts := strings.Split(strings.TrimPrefix(cwd, "/"), "/")
	if len(root) > len(parts) {
		return false
	}
	parent := "/"
	for i, name := range root {
		if name != parts[i] && (!strings.EqualFold(name, parts[i]) || !caseInsensitiveDirectory(parent)) {
			return false
		}
		parent = filepath.Join(parent, name)
	}
	return true
}

func caseInsensitiveDirectory(parent string) bool {
	const pcCaseSensitive = 11 // Darwin _PC_CASE_SENSITIVE
	for {
		sensitive, err := syscall.Pathconf(parent, pcCaseSensitive)
		if err == nil {
			return sensitive == 0
		}
		if err != syscall.ENOENT || parent == "/" {
			return false
		}
		parent = filepath.Dir(parent)
	}
}
