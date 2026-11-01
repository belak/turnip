package fsafe

import (
	"errors"
	"io/fs"

	"golang.org/x/sys/unix"
)

var errNoReplaceUnsupported = errors.New("no-replace rename unsupported")

func platformRenameNoReplace(src, dst string) error {
	err := unix.RenamexNp(src, dst, unix.RENAME_EXCL)
	switch {
	case errors.Is(err, unix.EINVAL), errors.Is(err, unix.ENOTSUP):
		return errNoReplaceUnsupported
	case errors.Is(err, unix.EEXIST):
		return fs.ErrExist
	}
	return err
}
