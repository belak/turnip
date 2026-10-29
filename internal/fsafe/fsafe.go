// Package fsafe implements the file safety rules shared by every command
// that writes files: containment, symlink refusal, staging under
// <root>/.turnip/staging, verified copies, and removal of emptied
// directories.
package fsafe

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"golang.org/x/sys/unix"
)

// StateDir is the directory Turnip owns inside every root, holding its
// staging area. Walks skip it.
const StateDir = ".turnip"

// Root is a resolved root directory.
type Root struct {
	// Path is absolute and has no symlinks.
	Path string
}

// NewRoot resolves path into a Root.
func NewRoot(path string) (Root, error) {
	abs, err := filepath.Abs(path)
	if err != nil {
		return Root{}, err
	}
	real, err := filepath.EvalSymlinks(abs)
	if err != nil {
		return Root{}, err
	}
	return Root{Path: real}, nil
}

// PathError is a destination that breaks a safety rule.
type PathError struct {
	Path   string
	Reason string
}

func (e *PathError) Error() string { return e.Path + ": " + e.Reason }

// CheckRel validates a root-relative path: not absolute, no empty, ".", or
// ".." components, and not inside the root's state directory.
func CheckRel(rel string) error {
	if rel == "" || filepath.IsAbs(rel) {
		return &PathError{Path: rel, Reason: "not a relative path"}
	}
	parts := strings.Split(rel, string(filepath.Separator))
	for _, p := range parts {
		switch p {
		case "", ".", "..":
			return &PathError{Path: rel, Reason: fmt.Sprintf("invalid component %q", p)}
		}
		if strings.ContainsRune(p, '/') || strings.ContainsRune(p, 0) {
			return &PathError{Path: rel, Reason: fmt.Sprintf("invalid component %q", p)}
		}
	}
	if parts[0] == StateDir {
		return &PathError{Path: rel, Reason: "inside " + StateDir}
	}
	return nil
}

// Abs returns the absolute path of rel inside the root. It refuses invalid
// components and any existing symlink between the root and the path,
// including the path itself.
func (r Root) Abs(rel string) (string, error) {
	if err := CheckRel(rel); err != nil {
		return "", err
	}
	cur := r.Path
	for _, p := range strings.Split(rel, string(filepath.Separator)) {
		cur = filepath.Join(cur, p)
		info, err := os.Lstat(cur)
		if errors.Is(err, fs.ErrNotExist) {
			break
		}
		if err != nil {
			return "", err
		}
		if info.Mode()&fs.ModeSymlink != 0 {
			return "", &PathError{Path: rel, Reason: "symlink at " + cur}
		}
	}
	return filepath.Join(r.Path, rel), nil
}

// Rel returns abs relative to the root, if it is strictly inside it.
func (r Root) Rel(abs string) (string, bool) {
	rel, err := filepath.Rel(r.Path, abs)
	if err != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", false
	}
	return rel, true
}

// StagingDir is where every temporary file for this root lives.
func (r Root) StagingDir() string {
	return filepath.Join(r.Path, StateDir, "staging")
}

// ClearStaging deletes the entries of the staging directory, and nothing
// else. The next writer calls it after taking the lock. Every directory is
// opened relative to its parent without following symlinks, so a link at
// .turnip, at staging, or inside it can never redirect the deletion.
func (r Root) ClearStaging() error {
	fd, err := r.openState(false)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	defer func() { _ = unix.Close(fd) }()
	if err := removeChildren(fd, r.StagingDir()); err != nil {
		return fmt.Errorf("clear staging: %w", err)
	}
	return nil
}

// Stage makes a fresh directory under staging. The caller removes it with
// os.RemoveAll when done, whether or not its contents were published.
func (r Root) Stage() (string, error) {
	fd, err := r.openState(true)
	if err != nil {
		return "", err
	}
	defer func() { _ = unix.Close(fd) }()
	for range 10 {
		var b [8]byte
		if _, err := rand.Read(b[:]); err != nil {
			return "", err
		}
		name := "op-" + hex.EncodeToString(b[:])
		err := unix.Mkdirat(fd, name, 0o755)
		if errors.Is(err, unix.EEXIST) {
			continue
		}
		if err != nil {
			return "", fmt.Errorf("create staging: %w", err)
		}
		return filepath.Join(r.StagingDir(), name), nil
	}
	return "", errors.New("create staging: no free name")
}

