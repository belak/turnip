package cli

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/alecthomas/assert/v2"

	"github.com/belak/turnip/internal/art"
	"github.com/belak/turnip/internal/crash"
	"github.com/belak/turnip/internal/db"
	"github.com/belak/turnip/internal/fixture"
	"github.com/belak/turnip/internal/mp3"
	"github.com/belak/turnip/internal/tags"
)

// withMirror adds a mirror root named name to the config, with extra keys
// in its table, and returns the root.
func (e *env) withMirror(t *testing.T, name, extra string) string {
	t.Helper()
	root := filepath.Join(e.dir, name)
	assert.NoError(t, os.MkdirAll(root, 0o755))
	real, err := filepath.EvalSymlinks(root)
	assert.NoError(t, err)
	e.writeConfig(t, "[mirrors."+name+"]\nroot = \""+real+"\"\n"+extra)
	return real
}

func readMirror(t *testing.T, root, rel string) *tags.File {
	t.Helper()
	f, err := tags.Read(filepath.Join(root, rel))
	assert.NoError(t, err)
	return f
}

const mp3Path = "Artist/Album (2000)/01. Song 1.mp3"

func TestMirrorMP3(t *testing.T) {
	e := newEnv(t)
	root := e.withMirror(t, "mp3", "")
	e.local(t, "Artist/Album (2000)", 2, "GENRE", "Jazz")
	fixture.WriteJPEG(t, filepath.Join(e.master, "Artist/Album (2000)/cover.jpg"), 800, 800)
	fixture.WriteFile(t, filepath.Join(root, "stray.txt"), []byte("x"))

	code, stdout, stderr := e.cmd(t, "mirror")
	assert.Equal(t, exitOK, code, "stdout: %s\nstderr: %s", stdout, stderr)
	assert.Contains(t, stdout, "mp3  "+root+"  3 to encode, 1 to delete, 1 album to measure")

	code, stdout, stderr = e.answer(t, "v\na\n", "mirror", "mp3")
	assert.Equal(t, exitOK, code, "stdout: %s\nstderr: %s", stdout, stderr)
	for _, want := range []string{
		"mirror mp3  →  " + root,
		"encode  3 files in 1 album",
		"delete  1 file",
		"measure ReplayGain for 1 album",
		"stray.txt  (not from the library)",
		"encode  " + mp3Path + "  (new)",
	} {
		assert.Contains(t, stdout, want)
	}
	assert.Contains(t, stderr, "[a] apply  [v] show every file  [q] quit")
	_, err := os.Stat(filepath.Join(root, "stray.txt"))
	assert.True(t, os.IsNotExist(err))

	f := readMirror(t, root, mp3Path)
	assert.Equal(t, []string{"Song 1"}, f.Tags["TITLE"])
	assert.Equal(t, []string{"Jazz"}, f.Tags["GENRE"])
	assert.Equal(t, 1, len(f.Tags["REPLAYGAIN_ALBUM_GAIN"]))
	info, err := art.Inspect(f.Front)
	assert.NoError(t, err)
	assert.Equal(t, 512, info.Width)
	cover, err := os.ReadFile(filepath.Join(root, "Artist/Album (2000)/cover.jpg"))
	assert.NoError(t, err)
	assert.Equal(t, f.Front, cover)
	frames, err := mp3.FrameHash(filepath.Join(root, mp3Path))
	assert.NoError(t, err)

	code, stdout, _ = e.cmd(t, "mirror")
	assert.Equal(t, exitOK, code)
	assert.Contains(t, stdout, "up to date")

	// A tag change retags and moves, keeping the audio.
	editor(t, replace(`"Album"`, `"Renamed"`))
	code, _, stderr = e.answer(t, "a\n", "edit", filepath.Join(e.master, "Artist/Album (2000)"))
	assert.Equal(t, exitOK, code, stderr)
	code, stdout, stderr = e.answer(t, "a\n", "mirror", "mp3")
	assert.Equal(t, exitOK, code, "stdout: %s\nstderr: %s", stdout, stderr)
	assert.Contains(t, stdout, "retag   2 files in 1 album")
	assert.Contains(t, stdout, "move    3 files in 1 album")
	moved := "Artist/Renamed (2000)/01. Song 1.mp3"
	assert.Equal(t, []string{"Renamed"}, readMirror(t, root, moved).Tags["ALBUM"])
	after, err := mp3.FrameHash(filepath.Join(root, moved))
	assert.NoError(t, err)
	assert.Equal(t, frames, after)
	_, err = os.Stat(filepath.Join(root, "Artist/Album (2000)"))
	assert.True(t, os.IsNotExist(err), "the old directory is removed")

	// A file edited outside turnip is retagged back.
	g := readMirror(t, root, moved)
	g.Tags["TITLE"] = []string{"Edited"}
	assert.NoError(t, tags.Write(filepath.Join(root, moved), g.Tags, g.Front))
	code, stdout, _ = e.answer(t, "a\n", "mirror", "mp3")
	assert.Equal(t, exitOK, code)
	assert.Contains(t, stdout, "retag   1 file in 1 album")
	assert.Equal(t, []string{"Song 1"}, readMirror(t, root, moved).Tags["TITLE"])
}

