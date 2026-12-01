package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/alecthomas/assert/v2"

	"github.com/belak/turnip/internal/crash"
	"github.com/belak/turnip/internal/mb"
)

func TestTagFirstRunFromTags(t *testing.T) {
	e := newEnv(t)
	srv := newMBServer(t)
	srv.add(release(1, relOpts{tracks: 2}))
	dir := e.rip(t, "a", 2, "MUSICBRAINZ_ALBUMID", mbid(1), "GENRE", "Rock", "REPLAYGAIN_TRACK_GAIN", "-3.00 dB")
	before := hashTree(t, dir)

	code, out, stderr := e.cmd(t, "tag", "-n", dir)
	assert.Equal(t, exitPending, code, stderr)
	assert.Contains(t, out, "Album · Artist · 2000 US · CAT-1")
	assert.Contains(t, out, "from tags, refreshed from MusicBrainz")
	assert.Contains(t, squash(out), "TITLE Song 1 → Track 1 MB")
	assert.Contains(t, squash(out), "GENRE Rock ! removed with no replacement")
	assert.Contains(t, out, "turnip.toml: will be created")
	assert.Equal(t, before, hashTree(t, dir), "-n writes nothing")
	_, err := os.Stat(filepath.Join(e.dir, "cache", "turnip", "releases", mbid(1)+".json"))
	assert.True(t, os.IsNotExist(err), "-n caches nothing")

	code, _, stderr = e.cmd(t, "tag", dir)
	assert.Equal(t, exitFailure, code)
	assert.Contains(t, stderr, "needs a terminal")

	code, out, stderr = e.answer(t, "a\n", "tag", dir)
	assert.Equal(t, exitOK, code, stderr)
	assert.Contains(t, out, dir+": turnip.toml written, 2 files written")
	got := readTags(t, filepath.Join(dir, "01 song1.flac"))
	assert.Equal(t, []string{"Track 1"}, got["TITLE"])
	assert.Equal(t, []string{"rt-1-1"}, got["MUSICBRAINZ_RELEASETRACKID"])
	assert.Equal(t, []string{"-3.00 dB"}, got["REPLAYGAIN_TRACK_GAIN"], "tag leaves ReplayGain alone")
	assert.Zero(t, got["GENRE"])
	assert.Contains(t, readFile(t, filepath.Join(dir, "turnip.toml")), `mb_release = "`+mbid(1)+`"`)
	_, err = os.Stat(filepath.Join(e.dir, "cache", "turnip", "releases", mbid(1)+".json"))
	assert.NoError(t, err)

	hits := len(srv.requests())
	code, out, _ = e.cmd(t, "tag", dir)
	assert.Equal(t, exitOK, code)
	assert.Equal(t, dir+": up to date\n", out)
	assert.Equal(t, hits, len(srv.requests()), "the cached release is used")

	// A file in the album selects it too.
	code, out, _ = e.cmd(t, "tag", "-n", filepath.Join(dir, "02 song2.flac"))
	assert.Equal(t, exitOK, code)
	assert.Equal(t, dir+": up to date\n", out)
}

func TestTagReleaseAndLocal(t *testing.T) {
	e := newEnv(t)
	srv := newMBServer(t)
	srv.add(release(1, relOpts{tracks: 2, titles: []string{"One", "Two"}}))
	dir := e.rip(t, "a", 2)

	code, _, stderr := e.answer(t, "a\n", "tag", "--release", mbid(1), dir)
	assert.Equal(t, exitOK, code, stderr)
	assert.Equal(t, []string{"Two"}, readTags(t, filepath.Join(dir, "02 song2.flac"))["TITLE"])

	// turnip.toml settles the release now: another one, or local, is
	// refused with what to do instead.
	code, _, stderr = e.cmd(t, "tag", "-n", "--release", mbid(2), dir)
	assert.Equal(t, exitUsage, code)
	assert.Contains(t, stderr, "set mb_release in it")
	code, _, stderr = e.cmd(t, "tag", "-n", "--local", dir)
	assert.Equal(t, exitUsage, code)
	assert.Contains(t, stderr, "delete turnip.toml and run turnip tag --local")

	// Going local from the current tags keeps every value and drops the
	// MusicBrainz IDs.
	assert.NoError(t, os.Remove(filepath.Join(dir, "turnip.toml")))
	code, _, stderr = e.answer(t, "a\n", "tag", "--local", dir)
	assert.Equal(t, exitOK, code, stderr)
	got := readTags(t, filepath.Join(dir, "02 song2.flac"))
	assert.Equal(t, []string{"Two"}, got["TITLE"])
	assert.Zero(t, got["MUSICBRAINZ_ALBUMID"])
	text := readFile(t, filepath.Join(dir, "turnip.toml"))
	assert.Contains(t, text, `mb_release = ""`)
	assert.Contains(t, text, `title  = "Two"`)

	code, out, _ := e.cmd(t, "tag", dir)
	assert.Equal(t, exitOK, code)
	assert.Equal(t, dir+": up to date\n", out)
}

