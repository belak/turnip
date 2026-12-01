package cli

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/alecthomas/assert/v2"
)

func TestGain(t *testing.T) {
	e := newEnv(t)
	dir := e.rip(t, "a", 2, "REPLAYGAIN_REFERENCE_LOUDNESS", "89 dB")
	before := hashTree(t, dir)

	code, out, stderr := e.cmd(t, "gain", "-n", dir)
	assert.Equal(t, exitPending, code, stderr)
	assert.Contains(t, out, "ReplayGain: will measure 2 tracks (album gain)")
	assert.Equal(t, before, hashTree(t, dir))

	code, out, stderr = e.answer(t, "a\n", "gain", dir)
	assert.Equal(t, exitOK, code, stderr)
	assert.Contains(t, out, dir+": 2 files written")
	got := readTags(t, filepath.Join(dir, "01 song1.flac"))
	assert.NotZero(t, got["REPLAYGAIN_ALBUM_GAIN"])
	assert.Zero(t, got["REPLAYGAIN_REFERENCE_LOUDNESS"])
	assert.Equal(t, []string{"Song 1"}, got["TITLE"], "gain leaves the text tags alone")

	code, out, _ = e.cmd(t, "gain", dir)
	assert.Equal(t, exitOK, code)
	assert.Equal(t, dir+": up to date\n", out)

	// Track mode removes the album tags, from the cache when it can.
	assert.NoError(t, os.WriteFile(filepath.Join(dir, "turnip.toml"), []byte("mb_release = \"\"\ngain = \"track\"\n"), 0o644))
	code, out, stderr = e.answer(t, "a\n", "gain", dir)
	assert.Equal(t, exitOK, code, stderr)
	assert.Contains(t, out, "2 files written")
	assert.Zero(t, readTags(t, filepath.Join(dir, "01 song1.flac"))["REPLAYGAIN_ALBUM_GAIN"])

	// A lost cache costs a measurement and no data.
	assert.NoError(t, os.RemoveAll(filepath.Join(e.dir, "cache")))
	code, out, _ = e.cmd(t, "gain", "-n", dir)
	assert.Equal(t, exitPending, code)
	assert.Contains(t, out, "will measure 2 tracks (track gain)")
	code, _, stderr = e.answer(t, "a\n", "gain", dir)
	assert.Equal(t, exitOK, code, stderr)
	code, out, _ = e.cmd(t, "gain", dir)
	assert.Equal(t, exitOK, code, out)

	// A bad turnip.toml is reported.
	assert.NoError(t, os.WriteFile(filepath.Join(dir, "turnip.toml"), []byte("mb_release = \"\"\ngian = \"track\"\n"), 0o644))
	code, _, stderr = e.cmd(t, "gain", dir)
	assert.Equal(t, exitFailure, code)
	assert.Contains(t, stderr, `unknown key "gian"`)
}
