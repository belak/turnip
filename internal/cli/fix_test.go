package cli

import (
	"os"
	"path/filepath"
	"strings"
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
	dir := e.rip(t, "a", 2, "MUSICBRAINZ_ALBUMID", testkit.MBID(1), "ENCODEDBY", "rip")
	fixture.WriteFile(t, filepath.Join(dir, "rip.log"), []byte("log"))
	fixture.WriteFile(t, filepath.Join(dir, "turnip.toml"), []byte("mb_release = \""+testkit.MBID(1)+"\"\n"))
	target := filepath.Join(e.root, "Artist", "Album (2000)")

	code, out, stderr := e.cmd(t, "fix", "-n", dir)
	assert.Equal(t, exitPending, code, stderr)
	for _, want := range []string{
		"01 song1.flac -> 01. So What.flac",
		"TITLE: Song 1 -> So What\n",
		"also removed: ENCODEDBY",
		"ART\n  source: the Cover Art Archive, 1200x1200 JPEG\n  target: cover.jpg\n  embedded: 1024x1024 JPEG, in 2 files\n",
		"STEPS\n" +
			"  measure   replaygain for 2 tracks (album)\n" +
			"  write     cover.jpg\n" +
			"  write     2 files: tags, ids, cover, replaygain\n" +
			"  compress  2 files with flac -8\n" +
			"           each replaced only if smaller\n" +
			"  rename    2 files\n" +
			"  move      album to " + target + "/\n" +
			"           with: rip.log, turnip.toml\n",
	} {
		assert.Contains(t, squash(out), squash(want))
	}

	code, out, stderr = e.answer(t, "a\n", "fix", dir)
	assert.Equal(t, exitOK, code, stderr)
	// One album shows its own steps. On a terminal each updates in place,
	// then ends as an ok line.
	assert.Contains(t, stderr, "\r\x1b[K[ .... ]  write     1/2  01 song1.flac")
	for _, step := range []string{"[ OK ] measure replaygain for 2 tracks", "[ OK ] write cover.jpg", "[ OK ] write 2 files",
		"[ OK ] compress 2 files with flac -8", "[ OK ] rename 2 files", "[ OK ] move album"} {
		assert.Contains(t, squash(stderr), step+"\n")
	}
	assert.NotContains(t, stderr, "fix 1 album")
	assert.Contains(t, out, e.root+": 1 album fixed")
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

// TestFixLibrary fixes every album under the root by default, warns of a
// directory with audio but no turnip.toml and leaves it alone, and skips
// the albums nothing touched since. The two
// albums hold the same audio, so the second has less to do once the first
// is measured and compressed.
func TestFixLibrary(t *testing.T) {
	e := newEnv(t)
	for _, album := range []string{"Album (2000)", "Second (2000)"} {
		dir := filepath.Join(e.root, "Artist", album)
		writeAlbum(t, dir, 2, "ALBUM", strings.TrimSuffix(album, " (2000)"))
		assert.NoError(t, os.WriteFile(filepath.Join(dir, "turnip.toml"), []byte("mb_release = \"\"\n"), 0o644))
	}
	writeAlbum(t, filepath.Join(e.root, "Other", "Rip"), 1, "ALBUMARTIST", "Other", "ALBUM", "Rip")

	code, out, stderr := e.cmd(t, "fix", "-n")
	assert.Equal(t, exitPending, code, stderr)
	assert.Contains(t, out, "warning: Other/Rip: no turnip.toml, so skipped; turnip tag adopts it")
	assert.Contains(t, out, "ALBUMS\n  Artist/Album (2000): 2 renamed, measure replaygain, compress 2 files\n")
	assert.Contains(t, squash(out), "STEPS\n measure in 2 albums\n write in 2 albums\n compress in 2 albums\n rename in 2 albums\n")
	assert.Contains(t, out, "2 albums to change, 0 up to date\n")

	code, out, stderr = e.cmd(t, "fix", "-y", filepath.Join(e.root, "Artist"))
	assert.Equal(t, exitOK, code, stderr)
	assert.Contains(t, out, e.root+": 2 albums fixed")
	_, err := os.Stat(filepath.Join(e.root, "Artist", "Second (2000)", "01. Song 1.flac"))
	assert.NoError(t, err)

	code, out, _ = e.cmd(t, "fix", "-n", filepath.Join(e.root, "Artist"))
	assert.Equal(t, exitOK, code, out)
	assert.Equal(t, filepath.Join(e.root, "Artist")+": up to date\n", out)
	assert.NoError(t, os.RemoveAll(filepath.Join(e.dir, "cache", "turnip", "compress")))
	code, out, _ = e.cmd(t, "fix", "-n", filepath.Join(e.root, "Artist"))
	assert.Equal(t, exitOK, code, out)
	assert.Contains(t, out, "up to date", "unchanged since the last fix: not read")
	code, _, _ = e.cmd(t, "fix", "-n", "--full", filepath.Join(e.root, "Artist"))
	assert.Equal(t, exitPending, code, "read again, it is to be compressed")

	empty := filepath.Join(e.dir, "empty")
	assert.NoError(t, os.Mkdir(empty, 0o755))
	code, _, stderr = e.cmd(t, "fix", empty)
	assert.Equal(t, exitUsage, code)
	assert.Contains(t, stderr, empty+": no albums")
}

// TestFixGainMode follows turnip.toml's gain mode.
func TestFixGainMode(t *testing.T) {
	e := newEnv(t)
	dir := e.rip(t, "a", 2)
	assert.NoError(t, os.WriteFile(filepath.Join(dir, "turnip.toml"), []byte("mb_release = \"\"\ngain = \"track\"\n"), 0o644))
	code, out, stderr := e.cmd(t, "fix", "-y", dir)
	assert.Equal(t, exitOK, code, stderr)
	assert.Contains(t, out, "1 album fixed")
	target := filepath.Join(e.root, "Artist", "Album (2000)")
	got := readTags(t, filepath.Join(target, "01. Song 1.flac"))
	assert.NotZero(t, got["REPLAYGAIN_TRACK_GAIN"])
	assert.Zero(t, got["REPLAYGAIN_ALBUM_GAIN"])
}

// TestFixCrash kills fix after the files are written but before the
// rename; the next run only renames.
func TestFixCrash(t *testing.T) {
	e := newEnv(t)
	dir := e.rip(t, "a", 2)
	assert.NoError(t, os.WriteFile(filepath.Join(dir, "turnip.toml"), []byte("mb_release = \"\"\n"), 0o644))
	e.crashAt(t, crash.ContentRenamed, "a\n", "fix", dir)
	code, _, stderr := e.cmd(t, "fix", "-n", dir)
	assert.Equal(t, exitPending, code, stderr)
	code, out, stderr := e.cmd(t, "fix", "-y", dir)
	assert.Equal(t, exitOK, code, stderr)
	assert.Contains(t, out, "1 album fixed")
	target := filepath.Join(e.root, "Artist", "Album (2000)")
	code, out, _ = e.cmd(t, "fix", target)
	assert.Equal(t, exitOK, code)
	assert.Equal(t, target+": up to date\n", out)
}

// TestFixMixed fixes an album with an MP3 beside the FLACs: the MP3 is
// tagged, measured, and renamed like the others, marked on the screen,
// and left out of compression; the mirror copies it.
func TestFixMixed(t *testing.T) {
	e := newEnv(t)
	dir := filepath.Join(e.root, "OVERWERK", "[Non-Album Tracks]")
	writeAlbum(t, dir, 1, "ALBUMARTIST", "OVERWERK", "ARTIST", "OVERWERK", "ALBUM", "[Non-Album Tracks]", "DATE", "")
	fixture.FLAC{Tags: fixture.Tags("ALBUMARTIST", "OVERWERK", "ARTIST", "OVERWERK", "ALBUM", "[Non-Album Tracks]",
		"TITLE", "Into the AM (Weekend Mix)", "TRACKNUMBER", "2", "ENCODEDBY", "web"), Tone: 777}.WriteMP3(t, filepath.Join(dir, "into the am.mp3"))
	assert.NoError(t, os.WriteFile(filepath.Join(dir, "turnip.toml"), []byte("mb_release = \"\"\n"), 0o644))

	code, out, stderr := e.cmd(t, "fix", "-n", dir)
	assert.Equal(t, exitPending, code, stderr)
	assert.Contains(t, out, "into the am.mp3 -> 02. Into the AM (Weekend Mix).mp3 (MP3)")
	assert.Contains(t, out, "compress  1 file with flac -8")

	code, out, stderr = e.cmd(t, "fix", "-y", dir)
	assert.Equal(t, exitOK, code, stderr)
	assert.Contains(t, out, "1 album fixed")
	mp3 := filepath.Join(dir, "02. Into the AM (Weekend Mix).mp3")
	got := readTags(t, mp3)
	assert.Zero(t, got["ENCODEDBY"], "tags outside tags.fields go, as from a FLAC")
	assert.NotZero(t, got["REPLAYGAIN_ALBUM_GAIN"])
	code, out, _ = e.cmd(t, "fix", "--full", dir)
	assert.Equal(t, exitOK, code, out)
	assert.Equal(t, dir+": up to date\n", out)

	player := filepath.Join(e.dir, "player")
	assert.NoError(t, os.Mkdir(player, 0o755))
	e.writeConfig(t, "[mirrors.default]\nroot = \""+player+"\"\n")
	code, _, stderr = e.cmd(t, "init", "--mirror", "default")
	assert.Equal(t, exitOK, code, stderr)
	code, out, stderr = e.cmd(t, "mirror", "-y")
	assert.Equal(t, exitOK, code, stderr)
	assert.Contains(t, out, "1 file encoded, 1 file copied")
}
