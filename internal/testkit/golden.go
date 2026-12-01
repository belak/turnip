// Package testkit holds test helpers shared by more than one package's
// tests: golden files, MusicBrainz release builders, and album builders.
// Generated audio and images are in package fixture.
package testkit

import (
	"flag"
	"os"
	"path/filepath"
	"testing"

	"github.com/alecthomas/assert/v2"
)

var update = flag.Bool("update", false, "rewrite golden files")

// Golden compares got with the file testdata/name, rewriting it first
// when the test binary runs with -update (just golden).
func Golden(t *testing.T, name, got string) {
	t.Helper()
	path := filepath.Join("testdata", name)
	if *update {
		assert.NoError(t, os.MkdirAll("testdata", 0o755))
		assert.NoError(t, os.WriteFile(path, []byte(got), 0o644))
	}
	want, err := os.ReadFile(path)
	assert.NoError(t, err)
	assert.Equal(t, string(want), got)
}