func TestTagLocalFromTags(t *testing.T) {
	e := newEnv(t)
	dir := e.rip(t, "a", 2, "COMMENT", "x")
	code, out, stderr := e.answer(t, "a\n", "tag", "--local", dir)
	assert.Equal(t, exitOK, code, stderr)
	assert.Contains(t, squash(out), "COMMENT x removed")
	text := readFile(t, filepath.Join(dir, "turnip.toml"))
	assert.Contains(t, text, "album       = \"Album\"")
	assert.Contains(t, text, "title  = \"Song 2\"")

	code, out, _ = e.cmd(t, "tag", dir)
	assert.Equal(t, exitOK, code)
	assert.Equal(t, dir+": up to date\n", out)
}

func TestTagUsage(t *testing.T) {
	e := newEnv(t)
	dir := e.rip(t, "a", 1)
	for _, args := range [][]string{
		{"tag"},
		{"tag", dir, dir},
		{"tag", "--release", "nope", dir},
		{"tag", "--release", "https://musicbrainz.org/release/" + mbid(1), dir},
		{"tag", "--local", "--release", mbid(1), dir},
		{"tag", filepath.Join(e.dir, "missing")},
		{"tag", e.root},
	} {
		code, _, _ := e.cmd(t, args...)
		assert.Equal(t, exitUsage, code, "%v", args)
	}
	code, _, stderr := e.cmd(t, "tag", dir)
	assert.Equal(t, exitUsage, code)
	assert.Contains(t, stderr, "no release; pass --release ID or --local")
}

func TestTagPrompt(t *testing.T) {
	e := newEnv(t)
	srv := newMBServer(t)
	srv.add(release(1, relOpts{tracks: 3, title: "Album"}))
	srv.add(release(2, relOpts{tracks: 2, title: "Album"}))
	dir := e.rip(t, "a", 2)

	code, out, stderr := e.answer(t, "1\na\n", "tag", dir)
	assert.Equal(t, exitOK, code, stderr)
	assert.Contains(t, stderr, "[1] Album · Artist · 2000 US · CAT-2 · CD · 2 tracks · durations fit")
	assert.Contains(t, stderr, "[2] Album · Artist · 2000 US · CAT-1 · 3 tracks · 3 tracks for 2 files")
	assert.Contains(t, out, "from chosen")
	assert.Contains(t, readFile(t, filepath.Join(dir, "turnip.toml")), mbid(2))

	// Skip writes nothing.
	other := e.rip(t, "b", 2)
	code, out, _ = e.answer(t, "s\n", "tag", other)
	assert.Equal(t, exitOK, code)
	assert.Equal(t, other+": skipped\n", out)
	_, err := os.Stat(filepath.Join(other, "turnip.toml"))
	assert.True(t, os.IsNotExist(err))

	// A pasted ID, after a URL, which is not one.
	code, _, stderr = e.answer(t, "https://musicbrainz.org/release/"+mbid(2)+"\n"+mbid(2)+"\na\n", "tag", other)
	assert.Equal(t, exitOK, code, stderr)
	assert.Contains(t, stderr, `"https://musicbrainz.org/release/`+mbid(2)+`" is not a MusicBrainz release ID`)
}

