package workspacefiles

import (
	"os"
	"syscall"

	"golang.org/x/sys/unix"
)

func renameExclusive(a *os.File, src string, b *os.File, dst string) error {
	return unix.RenameatxNp(int(a.Fd()), src, int(b.Fd()), dst, unix.RENAME_EXCL)
}

func birthTime(f *os.File, stat *syscall.Stat_t) (int64, int64) {
	return stat.Birthtimespec.Sec, stat.Birthtimespec.Nsec
}
