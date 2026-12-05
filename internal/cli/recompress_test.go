package cli

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/alecthomas/assert/v2"

	"github.com/belak/turnip/internal/flac"
)

func TestRecompress(t *testing.T) {
	e := newEnv(t)
	dir := e.rip(t, "a", 2)
	// The rip at -0, which -8 makes smaller.
	for _, name := range []string{"01 song1.flac", "02 song2.flac"} {
		path := filepath.Join(dir, name)
		assert.NoError(t, flac.Helper{}.Encode(context.Background(), path, path+".tmp", []string{"-0"}))
		assert.NoError(t, os.Rename(path+".tmp", path))
	}
	before := readTags(t, filepath.Join(dir, "01 song1.flac"))

	code, out, stderr := e.cmd(t, "recompress", "-n", dir)
	assert.Equal(t, exitPending, code, stderr)
	assert.Contains(t, out, "encode   2 files with flac -8")

	code, _, stderr = e.cmd(t, "recompress", dir)
	assert.Equal(t, exitFailure, code)
	assert.Contains(t, stderr, "use -n to preview, or -y to apply")

	code, out, stderr = e.cmd(t, "recompress", "-y", dir)
	assert.Equal(t, exitOK, code, stderr)
	assert.Contains(t, out, dir+": 2 files checked, 2 replaced, ")
	assert.Equal(t, before, readTags(t, filepath.Join(dir, "01 song1.flac")))

	code, out, _ = e.cmd(t, "recompress", dir)
	assert.Equal(t, exitOK, code, out)
	assert.Equal(t, dir+": up to date\n", out)
}
