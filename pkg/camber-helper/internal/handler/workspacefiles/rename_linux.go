package workspacefiles

import (
	"os"
	"syscall"

	"golang.org/x/sys/unix"
)

func renameExclusive(a *os.File, src string, b *os.File, dst string) error {
	return unix.Renameat2(int(a.Fd()), src, int(b.Fd()), dst, unix.RENAME_NOREPLACE)
}

func birthTime(f *os.File, stat *syscall.Stat_t) (int64, int64) {
	var st unix.Statx_t
	if unix.Statx(int(f.Fd()), "", unix.AT_EMPTY_PATH, unix.STATX_BTIME, &st) != nil || st.Mask&unix.STATX_BTIME == 0 {
		return 0, 0
	}
	return st.Btime.Sec, int64(st.Btime.Nsec)
}
