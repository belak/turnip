package fsafe

import (
	"errors"
	"io/fs"

	"golang.org/x/sys/unix"
)

var errNoReplaceUnsupported = errors.New("no-replace rename unsupported")

func platformRenameNoReplace(src, dst string) error {
	err := unix.Renameat2(unix.AT_FDCWD, src, unix.AT_FDCWD, dst, unix.RENAME_NOREPLACE)
	switch {
	case errors.Is(err, unix.EINVAL), errors.Is(err, unix.ENOSYS), errors.Is(err, unix.ENOTSUP):
		return errNoReplaceUnsupported
	case errors.Is(err, unix.EEXIST):
		return fs.ErrExist
	}
	return err
}