func TestMirrorDeletes(t *testing.T) {
	e := newEnv(t)
	root := e.withMirror(t, "mp3", "exclude = [\"Other/**\"]\n")
	e.local(t, "Artist/Album (2000)", 1)
	e.local(t, "Other/Album (2000)", 1, "ALBUMARTIST", "Other")
	code, _, stderr := e.answer(t, "a\n", "mirror", "mp3")
	assert.Equal(t, exitOK, code, stderr)
	assert.True(t, fileExists(root, mp3Path))
	assert.False(t, fileExists(root, "Other"), "excluded")

	// An album removed from the library is deleted from the mirror.
	assert.NoError(t, os.RemoveAll(filepath.Join(e.master, "Artist")))
	code, _, stderr = e.answer(t, "a\n", "fix")
	assert.Equal(t, exitOK, code, stderr)
	code, stdout, stderr := e.answer(t, "a\n", "mirror", "mp3")
	assert.Equal(t, exitOK, code, "stdout: %s\nstderr: %s", stdout, stderr)
	assert.Contains(t, stdout, "Artist/Album (2000)/  (1 file, left the library)")
	assert.False(t, fileExists(root, "Artist"))

	// Widening the filter brings the other album in; narrowing removes it.
	e.writeConfig(t, "[mirrors.mp3]\nroot = \""+root+"\"\n")
	code, _, _ = e.answer(t, "a\n", "mirror", "mp3")
	assert.Equal(t, exitOK, code)
	assert.True(t, fileExists(root, "Other/Album (2000)/01. Song 1.mp3"))
	e.writeConfig(t, "[mirrors.mp3]\nroot = \""+root+"\"\ninclude = [\"Artist/**\"]\n")
	code, stdout, _ = e.answer(t, "a\n", "mirror", "mp3")
	assert.Equal(t, exitOK, code)
	assert.Contains(t, stdout, "(1 file, left the filter)")
	assert.False(t, fileExists(root, "Other"))
}

// mirrorAlbumWithCover mirrors a two-track album with a cover and returns
// the mirror root and the album's mirror files.
func mirrorAlbumWithCover(t *testing.T, e *env) (string, []string) {
	t.Helper()
	root := e.withMirror(t, "mp3", "")
	e.local(t, "Artist/Album (2000)", 2)
	fixture.WriteJPEG(t, filepath.Join(e.master, "Artist/Album (2000)/cover.jpg"), 800, 800)
	code, stdout, stderr := e.answer(t, "a\n", "mirror", "mp3")
	assert.Equal(t, exitOK, code, "stdout: %s\nstderr: %s", stdout, stderr)
	files := []string{mp3Path, "Artist/Album (2000)/02. Song 2.mp3", "Artist/Album (2000)/cover.jpg"}
	for _, f := range files {
		assert.True(t, fileExists(root, f), f)
	}
	return root, files
}

func TestMirrorErroredAlbumKeepsFiles(t *testing.T) {
	e := newEnv(t)
	root, files := mirrorAlbumWithCover(t, e)

	// A master track away from its recorded path is an error; the album's
	// mirror files stay, cover included.
	master := filepath.Join(e.master, "Artist/Album (2000)/01 song1.flac")
	assert.NoError(t, os.Rename(master, filepath.Join(e.dir, "moved.flac")))
	code, stdout, _ := e.cmd(t, "mirror", "-n", "mp3")
	assert.Equal(t, exitFailure, code, stdout)
	assert.Contains(t, stdout, "master file missing")
	assert.NotContains(t, stdout, "delete")

	code, stdout, stderr := e.answer(t, "a\n", "mirror", "mp3")
	assert.Equal(t, exitFailure, code, "stdout: %s\nstderr: %s", stdout, stderr)
	for _, f := range files {
		assert.True(t, fileExists(root, f), f)
	}
}

