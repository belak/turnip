package snapshot

import (
	"io/fs"
	"syscall"
)

// changeTime returns a file's ctime in nanoseconds and its inode number,
// or zeros when the system does not report them.
func changeTime(info fs.FileInfo) (int64, uint64) {
	st, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return 0, 0
	}
	return st.Ctimespec.Nano(), st.Ino
}
