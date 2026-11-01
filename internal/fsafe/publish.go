package fsafe

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"strings"
)

// ErrExists reports that Publish found something at the destination.
var ErrExists = errors.New("destination exists")

// renameNoReplace is the platform's no-replace rename; tests swap it out.
var renameNoReplace = platformRenameNoReplace

// TempPrefix starts the temporary name a file takes while turnip renames
// it: TempName(id, ext), in the file's own directory.
const TempPrefix = ".turnip-move-"

// TempName is the temporary name of the file recorded with id while it is
// being renamed.
func TempName(id int64, ext string) string {
	return fmt.Sprintf("%s%d%s", TempPrefix, id, ext)
}

// IsTempName reports whether a file name is one TempName makes.
func IsTempName(name string) bool { return strings.HasPrefix(name, TempPrefix) }

// Publish moves src to dst without replacing an existing dst, using the
// platform's no-replace rename. Where the filesystem lacks one (as NFS
// does), it checks that dst is free and then does a plain rename; only
// another process could fill dst in between, since turnip holds the
// writer lock. A rename error is checked against the files, since NFS can
// report one for a rename that happened. Replacing a catalog-owned file
// is a plain os.Rename, not Publish.
func Publish(src, dst string) error {
	err := renameNoReplace(src, dst)
	if errors.Is(err, errNoReplaceUnsupported) {
		err = renameIfFree(src, dst)
	}
	switch {
	case err == nil:
		return nil
	case renamed(src, dst):
		return nil
	case errors.Is(err, fs.ErrExist):
		return fmt.Errorf("%s: %w", dst, ErrExists)
	}
	return fmt.Errorf("publish %s: %w", dst, err)
}

// renameIfFree renames src to dst when nothing is at dst.
func renameIfFree(src, dst string) error {
	_, err := os.Lstat(dst)
	if err == nil {
		return fs.ErrExist
	}
	if !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return os.Rename(src, dst)
}

// renamed reports whether src is gone and dst is there, as after a rename.
func renamed(src, dst string) bool {
	_, serr := os.Lstat(src)
	_, derr := os.Lstat(dst)
	return errors.Is(serr, fs.ErrNotExist) && derr == nil
}

// PublishDir moves the directory src to dst without replacing anything
// but an empty directory there: an existing empty dst is removed first
// (which fails if it is not empty), then the directory is renamed with
// the platform's no-replace rename. Where that is unsupported, a plain
// rename is used; renaming a directory never replaces a file or a
// non-empty directory.
func PublishDir(src, dst string) error {
	if info, err := os.Lstat(dst); err == nil {
		if !info.IsDir() {
			return fmt.Errorf("%s: %w", dst, ErrExists)
		}
		if err := os.Remove(dst); err != nil {
			return fmt.Errorf("%s: %w", dst, ErrExists)
		}
	} else if !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	err := renameNoReplace(src, dst)
	switch {
	case err == nil:
		return nil
	case errors.Is(err, fs.ErrExist):
		return fmt.Errorf("%s: %w", dst, ErrExists)
	case errors.Is(err, errNoReplaceUnsupported):
		return os.Rename(src, dst)
	default:
		return err
	}
}
