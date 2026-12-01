package fsafe

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/alecthomas/assert/v2"
)

func write(t *testing.T, path, content string) {
	t.Helper()
	assert.NoError(t, os.MkdirAll(filepath.Dir(path), 0o755))
	assert.NoError(t, os.WriteFile(path, []byte(content), 0o644))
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
	assert.Equal(t, "ed7002b439e9ac845f22357d822bac1444730fbdb6016d3ec9432297b9ec9f73", h1)
}

func TestPublish(t *testing.T) {
	for name, publish := range map[string]func(string, string) error{"rename": Publish, "link": publishByLink} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			src, dst := filepath.Join(dir, "src"), filepath.Join(dir, "dst")
			write(t, src, "new")
			write(t, dst, "someone else's")
			err := publish(src, dst)
			assert.IsError(t, err, ErrExists)
			data, _ := os.ReadFile(dst)
			assert.Equal(t, "someone else's", string(data))

			assert.NoError(t, os.Remove(dst))
			assert.NoError(t, publish(src, dst))
			data, _ = os.ReadFile(dst)
			assert.Equal(t, "new", string(data))
			_, err = os.Lstat(src)
			assert.True(t, os.IsNotExist(err))
		})
	}

	// A crash between link and remove leaves two names; Linked sees it.
	dir := t.TempDir()
	src, dst := filepath.Join(dir, "a"), filepath.Join(dir, "b")
	write(t, src, "x")
	assert.NoError(t, os.Link(src, dst))
	same, extra, err := Linked(src, dst)
	assert.NoError(t, err)
	assert.True(t, same && extra)
	single := filepath.Join(dir, "c")
	write(t, single, "y")
	same, extra, err = Linked(single, single)
	assert.NoError(t, err)
	assert.True(t, same && !extra)
}