func TestTagEdit(t *testing.T) {
	e := newEnv(t)
	srv := newMBServer(t)
	srv.add(release(1, relOpts{tracks: 2}))
	dir := e.rip(t, "a", 2, "MUSICBRAINZ_ALBUMID", mbid(1))

	seen := editor(t,
		replace("\n[album]\n", "\n[album]\ngenr = \"Jazz\"\n"),
		replace(`genr = "Jazz"`, "# my note\ngenre = \"Jazz\""),
	)
	code, out, stderr := e.answer(t, "e\na\n", "tag", dir)
	assert.Equal(t, exitOK, code, stderr)
	assert.Contains(t, seen(1), `# error: [album]: unknown field "genr"`)
	assert.Contains(t, squash(out), "GENRE + Jazz")
	assert.Contains(t, out, "override")
	assert.Equal(t, []string{"Jazz"}, readTags(t, filepath.Join(dir, "01 song1.flac"))["GENRE"])
	text := readFile(t, filepath.Join(dir, "turnip.toml"))
	assert.Contains(t, text, "# my note\ngenre = \"Jazz\"", "written as typed")
	assert.False(t, strings.Contains(text, "# error:"))

	code, out, _ = e.cmd(t, "tag", dir)
	assert.Equal(t, exitOK, code)
	assert.Equal(t, dir+": up to date\n", out)
}

// TestTagEditRelease changes mb_release in the editor: the album is tagged
// against the release the edited text names.
func TestTagEditRelease(t *testing.T) {
	e := newEnv(t)
	srv := newMBServer(t)
	srv.add(release(1, relOpts{tracks: 2}))
	srv.add(release(2, relOpts{tracks: 2, title: "Other"}))
	dir := e.rip(t, "a", 2, "MUSICBRAINZ_ALBUMID", mbid(1))

	editor(t, replace(`mb_release = "`+mbid(1)+`"`, `mb_release = "`+mbid(2)+`"`))
	code, out, stderr := e.answer(t, "e\na\n", "tag", dir)
	assert.Equal(t, exitOK, code, stderr)
	assert.Contains(t, out, "release  "+mbid(2)+"  from turnip.toml")
	assert.Equal(t, []string{"Other"}, readTags(t, filepath.Join(dir, "01 song1.flac"))["ALBUM"])
	assert.Contains(t, readFile(t, filepath.Join(dir, "turnip.toml")), `mb_release = "`+mbid(2)+`"`)
}

func TestTagQuitKeepsEdits(t *testing.T) {
	e := newEnv(t)
	dir := e.rip(t, "a", 1)
	editor(t, replace(`"Song 1"`, `"Edited"`))
	code, _, stderr := e.answer(t, "e\nq\n", "tag", "--local", dir)
	assert.Equal(t, exitOK, code)
	_, path, ok := strings.Cut(stderr, "your edits are in ")
	assert.True(t, ok, stderr)
	assert.Contains(t, readFile(t, strings.TrimSpace(path)), `"Edited"`)
	_, err := os.Stat(filepath.Join(dir, "turnip.toml"))
	assert.True(t, os.IsNotExist(err))
}

func TestTagRefresh(t *testing.T) {
	e := newEnv(t)
	srv := newMBServer(t)
	srv.add(release(1, relOpts{tracks: 2}))
	dir := e.rip(t, "a", 2, "MUSICBRAINZ_ALBUMID", mbid(1))
	code, _, stderr := e.answer(t, "a\n", "tag", dir)
	assert.Equal(t, exitOK, code, stderr)

	code, out, _ := e.cmd(t, "tag", "--refresh", "-n", dir)
	assert.Equal(t, exitOK, code, out)
	assert.Equal(t, dir+": up to date\n", out)

	srv.update(mbid(1), func(r *mb.Release) { r.Media[0].Tracks[1].Title = "Track 2 (remastered)" })
	code, out, _ = e.cmd(t, "tag", "-n", dir)
	assert.Equal(t, exitOK, code, "without --refresh the cached release is used:\n%s", out)

	code, out, _ = e.cmd(t, "tag", "--refresh", "-n", dir)
	assert.Equal(t, exitPending, code)
	assert.Contains(t, out, "refreshed from MusicBrainz")
	assert.Contains(t, squash(out), "Track 2 → Track 2 (remastered)")
	assert.False(t, strings.Contains(out, "turnip.toml:"), "a refresh leaves turnip.toml alone")

	before := readFile(t, filepath.Join(dir, "turnip.toml"))
	code, _, stderr = e.answer(t, "a\n", "tag", "--refresh", dir)
	assert.Equal(t, exitOK, code, stderr)
	assert.Equal(t, before, readFile(t, filepath.Join(dir, "turnip.toml")))
	assert.Equal(t, []string{"Track 2 (remastered)"}, readTags(t, filepath.Join(dir, "02 song2.flac"))["TITLE"])
	code, out, _ = e.cmd(t, "tag", "-n", dir)
	assert.Equal(t, exitOK, code, out)
}

