package workspacefiles

import (
	"os"

	"golang.org/x/sys/unix"
)

func renameExclusive(a *os.File, src string, b *os.File, dst string) error {
	return unix.Renameat2(int(a.Fd()), src, int(b.Fd()), dst, unix.RENAME_NOREPLACE)
}
