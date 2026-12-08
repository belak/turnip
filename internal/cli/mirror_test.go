package cli

import (
	"io/fs"
	"os"
	"path/filepath"
	"testing"

	"github.com/alecthomas/assert/v2"

	"github.com/belak/turnip/internal/crash"
	"github.com/belak/turnip/internal/fixture"
	"github.com/belak/turnip/internal/marker"
)

// mirrorEnv is an env with an album in the library and a mirror root.
func mirrorEnv(t *testing.T) (*env, string) {
	t.Helper()
	e := newEnv(t)
	libraryAlbum(t, filepath.Join(e.root, "Artist", "Album"), 2)
	mp3 := filepath.Join(e.dir, "player")
	assert.NoError(t, os.MkdirAll(mp3, 0o755))
	e.writeConfig(t, "[mirrors.default]\nroot = \""+mp3+"\"\n")
	code, out, stderr := e.cmd(t, "init", "--mirror", "default")
	assert.Equal(t, exitOK, code, stderr)
	assert.Equal(t, mp3+": marked as mirror default\n", out)
	return e, mp3
}

func TestMirror(t *testing.T) {
	e, mp3 := mirrorEnv(t)
	code, out, stderr := e.cmd(t, "mirror", "-n")
	assert.Equal(t, exitPending, code, stderr)
	assert.Contains(t, out, "ENCODE\n  01 song1.mp3 (new)\n", "the one album shows its own screen")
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

	assert.NoError(t, os.RemoveAll(mp3))
	code, _, stderr = e.cmd(t, "mirror", "-n")
	assert.Equal(t, exitFailure, code)
	assert.Contains(t, stderr, "is not a directory; is it mounted?")
	_, err := os.Stat(mp3)
	assert.True(t, os.IsNotExist(err), "an unmounted player's root is not created")
}

// TestMirrorMarker refuses a root without its marker, as an unmounted
// share leaves it, or with another mirror's.
func TestMirrorMarker(t *testing.T) {
	e, mp3 := mirrorEnv(t)
	code, out, _ := e.cmd(t, "init", "--mirror", "default")
	assert.Equal(t, exitOK, code)
	assert.Equal(t, mp3+": already marked as mirror default\n", out)

	assert.NoError(t, os.Remove(filepath.Join(mp3, marker.Mirror)))
	code, _, stderr := e.cmd(t, "mirror", "-n")
	assert.Equal(t, exitFailure, code)
	assert.Contains(t, stderr, "mirror default: no .turnip-mirror in "+mp3+"; is it mounted? (turnip init --mirror default marks a new mirror)")

	e.writeConfig(t, "[mirrors.default]\nroot = \""+mp3+"\"\n[mirrors.car]\nroot = \""+mp3+"\"\n")
	code, _, _ = e.cmd(t, "init", "--mirror", "car")
	assert.Equal(t, exitOK, code)
	code, _, stderr = e.cmd(t, "mirror", "-n")
	assert.Equal(t, exitFailure, code)
	assert.Contains(t, stderr, `is marked "car", not "default"`)
	code, _, stderr = e.cmd(t, "init", "--mirror", "default")
	assert.Equal(t, exitFailure, code)
	assert.Contains(t, stderr, `is marked "car", not "default"`)

	for _, args := range [][]string{{"init"}, {"init", "--library", "--mirror", "car"}} {
		code, _, stderr = e.cmd(t, args...)
		assert.Equal(t, exitUsage, code)
		assert.Contains(t, stderr, "init needs one of --library, --root ROOT, or --mirror NAME")
	}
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

// TestMirrorInterrupted stops a sync with ^C after its first file is in
// place: the file is complete, nothing else is left, and the next sync
// encodes only the rest.
func TestMirrorInterrupted(t *testing.T) {
	e, mp3 := mirrorEnv(t)
	libraryAlbum(t, filepath.Join(e.root, "Artist", "Other"), 2)
	code, out := e.interruptAt(t, crash.Encoded, "a\n", "mirror", "--jobs", "1")
	assert.Equal(t, exitFailure, code, out)
	assert.Contains(t, out, "turnip: interrupted")
	assert.NotContains(t, out, "not synced")
	var names []string
	err := filepath.WalkDir(mp3, func(p string, d fs.DirEntry, err error) error {
		if err == nil && p != mp3 {
			rel, _ := filepath.Rel(mp3, p)
			names = append(names, rel)
		}
		return err
	})
	assert.NoError(t, err)
	assert.Equal(t, []string{marker.Mirror, "Artist", "Artist/Album", "Artist/Album/01 song1.mp3", "Artist/Other"}, names, "no staging left")

	code, out, stderr := e.cmd(t, "mirror", "-y")
	assert.Equal(t, exitOK, code, stderr)
	assert.Contains(t, out, mp3+": 3 files encoded")
}

// TestMirrorSkipsAlbum syncs the albums it can; one it cannot is shown,
// and when nothing else changes, warned about.
func TestMirrorSkipsAlbum(t *testing.T) {
	e, mp3 := mirrorEnv(t)
	fixture.FLAC{Channels: 6, Tags: fixture.Tags("TITLE", "Wide")}.Write(t, filepath.Join(e.root, "Surround", "Album", "01.flac"))
	fixture.WriteFile(t, filepath.Join(e.root, "Surround", "Album", "turnip.toml"), []byte("mb_release = \"\"\n"))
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
