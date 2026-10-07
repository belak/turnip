package fsafe

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"syscall"
)

// ErrExists reports that Publish found something at the destination.
var ErrExists = errors.New("destination exists")

// Publish moves src to dst without ever replacing an existing dst: it uses
// the platform's no-replace rename, or, where the filesystem lacks one (as
// NFS does), a hard link followed by removing src. A crash between those
// two steps leaves both names on one file; Settle finishes the move.
// Replacing a catalog-owned file is a plain os.Rename, not Publish.
func Publish(src, dst string) error {
	err := renameNoReplace(src, dst)
	switch {
	case err == nil:
		return nil
	case errors.Is(err, fs.ErrExist):
		return fmt.Errorf("%s: %w", dst, ErrExists)
	case !errors.Is(err, errNoReplaceUnsupported):
		return err
	}
	return publishByLink(src, dst)
}

// publishByLink is Publish for filesystems without a no-replace rename:
// creating the link fails atomically if dst exists.
func publishByLink(src, dst string) error {
	if err := os.Link(src, dst); err != nil {
		if errors.Is(err, fs.ErrExist) {
			return fmt.Errorf("%s: %w", dst, ErrExists)
		}
		return fmt.Errorf("publish %s: %w", dst, err)
	}
	return os.Remove(src)
}

// Linked reports whether src and dst are two names for one file, as a
// crash in Publish's link fallback leaves them. A case-only name on a
// case-insensitive filesystem is the same file with a single link.
func Linked(src, dst string) (same, extraLink bool, err error) {
	a, err := os.Lstat(src)
	if err != nil {
		return false, false, err
	}
	b, err := os.Lstat(dst)
	if err != nil {
		return false, false, err
	}
	if !os.SameFile(a, b) {
		return false, false, nil
	}
	st, ok := a.Sys().(*syscall.Stat_t)
	return true, ok && st.Nlink > 1, nil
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
