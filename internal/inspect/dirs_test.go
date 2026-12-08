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
	for _, p := range []string{
		"01.flac", "turnip.toml",
		// Scans/ is walked between the album's files.
		"A/B/01.flac", "A/B/Scans/back.jpg", "A/B/turnip.toml",
		"A/B/CD2/01.flac", "A/notes.txt",
		".turnip-staging/x/01.flac", ".turnip-staging/x/turnip.toml",
		"C/.hidden/01.flac", "D/01.FLAC", "D/turnip.toml", "E/turnip.toml",
	} {
		fixture.WriteFile(t, filepath.Join(root, p), nil)
	}
	albums, untracked, err := inspect.Albums(root)
	assert.NoError(t, err)
	assert.Equal(t, []string{"A/B", "D"}, albums, "the root itself and hidden directories are left out")
	assert.Equal(t, []string{"A/B/CD2"}, untracked, "audio without turnip.toml")
}
