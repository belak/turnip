package inspect_test

import (
	"path/filepath"
	"testing"

	"github.com/alecthomas/assert/v2"

	"github.com/belak/turnip/internal/fixture"
	"github.com/belak/turnip/internal/inspect"
)

func TestAlbums(t *testing.T) {
	root := t.TempDir()
	for _, p := range []string{"01.flac", "A/B/01.flac", "A/B/cover.jpg", "A/B/CD2/01.flac", "A/notes.txt", ".turnip-staging/x/01.flac", "C/.hidden/01.flac", "D/01.FLAC"} {
		fixture.WriteFile(t, filepath.Join(root, p), nil)
	}
	got, err := inspect.Albums(root)
	assert.NoError(t, err)
	assert.Equal(t, []string{"A/B", "A/B/CD2", "D"}, got, "the root itself and hidden directories are left out")
}