// openState opens <root>/.turnip/staging, creating it if asked, one
// component at a time with O_NOFOLLOW. A symlink or non-directory at
// either component is refused.
func (r Root) openState(create bool) (int, error) {
	fd, err := unix.Open(r.Path, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_CLOEXEC, 0)
	if err != nil {
		return -1, fmt.Errorf("open %s: %w", r.Path, err)
	}
	cur := r.Path
	for _, part := range []string{StateDir, "staging"} {
		cur = filepath.Join(cur, part)
		if create {
			if err := unix.Mkdirat(fd, part, 0o755); err != nil && !errors.Is(err, unix.EEXIST) {
				_ = unix.Close(fd)
				return -1, fmt.Errorf("create %s: %w", cur, err)
			}
		}
		next, err := unix.Openat(fd, part, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
		_ = unix.Close(fd)
		switch {
		case errors.Is(err, unix.ENOENT):
			return -1, fs.ErrNotExist
		case errors.Is(err, unix.ELOOP), errors.Is(err, unix.ENOTDIR):
			return -1, &PathError{Path: cur, Reason: "is a symlink or not a directory; refusing to use it for staging"}
		case err != nil:
			return -1, fmt.Errorf("open %s: %w", cur, err)
		}
		fd = next
	}
	return fd, nil
}

// removeChildren deletes everything inside the directory open at fd,
// never following symlinks.
func removeChildren(fd int, path string) error {
	dup, err := unix.Dup(fd)
	if err != nil {
		return err
	}
	dir := os.NewFile(uintptr(dup), path)
	names, err := dir.Readdirnames(-1)
	dir.Close()
	if err != nil {
		return err
	}
	for _, name := range names {
		if err := removeAt(fd, name, filepath.Join(path, name)); err != nil {
			return err
		}
	}
	return nil
}

func removeAt(dirfd int, name, path string) error {
	var st unix.Stat_t
	if err := unix.Fstatat(dirfd, name, &st, unix.AT_SYMLINK_NOFOLLOW); err != nil {
		return fmt.Errorf("%s: %w", path, err)
	}
	if st.Mode&unix.S_IFMT != unix.S_IFDIR {
		return unix.Unlinkat(dirfd, name, 0)
	}
	fd, err := unix.Openat(dirfd, name, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if err != nil {
		return fmt.Errorf("%s: %w", path, err)
	}
	err = removeChildren(fd, path)
	_ = unix.Close(fd)
	if err != nil {
		return err
	}
	return unix.Unlinkat(dirfd, name, unix.AT_REMOVEDIR)
}

// MkdirAll creates the root-relative directory relDir and its parents,
// refusing symlinks.
func (r Root) MkdirAll(relDir string) error {
	abs, err := r.Abs(relDir)
	if err != nil {
		return err
	}
	return os.MkdirAll(abs, 0o755)
}

// RemoveEmptyDirs removes relDir and then each parent while they are empty,
// up to but not including the root. It stops at the first directory that
// still holds anything.
func (r Root) RemoveEmptyDirs(relDir string) error {
	for relDir != "." && relDir != "" {
		abs, err := r.Abs(relDir)
		if err != nil {
			return err
		}
		entries, err := os.ReadDir(abs)
		if errors.Is(err, fs.ErrNotExist) {
			relDir = filepath.Dir(relDir)
			continue
		}
		if err != nil {
			return err
		}
		if len(entries) > 0 {
			return nil
		}
		if err := os.Remove(abs); err != nil {
			return fmt.Errorf("remove empty directory: %w", err)
		}
		relDir = filepath.Dir(relDir)
	}
	return nil
}

// Hash returns the hex SHA-256 and size of a file's content.
func Hash(path string) (string, int64, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", 0, err
	}
	defer f.Close()
	h := sha256.New()
	n, err := io.Copy(h, f)
	if err != nil {
		return "", 0, fmt.Errorf("hash %s: %w", path, err)
	}
	return hex.EncodeToString(h.Sum(nil)), n, nil
}

// HashBytes returns the hex SHA-256 of data.
func HashBytes(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

// Copy copies src to a new file dst with src's permissions, syncs it, and
// verifies that size and content hash match.
func Copy(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	info, err := in.Stat()
	if err != nil {
		return err
	}
	out, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_EXCL, info.Mode().Perm())
	if err != nil {
		return err
	}
	srcHash := sha256.New()
	if _, err := io.Copy(out, io.TeeReader(in, srcHash)); err != nil {
		out.Close()
		return fmt.Errorf("copy %s: %w", src, err)
	}
	if err := out.Sync(); err != nil {
		out.Close()
		return fmt.Errorf("copy %s: %w", src, err)
	}
	if err := out.Close(); err != nil {
		return fmt.Errorf("copy %s: %w", src, err)
	}

	dstHash, size, err := Hash(dst)
	if err != nil {
		return err
	}
	if size != info.Size() || dstHash != hex.EncodeToString(srcHash.Sum(nil)) {
		return fmt.Errorf("copy %s: copy does not match the source", src)
	}
	return nil
}

// WriteFile writes data to a new file at path and syncs it.
func WriteFile(path string, data []byte) error {
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
	if err != nil {
		return err
	}
	if _, err := f.Write(data); err != nil {
		f.Close()
		return err
	}
	if err := f.Sync(); err != nil {
		f.Close()
		return err
	}
	return f.Close()
}

// Exists reports whether something is at path, without following a
// symlink there.
func Exists(path string) (bool, error) {
	_, err := os.Lstat(path)
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	return err == nil, err
}
