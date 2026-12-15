package userconfig

import "golang.org/x/sys/unix"

// PublishDirectory atomically publishes a prepared directory without replacing
// an existing entry, including an empty directory or a symbolic link.
func PublishDirectory(from, to string) error {
	return unix.RenamexNp(from, to, unix.RENAME_EXCL)
}

func swapConfigDirectory(from, to string) error {
	return unix.RenamexNp(from, to, unix.RENAME_SWAP)
}
