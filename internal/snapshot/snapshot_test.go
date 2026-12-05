package snapshot_test

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/alecthomas/assert/v2"

	"github.com/belak/turnip/internal/cache"
	"github.com/belak/turnip/internal/fixture"
	"github.com/belak/turnip/internal/inspect"
	"github.com/belak/turnip/internal/snapshot"
)

func TestSnapshot(t *testing.T) {
	dir := t.TempDir()
	fixture.WriteFile(t, filepath.Join(dir, "a", "01.flac"), []byte("one"))
	fixture.WriteFile(t, filepath.Join(dir, "a", inspect.TempPrefix+"x", "01.flac"), []byte("staged"))
	a, missing := filepath.Join(dir, "a"), filepath.Join(dir, "missing")

	snap, err := snapshot.Take(a, missing)
	assert.NoError(t, err)
	assert.Equal(t, 2, len(snap))
	assert.Equal(t, 1, len(snap[0]), "staging is left out")
	assert.Equal(t, 0, len(snap[1]))

	s := snapshot.Store{Cache: cache.Cache{Dir: t.TempDir()}, Dir: "test", Settings: "one"}
	_, ok, err := s.Get("a")
	assert.NoError(t, err)
	assert.False(t, ok)
	assert.NoError(t, s.Put("a", snap))
	got, ok, err := s.Get("a")
	assert.NoError(t, err)
	assert.True(t, ok)
	assert.True(t, got.Equal(snap))

	other := s
	other.Settings = "two"
	_, ok, err = other.Get("a")
	assert.NoError(t, err)
	assert.False(t, ok, "other settings have no snapshot")

	// A write that puts the old mtime back still shows, by its ctime.
	path := filepath.Join(a, "01.flac")
	info, err := os.Stat(path)
	assert.NoError(t, err)
	time.Sleep(10 * time.Millisecond)
	assert.NoError(t, os.WriteFile(path, []byte("uno"), 0o644))
	assert.NoError(t, os.Chtimes(path, info.ModTime(), info.ModTime()))
	now, err := snapshot.Take(a, missing)
	assert.NoError(t, err)
	assert.False(t, now.Equal(snap))
}
