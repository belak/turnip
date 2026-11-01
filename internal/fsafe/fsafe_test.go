package fsafe

import (
	"errors"
	"os"
	"path/filepath"
	"syscall"
	"testing"

	"github.com/alecthomas/assert/v2"
)

func newRoot(t *testing.T) Root {
	t.Helper()
	r, err := NewRoot(t.TempDir())
	assert.NoError(t, err)
	return r
}

func write(t *testing.T, path, content string) {
	t.Helper()
	assert.NoError(t, os.MkdirAll(filepath.Dir(path), 0o755))
	assert.NoError(t, os.WriteFile(path, []byte(content), 0o644))
}

func TestAbs(t *testing.T) {
	r := newRoot(t)
	outside := t.TempDir()
	assert.NoError(t, os.MkdirAll(filepath.Join(r.Path, "Artist"), 0o755))
	assert.NoError(t, os.Symlink(outside, filepath.Join(r.Path, "Linked")))
	assert.NoError(t, os.Symlink(filepath.Join(outside, "f"), filepath.Join(r.Path, "Artist", "file.flac")))

	tests := []struct {
		rel     string
		wantErr string
	}{
		{rel: "Artist/Album (2000)/01. Song.flac"},
		{rel: "New/Dir/x.flac"},
		{rel: "", wantErr: "not a relative path"},
		{rel: "/etc/passwd", wantErr: "not a relative path"},
		{rel: "../escape.flac", wantErr: `invalid component ".."`},
		{rel: "Artist/./x.flac", wantErr: `invalid component "."`},
		{rel: "Artist//x.flac", wantErr: `invalid component ""`},
		{rel: ".turnip/root.toml", wantErr: "inside .turnip"},
		{rel: "Linked/Album/01.flac", wantErr: "symlink at"},
		{rel: "Artist/file.flac", wantErr: "symlink at"},
	}
	for _, tt := range tests {
		t.Run(tt.rel, func(t *testing.T) {
			got, err := r.Abs(tt.rel)
			if tt.wantErr != "" {
				assert.Error(t, err)
				assert.Contains(t, err.Error(), tt.wantErr)
				return
			}
			assert.NoError(t, err)
			assert.Equal(t, filepath.Join(r.Path, tt.rel), got)
		})
	}
}

func TestRel(t *testing.T) {
	r := newRoot(t)
	rel, ok := r.Rel(filepath.Join(r.Path, "a", "b"))
	assert.True(t, ok)
	assert.Equal(t, filepath.Join("a", "b"), rel)
	_, ok = r.Rel(r.Path)
	assert.False(t, ok)
	_, ok = r.Rel(r.Path + "2/x")
	assert.False(t, ok)
}

func TestStaging(t *testing.T) {
	r := newRoot(t)
	marker := filepath.Join(r.Path, ".turnip", "root.toml")
	write(t, marker, "id")
	album := filepath.Join(r.Path, "Artist", "01.flac")
	write(t, album, "audio")

	dir, err := r.Stage()
	assert.NoError(t, err)
	write(t, filepath.Join(dir, "partial.flac"), "x")
	write(t, filepath.Join(r.StagingDir(), "loose"), "y")

	assert.NoError(t, r.ClearStaging())
	entries, err := os.ReadDir(r.StagingDir())
	assert.NoError(t, err)
	assert.Equal(t, 0, len(entries))
	for _, keep := range []string{marker, album} {
		_, err := os.Stat(keep)
		assert.NoError(t, err)
	}

	// No staging directory yet is fine.
	assert.NoError(t, newRoot(t).ClearStaging())
}

func TestRemoveEmptyDirs(t *testing.T) {
	r := newRoot(t)
	assert.NoError(t, os.MkdirAll(filepath.Join(r.Path, "A", "B", "C"), 0o755))
	write(t, filepath.Join(r.Path, "A", "keep.txt"), "x")

	assert.NoError(t, r.RemoveEmptyDirs(filepath.Join("A", "B", "C")))
	_, err := os.Stat(filepath.Join(r.Path, "A", "B"))
	assert.True(t, os.IsNotExist(err))
	_, err = os.Stat(filepath.Join(r.Path, "A", "keep.txt"))
	assert.NoError(t, err)

	// Up to but not including the root.
	assert.NoError(t, os.MkdirAll(filepath.Join(r.Path, "X", "Y"), 0o755))
	assert.NoError(t, r.RemoveEmptyDirs(filepath.Join("X", "Y")))
	_, err = os.Stat(r.Path)
	assert.NoError(t, err)
	_, err = os.Stat(filepath.Join(r.Path, "X"))
	assert.True(t, os.IsNotExist(err))
}

