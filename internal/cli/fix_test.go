package cli

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/alecthomas/assert/v2"

	"github.com/belak/turnip/internal/crash"
	"github.com/belak/turnip/internal/fixture"
	"github.com/belak/turnip/internal/tags"
	"github.com/belak/turnip/internal/testkit"
)

func TestFix(t *testing.T) {
	e := newEnv(t)
	srv := newMBServer(t)
	srv.add(testkit.Release(1, testkit.ReleaseOpts{Tracks: 2, Titles: []string{"So What", "Blue in Green"}}))
	srv.cover(testkit.MBID(1), fixture.JPEG(t, 1200, 1200))
	dir := e.rip(t, "a", 2, "MUSICBRAINZ_ALBUMID", testkit.MBID(1), "COMMENT", "rip")
	fixture.WriteFile(t, filepath.Join(dir, "rip.log"), []byte("log"))
	target := filepath.Join(e.root, "Artist", "Album (2000)")

	code, out, stderr := e.cmd(t, "fix", "-n", dir)
	assert.Equal(t, exitPending, code, stderr)
	for _, want := range []string{
		dir + "/  →  " + target + "/",
		"01 song1.flac → 01. So What.flac",
		"TITLE Song 1 → So What MB",
		"COMMENT rip removed",
		"turnip.toml: will be created",
		"art: cover.jpg from the Cover Art Archive, 1200×1200 JPEG, will be written; embedded in 2 files",
		"ReplayGain: will measure 2 tracks (album gain)",
	} {
		assert.Contains(t, squash(out), squash(want))
	}

	code, out, stderr = e.answer(t, "a\n", "fix", dir)
	assert.Equal(t, exitOK, code, stderr)
	assert.Contains(t, out, "turnip.toml written, 2 files written")
	assert.Contains(t, out, "moved to "+target+"/")
	f, err := tags.Read(filepath.Join(target, "02. Blue in Green.flac"))
	assert.NoError(t, err)
	assert.Equal(t, []string{"Blue in Green"}, f.Tags["TITLE"])
	assert.NotZero(t, f.Tags["REPLAYGAIN_ALBUM_GAIN"])
	assert.Equal(t, 1, len(f.Images))
	for _, name := range []string{"cover.jpg", "turnip.toml", "rip.log"} {
		_, err := os.Stat(filepath.Join(target, name))
		assert.NoError(t, err, name)
	}

	code, out, _ = e.cmd(t, "fix", target)
	assert.Equal(t, exitOK, code)
	assert.Equal(t, target+": up to date\n", out)
	for _, tool := range []string{"tag", "art", "gain", "rename"} {
		code, out, _ = e.cmd(t, tool, target)
		assert.Equal(t, exitOK, code, tool)
		assert.Equal(t, target+": up to date\n", out, tool)
	}
}

func TestFixEditGainMode(t *testing.T) {
	e := newEnv(t)
	dir := e.rip(t, "a", 2)
	editor(t, replace(`mb_release = ""`, "mb_release = \"\"\ngain = \"track\""))
	code, out, stderr := e.answer(t, "e\na\n", "fix", "--local", dir)
	assert.Equal(t, exitOK, code, stderr)
	assert.Contains(t, out, "ReplayGain: will measure 2 tracks (track gain)")
	target := filepath.Join(e.root, "Artist", "Album (2000)")
	got := readTags(t, filepath.Join(target, "01. Song 1.flac"))
	assert.NotZero(t, got["REPLAYGAIN_TRACK_GAIN"])
	assert.Zero(t, got["REPLAYGAIN_ALBUM_GAIN"])
	assert.Contains(t, readFile(t, filepath.Join(target, "turnip.toml")), `gain = "track"`)
}

// TestFixCrash kills fix after the files are written but before the
// rename; the next run only renames.
func TestFixCrash(t *testing.T) {
	e := newEnv(t)
	dir := e.rip(t, "a", 2)
	e.crashAt(t, crash.ContentRenamed, "a\n", "fix", "--local", dir)
	code, _, stderr := e.cmd(t, "fix", "-n", dir)
	assert.Equal(t, exitPending, code, stderr)
	code, out, stderr := e.answer(t, "a\n", "fix", dir)
	assert.Equal(t, exitOK, code, stderr)
	target := filepath.Join(e.root, "Artist", "Album (2000)")
	assert.Contains(t, out, "moved to "+target)
	code, out, _ = e.cmd(t, "fix", target)
	assert.Equal(t, exitOK, code)
	assert.Equal(t, target+": up to date\n", out)
}

// TestFixPregap fixes a rip that holds a release's hidden track 0 as its
// own file.
func TestFixPregap(t *testing.T) {
	e := newEnv(t)
	srv := newMBServer(t)
	srv.add(testkit.Release(1, testkit.ReleaseOpts{Tracks: 2, Pregap: true}))
	dir := e.rip(t, "a", 2)
	fixture.FLAC{Tags: fixture.Tags("TITLE", "hidden", "TRACKNUMBER", "0"), Tone: 900}.Write(t, filepath.Join(dir, "00 hidden.flac"))

	code, out, stderr := e.answer(t, "a\n", "fix", "--release", testkit.MBID(1), dir)
	assert.Equal(t, exitOK, code, stderr)
	assert.Contains(t, squash(out), "0 00 hidden.flac → 00. Hidden.flac")
	target := filepath.Join(e.root, "Artist", "Album (2000)")
	got := readTags(t, filepath.Join(target, "00. Hidden.flac"))
	assert.Equal(t, []string{"0"}, got["TRACKNUMBER"])
	assert.Equal(t, []string{"2"}, got["TRACKTOTAL"], "MusicBrainz does not count the pregap track")
	assert.Equal(t, []string{"rt-1-0"}, got["MUSICBRAINZ_RELEASETRACKID"])
	assert.Contains(t, readFile(t, filepath.Join(target, "turnip.toml")), "]   # 0. Hidden\n")

	code, out, _ = e.cmd(t, "fix", target)
	assert.Equal(t, exitOK, code)
	assert.Equal(t, target+": up to date\n", out)
}
