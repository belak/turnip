package cli

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/alecthomas/assert/v2"
)

// TestBadIntent reports a turnip.toml that does not parse, whichever
// command reads it. What counts as bad is the intent package's.
func TestBadIntent(t *testing.T) {
	e := newEnv(t)
	dir := e.rip(t, "a", 1)
	assert.NoError(t, os.WriteFile(filepath.Join(dir, "turnip.toml"), []byte("mb_release = \"\"\ngian = \"track\"\n"), 0o644))
	for _, cmd := range []string{"tag", "gain", "art", "fix"} {
		code, _, stderr := e.cmd(t, cmd, "-n", dir)
		assert.Equal(t, exitFailure, code, cmd)
		assert.Contains(t, stderr, `unknown key "gian"`, cmd)
	}
}