func TestCopy(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join(dir, "src")
	write(t, src, "content")
	assert.NoError(t, os.Chmod(src, 0o640))
	dst := filepath.Join(dir, "dst")
	assert.NoError(t, Copy(src, dst))
	data, err := os.ReadFile(dst)
	assert.NoError(t, err)
	assert.Equal(t, "content", string(data))
	info, err := os.Stat(dst)
	assert.NoError(t, err)
	assert.Equal(t, os.FileMode(0o640), info.Mode().Perm())

	// Never clobbers.
	assert.Error(t, Copy(src, dst))

	h1, n, err := Hash(src)
	assert.NoError(t, err)
	assert.Equal(t, int64(7), n)
	assert.Equal(t, HashBytes([]byte("content")), h1)
}

func TestStagingRefusesSymlinks(t *testing.T) {
	outside := t.TempDir()
	tests := []struct {
		name string
		link func(t *testing.T, r Root) string // returns a file that must survive
	}{
		{name: "staging links inside the root", link: func(t *testing.T, r Root) string {
			album := filepath.Join(r.Path, "Artist", "Album")
			write(t, filepath.Join(album, "01.flac"), "audio")
			assert.NoError(t, os.MkdirAll(filepath.Join(r.Path, ".turnip"), 0o755))
			assert.NoError(t, os.Symlink(album, r.StagingDir()))
			return filepath.Join(album, "01.flac")
		}},
		{name: "staging links outside the root", link: func(t *testing.T, r Root) string {
			write(t, filepath.Join(outside, "keep"), "x")
			assert.NoError(t, os.MkdirAll(filepath.Join(r.Path, ".turnip"), 0o755))
			assert.NoError(t, os.Symlink(outside, r.StagingDir()))
			return filepath.Join(outside, "keep")
		}},
		{name: "state directory is a link", link: func(t *testing.T, r Root) string {
			other := t.TempDir()
			write(t, filepath.Join(other, "staging", "keep"), "x")
			assert.NoError(t, os.Symlink(other, filepath.Join(r.Path, ".turnip")))
			return filepath.Join(other, "staging", "keep")
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := newRoot(t)
			keep := tt.link(t, r)
			clearErr := r.ClearStaging()
			_, err := os.Stat(keep)
			assert.NoError(t, err, "file behind the link was deleted")
			assert.Error(t, clearErr)
			assert.Contains(t, clearErr.Error(), "symlink")
			_, err = r.Stage()
			assert.Error(t, err)
		})
	}
}

func TestPublish(t *testing.T) {
	tests := map[string]func(src, dst string) error{
		"no-replace rename": platformRenameNoReplace,
		"unsupported":       func(string, string) error { return errNoReplaceUnsupported },
	}
	for name, rename := range tests {
		t.Run(name, func(t *testing.T) {
			old := renameNoReplace
			renameNoReplace = rename
			t.Cleanup(func() { renameNoReplace = old })

			dir := t.TempDir()
			src, dst := filepath.Join(dir, "src"), filepath.Join(dir, "dst")
			write(t, src, "new")
			write(t, dst, "someone else's")
			err := Publish(src, dst)
			assert.IsError(t, err, ErrExists)
			data, _ := os.ReadFile(dst)
			assert.Equal(t, "someone else's", string(data))

			assert.NoError(t, os.Remove(dst))
			assert.NoError(t, Publish(src, dst))
			data, _ = os.ReadFile(dst)
			assert.Equal(t, "new", string(data))
			_, err = os.Lstat(src)
			assert.True(t, os.IsNotExist(err))
			info, err := os.Lstat(dst)
			assert.NoError(t, err)
			assert.Equal(t, uint64(1), uint64(info.Sys().(*syscall.Stat_t).Nlink), "no extra hard link")
		})
	}
}

// A rename that reports an error after it happened, as NFS can, is taken
// as done.
func TestPublishAmbiguousError(t *testing.T) {
	old := renameNoReplace
	renameNoReplace = func(src, dst string) error {
		if err := os.Rename(src, dst); err != nil {
			return err
		}
		return errors.New("timed out")
	}
	t.Cleanup(func() { renameNoReplace = old })

	dir := t.TempDir()
	src, dst := filepath.Join(dir, "src"), filepath.Join(dir, "dst")
	write(t, src, "new")
	assert.NoError(t, Publish(src, dst))

	// It still fails when the rename did not happen.
	write(t, src, "again")
	renameNoReplace = func(string, string) error { return errors.New("timed out") }
	assert.Error(t, Publish(src, filepath.Join(dir, "other")))
}
