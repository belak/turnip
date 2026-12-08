package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/alecthomas/assert/v2"

	"github.com/belak/turnip/internal/crash"
	"github.com/belak/turnip/internal/fixture"
	"github.com/belak/turnip/internal/mb"
	"github.com/belak/turnip/internal/testkit"
)

func TestTagFirstRunFromTags(t *testing.T) {
	e := newEnv(t)
	srv := newMBServer(t)
	srv.add(testkit.Release(1, testkit.ReleaseOpts{Tracks: 2}))
	dir := e.rip(t, "a", 2, "MUSICBRAINZ_ALBUMID", testkit.MBID(1), "GENRE", "Rock", "REPLAYGAIN_TRACK_GAIN", "-3.00 dB")
	before := hashTree(t, dir)

	code, out, stderr := e.cmd(t, "tag", "-n", dir)
	assert.Equal(t, exitPending, code, stderr)
	assert.Contains(t, out, "Album | Artist | 2000 US | CAT-1")
	assert.Contains(t, out, "from tags, refreshed)")
	assert.Contains(t, squash(out), "TITLE: Song 1 -> Track 1\n")
	assert.Contains(t, squash(out), "DROPPED\n GENRE: Rock\n (nothing replaces it")
	assert.Contains(t, out, "write     turnip.toml (new)\n")
	assert.Equal(t, before, hashTree(t, dir), "-n writes nothing")
	_, err := os.Stat(filepath.Join(e.dir, "cache", "turnip", "releases", testkit.MBID(1)+".json"))
	assert.NoError(t, err, "a fetched release is cached even by -n")
	hits := len(srv.requests())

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
	assert.Contains(t, readFile(t, filepath.Join(dir, "turnip.toml")), `mb_release = "`+testkit.MBID(1)+`"`)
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
	srv.add(testkit.Release(1, testkit.ReleaseOpts{Tracks: 2, Titles: []string{"One", "Two"}}))
	dir := e.rip(t, "a", 2)

	code, _, stderr := e.answer(t, "a\n", "tag", "--release", testkit.MBID(1), dir)
	assert.Equal(t, exitOK, code, stderr)
	assert.Equal(t, []string{"Two"}, readTags(t, filepath.Join(dir, "02 song2.flac"))["TITLE"])

	// turnip.toml, which tag created, settles the release: another one,
	// or local, is refused with what to do instead.
	code, _, stderr = e.cmd(t, "tag", "-n", "--release", testkit.MBID(2), dir)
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

func TestTagUsage(t *testing.T) {
	e := newEnv(t)
	dir := e.rip(t, "a", 1)
	for _, args := range [][]string{
		{"tag"},
		{"tag", dir, dir},
		{"tag", "--release", "nope", dir},
		{"tag", "--release", "https://musicbrainz.org/artist/" + testkit.MBID(1), dir},
		{"tag", "--local", "--release", testkit.MBID(1), dir},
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
	srv.add(testkit.Release(1, testkit.ReleaseOpts{Tracks: 3, Title: "Album"}))
	srv.add(testkit.Release(2, testkit.ReleaseOpts{Tracks: 2, Title: "Album"}))
	dir := e.rip(t, "a", 2)

	code, out, stderr := e.answer(t, "1\na\n", "tag", dir)
	assert.Equal(t, exitOK, code, stderr)
	assert.Contains(t, stderr, "[1] Album | Artist | 2000 US | CAT-2 | CD | 2 tracks | durations fit")
	assert.Contains(t, stderr, "[2] Album | Artist | 2000 US | CAT-1 | 3 tracks | 3 tracks for 2 files")
	assert.Contains(t, out, "from chosen")
	assert.Equal(t, []string{testkit.MBID(2)}, readTags(t, filepath.Join(dir, "01 song1.flac"))["MUSICBRAINZ_ALBUMID"])

	// Skip writes nothing.
	other := e.rip(t, "b", 2)
	code, out, _ = e.answer(t, "s\n", "tag", other)
	assert.Equal(t, exitOK, code)
	assert.Equal(t, other+": skipped\n", out)
	_, err := os.Stat(filepath.Join(other, "turnip.toml"))
	assert.True(t, os.IsNotExist(err))

	// A pasted ID, after an artist's URL, which is not a release's.
	code, _, stderr = e.answer(t, "https://musicbrainz.org/artist/"+testkit.MBID(2)+"\n"+testkit.MBID(2)+"\na\n", "tag", other)
	assert.Equal(t, exitOK, code, stderr)
	assert.Contains(t, stderr, `"https://musicbrainz.org/artist/`+testkit.MBID(2)+`" is not a MusicBrainz release ID or URL`)
}

// TestTagPromptReleaseGroup pastes IDs that are not a release's: a
// release group's lists its releases to pick from, and one MusicBrainz
// does not know asks again. A release group's URL lists its releases
// without looking it up as a release.
func TestTagPromptReleaseGroup(t *testing.T) {
	e := newEnv(t)
	srv := newMBServer(t)
	srv.add(testkit.Release(1, testkit.ReleaseOpts{Tracks: 3, Title: "Album"}))
	r := srv.add(testkit.Release(2, testkit.ReleaseOpts{Tracks: 2, Title: "Album"}))
	dir := e.rip(t, "a", 2)

	code, out, stderr := e.answer(t, testkit.MBID(9)+"\n"+r.ReleaseGroup.ID+"\n1\na\n", "tag", dir)
	assert.Equal(t, exitOK, code, stderr)
	assert.Contains(t, stderr, "release "+testkit.MBID(9)+": not found on MusicBrainz")
	assert.Contains(t, stderr, r.ReleaseGroup.ID+" is a release group; its releases:\n  [1] Album | Artist | 2000 US | CAT-2")
	assert.Contains(t, stderr, "durations fit\n[1] pick", "only the group's releases")
	assert.Contains(t, out, "from chosen")
	assert.Equal(t, []string{testkit.MBID(2)}, readTags(t, filepath.Join(dir, "01 song1.flac"))["MUSICBRAINZ_ALBUMID"])

	dir = e.rip(t, "b", 2)
	code, _, stderr = e.answer(t, "https://musicbrainz.org/release-group/"+r.ReleaseGroup.ID+"\n1\na\n", "tag", dir)
	assert.Equal(t, exitOK, code, stderr)
	assert.NotContains(t, stderr, "not found")
	assert.Contains(t, stderr, r.ReleaseGroup.ID+" is a release group; its releases:\n  [1] Album | Artist | 2000 US | CAT-2")
}

// TestTagReleaseURL takes a release's URL wherever it takes its ID, and
// refuses a release group's for --release.
func TestTagReleaseURL(t *testing.T) {
	e := newEnv(t)
	srv := newMBServer(t)
	r := srv.add(testkit.Release(1, testkit.ReleaseOpts{Tracks: 2, Titles: []string{"One", "Two"}}))
	dir := e.rip(t, "a", 2)

	code, _, stderr := e.cmd(t, "tag", "-n", "--release", "https://musicbrainz.org/release-group/"+r.ReleaseGroup.ID, dir)
	assert.Equal(t, exitUsage, code)
	assert.Contains(t, stderr, "is a release group; pass one of its releases")

	code, _, stderr = e.answer(t, "a\n", "tag", "--release", "https://musicbrainz.org/release/"+testkit.MBID(1), dir)
	assert.Equal(t, exitOK, code, stderr)
	assert.Equal(t, []string{"Two"}, readTags(t, filepath.Join(dir, "02 song2.flac"))["TITLE"])

	dir = e.rip(t, "b", 2)
	code, _, stderr = e.answer(t, "https://musicbrainz.org/release/"+testkit.MBID(1)+"/cover-art\na\n", "tag", dir)
	assert.Equal(t, exitOK, code, stderr)
	assert.Equal(t, []string{testkit.MBID(1)}, readTags(t, filepath.Join(dir, "01 song1.flac"))["MUSICBRAINZ_ALBUMID"])
}

// TestTagChooseAgain picks another release from the change screen: r
// searches when the tags named the release, s goes back, and r again
// shows the same results without searching.
func TestTagChooseAgain(t *testing.T) {
	e := newEnv(t)
	srv := newMBServer(t)
	srv.add(testkit.Release(1, testkit.ReleaseOpts{Tracks: 2, Title: "Album"}))
	srv.add(testkit.Release(2, testkit.ReleaseOpts{Tracks: 2, Title: "Album"}))
	dir := e.rip(t, "a", 2, "ALBUM", "Album", "MUSICBRAINZ_ALBUMID", testkit.MBID(1))

	code, out, stderr := e.answer(t, "r\ns\nr\n"+testkit.MBID(2)+"\na\n", "tag", dir)
	assert.Equal(t, exitOK, code, stderr)
	assert.Contains(t, stderr, "[r] release")
	assert.Equal(t, 2, strings.Count(stderr, "[s] back:"))
	assert.Equal(t, 2, strings.Count(stderr, "[1] Album"), "results shown again")
	searches := 0
	for _, h := range srv.requests() {
		if strings.HasPrefix(h, "search ") {
			searches++
		}
	}
	assert.Equal(t, 1, searches)
	assert.Contains(t, out, "release: "+testkit.MBID(2)+" (from chosen")
	assert.Equal(t, []string{testkit.MBID(2)}, readTags(t, filepath.Join(dir, "01 song1.flac"))["MUSICBRAINZ_ALBUMID"])

	// Once turnip.toml is edited, its mb_release names the release.
	other := e.rip(t, "b", 2, "MUSICBRAINZ_ALBUMID", testkit.MBID(1))
	editor(t, replace("\n[album]\n", "\n[album]\ngenre = \"Jazz\"\n"))
	code, _, stderr = e.answer(t, "e\nq\n", "tag", other)
	assert.Equal(t, exitOK, code, stderr)
	assert.Equal(t, 1, strings.Count(stderr, "[r] release"))
}

func TestTagEdit(t *testing.T) {
	e := newEnv(t)
	srv := newMBServer(t)
	srv.add(testkit.Release(1, testkit.ReleaseOpts{Tracks: 2}))
	dir := e.rip(t, "a", 2, "MUSICBRAINZ_ALBUMID", testkit.MBID(1))

	seen := editor(t,
		replace("\n[album]\n", "\n[album]\ngenr = \"Jazz\"\n"),
		replace(`genr = "Jazz"`, "# my note\ngenre = \"Jazz\""),
	)
	code, out, stderr := e.answer(t, "e\na\n", "tag", dir)
	assert.Equal(t, exitOK, code, stderr)
	assert.Contains(t, seen(1), `# error: [album]: unknown field "genr"`)
	assert.Contains(t, squash(out), "GENRE: + Jazz")
	assert.Contains(t, out, "override")
	assert.Equal(t, []string{"Jazz"}, readTags(t, filepath.Join(dir, "01 song1.flac"))["GENRE"])
	text := readFile(t, filepath.Join(dir, "turnip.toml"))
	assert.Contains(t, text, "# my note\ngenre = \"Jazz\"", "written as typed")
	assert.False(t, strings.Contains(text, "# error:"))
	assert.Contains(t, seen(0), "\n[album]\n#= -> Artist/Album (2000)/\n#= album         = \"Album\"\n")
	assert.Contains(t, seen(0), "]   # 01. Track 1.flac\n#= title  = \"Track 1\"\n")
	assert.False(t, strings.Contains(text, "#="), "the reference block is not written")

	code, out, _ = e.cmd(t, "tag", dir)
	assert.Equal(t, exitOK, code)
	assert.Equal(t, dir+": up to date\n", out)
}

// TestTagEditAddsTables saves the editor as it opens on a local album
// with a new file: the table it offers the file is kept.
func TestTagEditAddsTables(t *testing.T) {
	e := newEnv(t)
	dir := e.rip(t, "a", 2)
	code, _, stderr := e.answer(t, "a\n", "tag", "--local", dir)
	assert.Equal(t, exitOK, code, stderr)
	fixture.FLAC{Tags: fixture.Tags("ALBUM", "Album", "ALBUMARTIST", "Artist", "TITLE", "New"), Tone: 900}.
		Write(t, filepath.Join(dir, "03 new.flac"))

	seen := editor(t, editStep{})
	code, out, stderr := e.answer(t, "e\na\n", "tag", dir)
	assert.Equal(t, exitOK, code, stderr)
	assert.Contains(t, out, "NO TABLE")
	assert.Contains(t, seen(0), "# files with no table; delete any you don't want\n")
	text := readFile(t, filepath.Join(dir, "turnip.toml"))
	assert.Contains(t, text, "]   # New.flac\ntitle = \"New\"\n")

	code, out, _ = e.cmd(t, "tag", dir)
	assert.Equal(t, exitOK, code)
	assert.Equal(t, dir+": up to date\n", out)
}

// TestTagEditRelease changes mb_release in the editor: the album is tagged
// against the release the edited text names.
func TestTagEditRelease(t *testing.T) {
	e := newEnv(t)
	srv := newMBServer(t)
	srv.add(testkit.Release(1, testkit.ReleaseOpts{Tracks: 2}))
	srv.add(testkit.Release(2, testkit.ReleaseOpts{Tracks: 2, Title: "Other"}))
	dir := e.rip(t, "a", 2, "MUSICBRAINZ_ALBUMID", testkit.MBID(1))

	editor(t, replace(`mb_release = "`+testkit.MBID(1)+`"`, `mb_release = "`+testkit.MBID(2)+`"`))
	code, out, stderr := e.answer(t, "e\na\n", "tag", dir)
	assert.Equal(t, exitOK, code, stderr)
	assert.Contains(t, out, "release: "+testkit.MBID(2)+" (from turnip.toml")
	assert.Equal(t, []string{"Other"}, readTags(t, filepath.Join(dir, "01 song1.flac"))["ALBUM"])
	assert.Contains(t, readFile(t, filepath.Join(dir, "turnip.toml")), `mb_release = "`+testkit.MBID(2)+`"`)
}

func TestTagRefresh(t *testing.T) {
	e := newEnv(t)
	srv := newMBServer(t)
	srv.add(testkit.Release(1, testkit.ReleaseOpts{Tracks: 2}))
	dir := e.rip(t, "a", 2, "MUSICBRAINZ_ALBUMID", testkit.MBID(1))
	code, _, stderr := e.answer(t, "a\n", "tag", dir)
	assert.Equal(t, exitOK, code, stderr)

	code, out, _ := e.cmd(t, "tag", "--refresh", "-n", dir)
	assert.Equal(t, exitOK, code, out)
	assert.Equal(t, dir+": up to date\n", out)

	srv.update(testkit.MBID(1), func(r *mb.Release) { r.Media[0].Tracks[1].Title = "Track 2 (remastered)" })
	code, out, _ = e.cmd(t, "tag", "-n", dir)
	assert.Equal(t, exitOK, code, "without --refresh the cached release is used:\n%s", out)

	code, out, _ = e.cmd(t, "tag", "--refresh", "-n", dir)
	assert.Equal(t, exitPending, code)
	assert.Contains(t, out, "refreshed)")
	assert.Contains(t, squash(out), "Track 2 -> Track 2 (remastered)")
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
	srv.add(testkit.Release(1, testkit.ReleaseOpts{Tracks: 1}))
	dir := e.rip(t, "a", 1, "MUSICBRAINZ_ALBUMID", testkit.MBID(1))
	code, _, stderr := e.answer(t, "a\n", "tag", dir)
	assert.Equal(t, exitOK, code, stderr)
	assert.NoError(t, os.RemoveAll(filepath.Join(e.dir, "cache")))

	srv.update(testkit.MBID(1), func(r *mb.Release) { r.Title = "Renamed" })
	code, out, _ := e.cmd(t, "tag", "-n", dir)
	assert.Equal(t, exitPending, code)
	assert.Contains(t, out, "from turnip.toml, refreshed)")
	assert.Contains(t, squash(out), "Album -> Renamed")
}

// TestTagCrashAfterIntent kills tag after turnip.toml is in place but
// before any tag is written. The next plain run reads the release from
// turnip.toml, not the stale tag, and finishes.
func TestTagCrashAfterIntent(t *testing.T) {
	e := newEnv(t)
	srv := newMBServer(t)
	srv.add(testkit.Release(1, testkit.ReleaseOpts{Tracks: 2}))
	srv.add(testkit.Release(2, testkit.ReleaseOpts{Tracks: 2, Title: "Second"}))
	dir := e.rip(t, "a", 2, "MUSICBRAINZ_ALBUMID", testkit.MBID(1), "GENRE", "Rock")

	e.crashAt(t, crash.IntentWritten, "a\n", "tag", "--release", testkit.MBID(2), "--keep", "genre", dir)
	assert.Contains(t, readFile(t, filepath.Join(dir, "turnip.toml")), testkit.MBID(2))
	assert.Equal(t, []string{testkit.MBID(1)}, readTags(t, filepath.Join(dir, "01 song1.flac"))["MUSICBRAINZ_ALBUMID"])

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

// TestTagFeaturedInTitle wires tags.featured_artists through to the tag
// stage: a featured artist moves into the title.
func TestTagFeaturedInTitle(t *testing.T) {
	e := newEnv(t)
	e.writeConfig(t, "[tags]\nfeatured_artists = \"title\"\n")
	srv := newMBServer(t)
	r := testkit.Release(1, testkit.ReleaseOpts{Tracks: 1})
	r.Media[0].Tracks[0].ArtistCredit = append(testkit.Credit("Artist"), testkit.Credit("Guest")...)
	r.Media[0].Tracks[0].ArtistCredit[0].JoinPhrase = " feat. "
	srv.add(r)
	dir := e.rip(t, "a", 1, "MUSICBRAINZ_ALBUMID", testkit.MBID(1))

	code, out, stderr := e.cmd(t, "tag", "-n", dir)
	assert.Equal(t, exitPending, code, stderr)
	assert.Contains(t, squash(out), "TITLE: Song 1 -> Track 1 (feat. Guest)\n")
	assert.NotContains(t, out, "Artist feat. Guest")
}

// TestTagUpToDateWarns checks that an album with nothing to change still
// shows the warnings, such as an override that now equals MusicBrainz.
func TestTagUpToDateWarns(t *testing.T) {
	e := newEnv(t)
	srv := newMBServer(t)
	srv.add(testkit.Release(1, testkit.ReleaseOpts{Tracks: 1}))
	dir := e.rip(t, "a", 1, "MUSICBRAINZ_ALBUMID", testkit.MBID(1))
	code, _, stderr := e.answer(t, "a\n", "tag", dir)
	assert.Equal(t, exitOK, code, stderr)

	fixture.WriteFile(t, filepath.Join(dir, "turnip.toml"),
		[]byte("mb_release = \""+testkit.MBID(1)+"\"\n[album]\nalbum = \"Album\"\n"))
	code, out, stderr := e.cmd(t, "tag", "-n", dir)
	assert.Equal(t, exitOK, code, stderr)
	assert.Equal(t, dir+": up to date\nwarning: [album] album = \"Album\" equals MusicBrainz; delete the line\n", out)
}

// TestTagKeepUsage checks --keep's refusals: a field turnip.toml cannot
// hold, and a turnip.toml that already exists. What it seeds is the tag
// stage's.
func TestTagKeepUsage(t *testing.T) {
	e := newEnv(t)
	srv := newMBServer(t)
	srv.add(testkit.Release(1, testkit.ReleaseOpts{Tracks: 2}))
	dir := e.rip(t, "a", 2, "MUSICBRAINZ_ALBUMID", testkit.MBID(1), "GENRE", "Rock")

	code, _, stderr := e.cmd(t, "tag", "--keep", "mb_trackid", "-n", dir)
	assert.Equal(t, exitUsage, code)
	assert.Contains(t, stderr, "--keep mb_trackid")

	code, _, stderr = e.answer(t, "a\n", "tag", "--keep", "genre", dir)
	assert.Equal(t, exitOK, code, stderr)
	assert.Equal(t, []string{"Rock"}, readTags(t, filepath.Join(dir, "02 song2.flac"))["GENRE"])

	code, _, stderr = e.cmd(t, "tag", "--keep", "genre", "-n", dir)
	assert.Equal(t, exitUsage, code)
	assert.Contains(t, stderr, "--keep only seeds a new turnip.toml")
}

// TestTagPlanErrors shows a plan's errors, which stop the write.
func TestTagPlanErrors(t *testing.T) {
	e := newEnv(t)
	srv := newMBServer(t)
	srv.add(testkit.Release(1, testkit.ReleaseOpts{Tracks: 1}))
	dir := e.rip(t, "a", 2, "MUSICBRAINZ_ALBUMID", testkit.MBID(1))

	code, out, _ := e.cmd(t, "tag", "-n", dir)
	assert.Equal(t, exitFailure, code)
	assert.Contains(t, out, "error: 02 song2.flac maps to no track on the release")
}

// TestTagInit writes turnip.toml alone, without asking: from the release
// the tags name, --release, or --local.
func TestTagInit(t *testing.T) {
	e := newEnv(t)
	srv := newMBServer(t)
	srv.add(testkit.Release(1, testkit.ReleaseOpts{Tracks: 2}))
	dir := e.rip(t, "a", 2, "MUSICBRAINZ_ALBUMID", testkit.MBID(1), "GENRE", "Rock")
	before := hashTree(t, dir)

	code, out, stderr := e.cmd(t, "tag", "--write-toml", "-n", dir)
	assert.Equal(t, exitOK, code, stderr)
	assert.Contains(t, out, `mb_release = "`+testkit.MBID(1)+`"`)
	assert.Equal(t, before, hashTree(t, dir), "-n writes nothing")

	code, out, stderr = e.cmd(t, "tag", "--write-toml", "--keep", "genre", dir)
	assert.Equal(t, exitOK, code, stderr)
	assert.Equal(t, dir+": turnip.toml written\n", out)
	text := readFile(t, filepath.Join(dir, "turnip.toml"))
	assert.Contains(t, text, `mb_release = "`+testkit.MBID(1)+`"`)
	assert.Contains(t, text, "[album]\ngenre = \"Rock\"\n")
	assert.Equal(t, []string{"Song 1"}, readTags(t, filepath.Join(dir, "01 song1.flac"))["TITLE"], "no tags written")

	code, _, stderr = e.cmd(t, "tag", "--write-toml", dir)
	assert.Equal(t, exitUsage, code)
	assert.Contains(t, stderr, "already has turnip.toml")

	other := e.rip(t, "b", 2)
	code, _, stderr = e.answer(t, "", "tag", "--write-toml", other)
	assert.Equal(t, exitUsage, code, "no prompt, even on a terminal")
	assert.Contains(t, stderr, "no release in the tags; pass --release ID or --local")
	code, _, stderr = e.cmd(t, "tag", "--write-toml", "--local", other)
	assert.Equal(t, exitOK, code, stderr)
	assert.Contains(t, readFile(t, filepath.Join(other, "turnip.toml")), `mb_release = ""`)
}
