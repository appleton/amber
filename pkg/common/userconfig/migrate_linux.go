package userconfig

import "golang.org/x/sys/unix"

// PublishDirectory atomically publishes a prepared directory without replacing
// an existing entry, including an empty directory or a symbolic link.
func PublishDirectory(from, to string) error {
	return unix.Renameat2(unix.AT_FDCWD, from, unix.AT_FDCWD, to, unix.RENAME_NOREPLACE)
}

func swapConfigDirectory(from, to string) error {
	return unix.Renameat2(unix.AT_FDCWD, from, unix.AT_FDCWD, to, unix.RENAME_EXCHANGE)
}
