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
		"01 song1.flac -> 01. So What.flac",
		"TITLE: Song 1 -> So What\n",
		"also removed: COMMENT",
		"ART\n  source: the Cover Art Archive, 1200x1200 JPEG\n  target: cover.jpg\n  embedded: 1024x1024 JPEG, in 2 files\n",
		"STEPS\n" +
			"  measure  replaygain for 2 tracks (album)\n" +
			"  write    cover.jpg\n" +
			"  write    2 files: tags, ids, cover, replaygain\n" +
			"  encode   2 files with flac -8\n" +
			"           each replaced only if smaller\n" +
			"  rename   2 files\n" +
			"  move     album to " + target + "/\n" +
			"           with: rip.log\n",
	} {
		assert.Contains(t, squash(out), squash(want))
	}

	code, out, stderr = e.answer(t, "a\n", "fix", dir)
	assert.Equal(t, exitOK, code, stderr)
	// On a terminal each step updates in place, then ends as a ok line.
	assert.Contains(t, stderr, "\r\x1b[K[ .... ]  write    1/2  01 song1.flac")
	for _, step := range []string{"[ OK ] measure replaygain for 2 tracks", "[ OK ] write cover.jpg", "[ OK ] write 2 files",
		"[ OK ] encode 2 files with flac -8", "[ OK ] rename 2 files", "[ OK ] move album"} {
		assert.Contains(t, squash(stderr), step+"\n")
	}
	assert.Contains(t, out, ": 2 files written")
	assert.NotContains(t, out, "turnip.toml")
	assert.Contains(t, out, "moved to "+target+"/")
	f, err := tags.Read(filepath.Join(target, "02. Blue in Green.flac"))
	assert.NoError(t, err)
	assert.Equal(t, []string{"Blue in Green"}, f.Tags["TITLE"])
	assert.NotZero(t, f.Tags["REPLAYGAIN_ALBUM_GAIN"])
	assert.Equal(t, 1, len(f.Images))
	for _, name := range []string{"cover.jpg", "rip.log"} {
		_, err := os.Stat(filepath.Join(target, name))
		assert.NoError(t, err, name)
	}

	code, out, _ = e.cmd(t, "fix", target)
	assert.Equal(t, exitOK, code)
	assert.Equal(t, target+": up to date\n", out)
	for _, tool := range []string{"tag", "art", "gain", "rename", "compress"} {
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
	assert.Contains(t, out, "measure  replaygain for 2 tracks (track)")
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
