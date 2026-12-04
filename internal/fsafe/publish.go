package fsafe

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
)

// ErrExists reports that Publish found something at the destination.
var ErrExists = errors.New("destination exists")

// Publish moves src to dst without replacing an existing dst. It uses
// the platform's no-replace rename. Where the filesystem lacks one (as NFS
// does), it checks that dst is free and then renames: only another program
// creating dst between the two could be replaced, and nothing else writes
// to an album while turnip works on it. A rename error is checked against
// the files, since NFS can report one for a rename that happened.
// Replacing a file turnip owns is a plain os.Rename, not Publish.
func Publish(src, dst string) error {
	err := renameNoReplace(src, dst)
	if errors.Is(err, errNoReplaceUnsupported) {
		err = publishChecked(src, dst)
	}
	switch {
	case err == nil, renamed(src, dst):
		return nil
	case errors.Is(err, fs.ErrExist):
		return fmt.Errorf("%s: %w", dst, ErrExists)
	}
	return err
}

// publishChecked is Publish for filesystems without a no-replace rename.
func publishChecked(src, dst string) error {
	exists, err := Exists(dst)
	if err != nil {
		return err
	}
	if exists {
		return fmt.Errorf("%s: %w", dst, ErrExists)
	}
	return os.Rename(src, dst)
}

// Same reports whether a and b are one file, as a case-only rename on a
// case-insensitive filesystem names it.
func Same(a, b string) (bool, error) {
	x, err := os.Lstat(a)
	if err != nil {
		return false, err
	}
	y, err := os.Lstat(b)
	if err != nil {
		return false, err
	}
	return os.SameFile(x, y), nil
}

// PublishDir moves the directory src to dst without replacing anything
// but an empty directory there: an existing empty dst is removed first
// (which fails if it is not empty), then the directory is renamed with
// the platform's no-replace rename. Where that is unsupported, a plain
// rename is used; renaming a directory never replaces a file or a
// non-empty directory. A rename error is checked against the files, as in
// Publish.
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
	if errors.Is(err, errNoReplaceUnsupported) {
		err = os.Rename(src, dst)
	}
	switch {
	case err == nil, renamed(src, dst):
		return nil
	case errors.Is(err, fs.ErrExist):
		return fmt.Errorf("%s: %w", dst, ErrExists)
	}
	return err
}

// renamed reports whether src is gone and dst is there, as after a rename
// that NFS reported as failed.
func renamed(src, dst string) bool {
	_, serr := os.Lstat(src)
	_, derr := os.Lstat(dst)
	return errors.Is(serr, fs.ErrNotExist) && derr == nil
}