func TestTagLostCacheIsARefresh(t *testing.T) {
	e := newEnv(t)
	srv := newMBServer(t)
	srv.add(release(1, relOpts{tracks: 1}))
	dir := e.rip(t, "a", 1, "MUSICBRAINZ_ALBUMID", mbid(1))
	code, _, stderr := e.answer(t, "a\n", "tag", dir)
	assert.Equal(t, exitOK, code, stderr)
	assert.NoError(t, os.RemoveAll(filepath.Join(e.dir, "cache")))

	srv.update(mbid(1), func(r *mb.Release) { r.Title = "Renamed" })
	code, out, _ := e.cmd(t, "tag", "-n", dir)
	assert.Equal(t, exitPending, code)
	assert.Contains(t, out, "from turnip.toml, refreshed from MusicBrainz")
	assert.Contains(t, squash(out), "Album → Renamed")
}

func TestTagKeep(t *testing.T) {
	e := newEnv(t)
	srv := newMBServer(t)
	srv.add(release(1, relOpts{tracks: 2}))
	dir := e.rip(t, "a", 2, "MUSICBRAINZ_ALBUMID", mbid(1), "GENRE", "Rock", "LYRICS", "la la\nla {n}")

	code, _, stderr := e.answer(t, "a\n", "tag", "--keep", "genre,lyrics", dir)
	assert.Equal(t, exitOK, code, stderr)
	got := readTags(t, filepath.Join(dir, "02 song2.flac"))
	assert.Equal(t, []string{"Rock"}, got["GENRE"])
	assert.Equal(t, []string{"la la\nla 2"}, got["LYRICS"])
	text := readFile(t, filepath.Join(dir, "turnip.toml"))
	assert.Contains(t, text, "lyrics = \"\"\"\nla la\nla 2\"\"\"")

	code, _, _ = e.cmd(t, "tag", dir)
	assert.Equal(t, exitOK, code)

	code, _, stderr = e.cmd(t, "tag", "--keep", "genre", "-n", dir)
	assert.Equal(t, exitUsage, code)
	assert.Contains(t, stderr, "--keep only seeds a new turnip.toml")

	code, _, stderr = e.cmd(t, "tag", "--keep", "mb_trackid", "-n", e.rip(t, "b", 2, "MUSICBRAINZ_ALBUMID", mbid(1)))
	assert.Equal(t, exitFailure, code)
	assert.Contains(t, stderr, "--keep mb_trackid")
}

func TestTagErrorsBlockApply(t *testing.T) {
	e := newEnv(t)
	srv := newMBServer(t)
	srv.add(release(1, relOpts{tracks: 1}))
	dir := e.rip(t, "a", 2, "MUSICBRAINZ_ALBUMID", mbid(1))

	code, out, _ := e.cmd(t, "tag", "-n", dir)
	assert.Equal(t, exitFailure, code)
	assert.Contains(t, out, "error: 02 song2.flac maps to no track on the release")

	code, _, stderr := e.answer(t, "a\nq\n", "tag", dir)
	assert.Equal(t, exitOK, code)
	assert.Contains(t, stderr, "[e] edit  [q] quit  [v] show all: ")
	assert.Contains(t, stderr, "answer one of")

	assert.NoError(t, os.WriteFile(filepath.Join(dir, "turnip.toml"), []byte("mb_release = 5\n"), 0o644))
	code, _, stderr = e.cmd(t, "tag", "-n", dir)
	assert.Equal(t, exitFailure, code)
	assert.Contains(t, stderr, "mb_release must be a string")
}