func TestMirrorSkippedAlbumKeepsFiles(t *testing.T) {
	e := newEnv(t)
	root, files := mirrorAlbumWithCover(t, e)

	// A format the MP3 encoder does not take leaves the album out; its
	// mirror files stay.
	d, err := db.Open(context.Background(), filepath.Join(e.dir, "data", "turnip", "turnip.db"))
	assert.NoError(t, err)
	_, err = d.Exec("UPDATE tracks SET sample_rate = 96000")
	assert.NoError(t, err)
	assert.NoError(t, d.Close())

	code, stdout, stderr := e.answer(t, "a\n", "mirror", "mp3")
	assert.Equal(t, exitOK, code, "stdout: %s\nstderr: %s", stdout, stderr)
	assert.Contains(t, stdout, "unsupported audio format")
	assert.NotContains(t, stdout, "delete")
	for _, f := range files {
		assert.True(t, fileExists(root, f), f)
	}
}

func TestMirrorRemovedAlbumDeletesFiles(t *testing.T) {
	e := newEnv(t)
	root, _ := mirrorAlbumWithCover(t, e)

	assert.NoError(t, os.RemoveAll(filepath.Join(e.master, "Artist")))
	code, _, stderr := e.answer(t, "a\n", "fix")
	assert.Equal(t, exitOK, code, stderr)
	code, stdout, stderr := e.answer(t, "a\n", "mirror", "mp3")
	assert.Equal(t, exitOK, code, "stdout: %s\nstderr: %s", stdout, stderr)
	assert.Contains(t, stdout, "Artist/Album (2000)/  (3 files, left the library)")
	assert.False(t, fileExists(root, "Artist"))
}

func fileExists(root, rel string) bool {
	_, err := os.Lstat(filepath.Join(root, rel))
	return err == nil
}

func TestMirrorFLAC(t *testing.T) {
	e := newEnv(t)
	root := e.withMirror(t, "car", "format = \"flac\"\nart = [\"embedded\"]\nart_max = 300\n")
	e.local(t, "Artist/Album (2000)", 1, "COMMENT", "dropped")
	fixture.WriteJPEG(t, filepath.Join(e.master, "Artist/Album (2000)/cover.jpg"), 800, 800)
	code, stdout, stderr := e.answer(t, "a\n", "mirror", "car")
	assert.Equal(t, exitOK, code, "stdout: %s\nstderr: %s", stdout, stderr)
	f := readMirror(t, root, "Artist/Album (2000)/01. Song 1.flac")
	assert.Zero(t, f.Tags["COMMENT"])
	info, err := art.Inspect(f.Front)
	assert.NoError(t, err)
	assert.Equal(t, 300, info.Width)
	assert.False(t, fileExists(root, "Artist/Album (2000)/cover.jpg"), "cover is off")
}

func TestMirrorNeedsTerminal(t *testing.T) {
	e := newEnv(t)
	e.withMirror(t, "mp3", "")
	e.local(t, "Artist/Album (2000)", 1)
	code, _, stderr := e.cmd(t, "mirror", "mp3")
	assert.Equal(t, exitUsage, code)
	assert.Contains(t, stderr, "not a terminal")
	code, stdout, _ := e.cmd(t, "mirror", "-n", "mp3")
	assert.Equal(t, exitOK, code)
	assert.Contains(t, stdout, "encode  1 file in 1 album")
	code, _, stderr = e.cmd(t, "mirror", "-n", "nope")
	assert.Equal(t, exitUsage, code)
	assert.Contains(t, stderr, `no mirror "nope"`)
}

func TestMirrorCrashResumes(t *testing.T) {
	e := newEnv(t)
	root := e.withMirror(t, "mp3", "")
	e.local(t, "Artist/Album (2000)", 2)
	e.crashAt(t, crash.OutputPublished, "a\n", "mirror", "mp3")

	code, stdout, stderr := e.answer(t, "a\n", "mirror", "mp3")
	assert.Equal(t, exitOK, code, "stdout: %s\nstderr: %s", stdout, stderr)
	assert.NotContains(t, stdout, "not from the library", "the published file is the mirror's own")
	assert.True(t, fileExists(root, mp3Path))
	assert.True(t, fileExists(root, "Artist/Album (2000)/02. Song 2.mp3"))
	code, stdout, _ = e.cmd(t, "mirror")
	assert.Equal(t, exitOK, code)
	assert.Contains(t, stdout, "up to date")
}
