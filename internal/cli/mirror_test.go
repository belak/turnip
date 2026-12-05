package cli

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/alecthomas/assert/v2"

	"github.com/belak/turnip/internal/crash"
	"github.com/belak/turnip/internal/fixture"
)

// mirrorEnv is an env with an album in the library and a mirror root.
func mirrorEnv(t *testing.T) (*env, string) {
	t.Helper()
	e := newEnv(t)
	writeAlbum(t, filepath.Join(e.root, "Artist", "Album"), 2)
	mp3 := filepath.Join(e.dir, "player")
	assert.NoError(t, os.MkdirAll(mp3, 0o755))
	e.writeConfig(t, "[mirrors.default]\nroot = \""+mp3+"\"\n")
	return e, mp3
}

func TestMirror(t *testing.T) {
	e, mp3 := mirrorEnv(t)
	code, out, stderr := e.cmd(t, "mirror", "-n")
	assert.Equal(t, exitPending, code, stderr)
	assert.Contains(t, squash(out), "Artist/Album: encode 2")
	assert.Contains(t, squash(out), "encode 2 files")
	assert.Contains(t, out, "1 album to change, 0 up to date")

	code, _, stderr = e.cmd(t, "mirror")
	assert.Equal(t, exitFailure, code)
	assert.Contains(t, stderr, "use -n to preview, or -y to apply")

	code, out, stderr = e.answer(t, "a\n", "mirror")
	assert.Equal(t, exitOK, code, stderr)
	assert.Contains(t, out, mp3+": 2 files encoded")
	got := readTags(t, filepath.Join(mp3, "Artist", "Album", "01 song1.mp3"))
	assert.Equal(t, []string{"Song 1"}, got["TITLE"])

	code, out, _ = e.cmd(t, "mirror")
	assert.Equal(t, exitOK, code, out)
	assert.Equal(t, mp3+": up to date\n", out)

	// -y applies without a terminal.
	assert.NoError(t, os.Remove(filepath.Join(mp3, "Artist", "Album", "02 song2.mp3")))
	code, out, stderr = e.cmd(t, "mirror", "-y")
	assert.Equal(t, exitOK, code, stderr)
	assert.Contains(t, out, mp3+": 1 file encoded")
}

func TestMirrorUsage(t *testing.T) {
	e, mp3 := mirrorEnv(t)
	code, _, stderr := e.cmd(t, "mirror", "x")
	assert.Equal(t, exitUsage, code)
	assert.Contains(t, stderr, "mirror takes no arguments")

	code, _, stderr = e.cmd(t, "mirror", "--mirror", "car")
	assert.Equal(t, exitUsage, code)
	assert.Contains(t, stderr, `no mirror "car"; the config has default`)

	assert.NoError(t, os.Remove(mp3))
	code, _, stderr = e.cmd(t, "mirror", "-n")
	assert.Equal(t, exitFailure, code)
	assert.Contains(t, stderr, "is not a directory; is it mounted?")
	_, err := os.Stat(mp3)
	assert.True(t, os.IsNotExist(err), "an unmounted player's root is not created")
}

// TestMirrorCrash kills a sync after its first file is in place; the next
// sync encodes only the other.
func TestMirrorCrash(t *testing.T) {
	e, mp3 := mirrorEnv(t)
	e.crashAt(t, crash.Encoded, "a\n", "mirror", "--jobs", "1")
	entries, err := os.ReadDir(filepath.Join(mp3, "Artist", "Album"))
	assert.NoError(t, err)
	assert.Equal(t, 2, len(entries), "one file and the staging it was killed in")

	code, out, stderr := e.cmd(t, "mirror", "-y")
	assert.Equal(t, exitOK, code, stderr)
	assert.Contains(t, out, mp3+": 1 file encoded")
	entries, err = os.ReadDir(filepath.Join(mp3, "Artist", "Album"))
	assert.NoError(t, err)
	var names []string
	for _, e := range entries {
		names = append(names, e.Name())
	}
	assert.Equal(t, []string{"01 song1.mp3", "02 song2.mp3"}, names, "the staging is cleared")
}

// TestMirrorSkipsAlbum syncs the albums it can; one it cannot is shown,
// and when nothing else changes, warned about.
func TestMirrorSkipsAlbum(t *testing.T) {
	e, mp3 := mirrorEnv(t)
	fixture.FLAC{Channels: 6, Tags: fixture.Tags("TITLE", "Wide")}.Write(t, filepath.Join(e.root, "Surround", "Album", "01.flac"))
	code, out, stderr := e.cmd(t, "mirror", "-y")
	assert.Equal(t, exitOK, code, stderr)
	assert.Contains(t, out, "error: Surround/Album: 01.flac: 6 channels; the MP3 encoder takes mono or stereo")
	assert.Contains(t, out, "1 album to change, 0 up to date, 1 skipped")
	assert.Contains(t, out, mp3+": 2 files encoded")

	code, out, _ = e.cmd(t, "mirror", "-y")
	assert.Equal(t, exitOK, code)
	assert.Contains(t, out, mp3+": up to date")
	assert.Contains(t, out, "warning: Surround/Album: 01.flac: 6 channels; the MP3 encoder takes mono or stereo; not synced")
}