// TestTagCrashAfterIntent kills tag after turnip.toml is in place but
// before any tag is written. The next plain run reads the release from
// turnip.toml, not the stale tag, and finishes.
func TestTagCrashAfterIntent(t *testing.T) {
	e := newEnv(t)
	srv := newMBServer(t)
	srv.add(release(1, relOpts{tracks: 2}))
	srv.add(release(2, relOpts{tracks: 2, title: "Second"}))
	dir := e.rip(t, "a", 2, "MUSICBRAINZ_ALBUMID", mbid(1))

	e.crashAt(t, crash.IntentWritten, "a\n", "tag", "--release", mbid(2), dir)
	assert.Contains(t, readFile(t, filepath.Join(dir, "turnip.toml")), mbid(2))
	assert.Equal(t, []string{mbid(1)}, readTags(t, filepath.Join(dir, "01 song1.flac"))["MUSICBRAINZ_ALBUMID"])

	code, out, stderr := e.answer(t, "a\n", "tag", dir)
	assert.Equal(t, exitOK, code, stderr)
	assert.Contains(t, out, "from turnip.toml")
	assert.Equal(t, []string{"Second"}, readTags(t, filepath.Join(dir, "01 song1.flac"))["ALBUM"])

	dir = e.rip(t, "b", 2)
	e.crashAt(t, crash.ContentRenamed, "a\n", "tag", "--local", dir)
	code, _, stderr = e.answer(t, "a\n", "tag", dir)
	assert.Equal(t, exitOK, code, stderr)
	code, out, _ = e.cmd(t, "tag", dir)
	assert.Equal(t, exitOK, code)
	assert.Equal(t, dir+": up to date\n", out)
	entries, err := os.ReadDir(dir)
	assert.NoError(t, err)
	assert.Equal(t, 3, len(entries), "no staging left behind")
}

func TestTagConfigFields(t *testing.T) {
	e := newEnv(t)
	e.writeConfig(t, "[tags]\nfields = [\"title\", \"album\", \"albumartist\"]\n")
	dir := e.rip(t, "a", 1, "COMPOSER", "x")
	code, _, stderr := e.answer(t, "a\n", "tag", "--local", dir)
	assert.Equal(t, exitOK, code, stderr)
	assert.Equal(t, map[string][]string{"TITLE": {"Song 1"}, "ALBUM": {"Album"}, "ALBUMARTIST": {"Artist"}},
		readTags(t, filepath.Join(dir, "01 song1.flac")))
}

func TestDoctor(t *testing.T) {
	e := newEnv(t)
	code, out, stderr := e.cmd(t, "doctor")
	assert.Equal(t, exitOK, code, stderr)
	assert.Contains(t, squash(out), "helper flac")

	e.writeConfig(t, "[helpers]\nrsgain = \"/nonexistent/rsgain\"\n")
	code, out, _ = e.cmd(t, "doctor")
	assert.Equal(t, exitFailure, code)
	assert.Contains(t, squash(out), "FAIL helper rsgain")

	e.writeConfig(t, "[nope]\n")
	code, _, _ = e.cmd(t, "doctor")
	assert.Equal(t, exitUsage, code)
}

// squash collapses runs of spaces, for checking aligned screen lines.
func squash(s string) string {
	return strings.Join(strings.FieldsFunc(s, func(r rune) bool { return r == ' ' }), " ")
}

// TestTagEditGivenUp saves the editor unchanged after an error: the edit
// is dropped, not reopened forever.
func TestTagEditGivenUp(t *testing.T) {
	e := newEnv(t)
	dir := e.rip(t, "a", 1)
	seen := editor(t, replace("\n[album]\n", "\n[album]\nbogus = 1\n"))
	code, _, stderr := e.answer(t, "e\nq\n", "tag", "--local", dir)
	assert.Equal(t, exitOK, code, stderr)
	assert.Contains(t, seen(1), `# error: [album]: unknown field "bogus"`)
	assert.Equal(t, "", seen(2))
	assert.Contains(t, stderr, "no changes")
}
