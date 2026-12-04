package cli

import (
	"testing"

	"github.com/alecthomas/assert/v2"
)

// importOne imports a tagged rip of release 1 without a terminal.
func (e *env) importOne(t *testing.T, mbs *mbServer, extra ...string) {
	t.Helper()
	mbs.add(release(1, relOpts{}))
	src := e.rip(t, "a", 2, append([]string{"MUSICBRAINZ_ALBUMID", mbid(1)}, extra...)...)
	code, stdout, stderr := e.cmd(t, "import", src)
	assert.Equal(t, exitOK, code, "stdout: %s\nstderr: %s", stdout, stderr)
}

func TestEditOverride(t *testing.T) {
	e := newEnv(t)
	mbs := newMBServer(t)
	e.importOne(t, mbs)

	seen := editor(t, replace(`"Album"`, `"Better"`), replace(`"Better"`, `"Album"`))
	code, stdout, stderr := e.answer(t, "a\n", "edit", e.master+"/"+imported)
	assert.Equal(t, exitOK, code, "stdout: %s\nstderr: %s", stdout, stderr)
	assert.Contains(t, seen(0), `= "`+imported+`"                   # read-only`)
	assert.Contains(t, stdout, "ALBUM  Album  →  Better  override")
	assert.Contains(t, stdout, "fixed Artist/Better (2000)/")
	assert.Equal(t, []string{"Better"}, e.readTags(t, "Artist/Better (2000)/01. Track 1.flac")["ALBUM"])
	al := e.albums(t)[0]
	assert.True(t, al.Tracks[0].Fields["album"].Override)

	// Setting it back drops the override.
	code, stdout, stderr = e.answer(t, "a\n", "edit", e.master+"/Artist/Better (2000)")
	assert.Equal(t, exitOK, code, "stdout: %s\nstderr: %s", stdout, stderr)
	assert.Contains(t, seen(1), `# MB: "Album"`)
	al = e.albums(t)[0]
	assert.False(t, al.Tracks[0].Fields["album"].Override)
	assert.Equal(t, imported, al.Path)
}

func TestEditUnchangedAndQuit(t *testing.T) {
	e := newEnv(t)
	mbs := newMBServer(t)
	e.importOne(t, mbs)
	before := e.snapshot(t)

	editor(t)
	code, stdout, _ := e.answer(t, "", "edit", e.master+"/"+imported)
	assert.Equal(t, exitOK, code)
	assert.Contains(t, stdout, "no changes")

	editor(t, replace(`"Album"`, `"Better"`))
	code, _, _ = e.answer(t, "q\n", "edit", e.master+"/"+imported)
	assert.Equal(t, exitOK, code)
	assert.Equal(t, before, e.snapshot(t))
	assert.False(t, e.albums(t)[0].Tracks[0].Fields["album"].Override)

	code, _, stderr := e.cmd(t, "edit", e.master+"/"+imported)
	assert.Equal(t, exitUsage, code)
	assert.Contains(t, stderr, "not a terminal")
}

func TestEditErrorsReopen(t *testing.T) {
	e := newEnv(t)
	mbs := newMBServer(t)
	e.importOne(t, mbs)
	seen := editor(t,
		replace(`"Album"`, `"Better"`+"\nmood = \"blue\""),
		replace(`mood = "blue"`, ``),
	)
	code, stdout, stderr := e.answer(t, "a\n", "edit", e.master+"/"+imported)
	assert.Equal(t, exitOK, code, "stdout: %s\nstderr: %s", stdout, stderr)
	assert.Contains(t, seen(1), `# error: `+imported+`: unknown field "mood"`)
	assert.Contains(t, seen(1), `"Better"`, "edits are kept")
	assert.Contains(t, stdout, "fixed Artist/Better (2000)/")
}

func TestEditRelease(t *testing.T) {
	e := newEnv(t)
	mbs := newMBServer(t)
	e.importOne(t, mbs)
	mbs.add(release(2, relOpts{title: "Other"}))

	editor(t, replace(mbid(1), mbid(2), `"Album"`, `"Album"`+"\ngenre = \"Jazz\""))
	code, stdout, stderr := e.answer(t, "a\n", "edit", e.master+"/"+imported)
	assert.Equal(t, exitOK, code, "stdout: %s\nstderr: %s", stdout, stderr)
	al := e.albums(t)[0]
	assert.Equal(t, mbid(2), al.ReleaseID)
	assert.Equal(t, "Artist/Other (2000)", al.Path)
	assert.True(t, al.Tracks[0].Fields["genre"].Override, "the new override stays")
	assert.False(t, al.Tracks[0].Fields["album"].Override, "album follows the new release")
	tags := e.readTags(t, "Artist/Other (2000)/01. Track 1.flac")
	assert.Equal(t, []string{mbid(2)}, tags["MUSICBRAINZ_ALBUMID"])
	assert.Equal(t, []string{"Jazz"}, tags["GENRE"])

	// Release 1 is no longer used, so it leaves the cache.
	mbs.add(release(3, relOpts{tracks: 3}))
	editor(t, replace(mbid(2), mbid(3)), replace(mbid(3), ""))
	code, _, stderr = e.answer(t, "a\n", "edit", e.master+"/Artist/Other (2000)")
	assert.Equal(t, exitOK, code, stderr)
	assert.Contains(t, stderr, `track 1-3 "Track 3" has no file`)
	assert.True(t, e.albums(t)[0].Local(), "an empty release makes it local")
	assert.Equal(t, "Artist/Other (2000)", e.albums(t)[0].Path, "keeping its values")
}

func TestFixEdit(t *testing.T) {
	e := newEnv(t)
	e.local(t, "rips/a", 1)
	editor(t, replace(`"Album"`, `"Edited"`))
	code, stdout, stderr := e.answer(t, "e\na\n", "fix")
	assert.Equal(t, exitOK, code, "stdout: %s\nstderr: %s", stdout, stderr)
	assert.True(t, e.exists("Artist/Edited (2000)/01. Song 1.flac"))
	assert.Contains(t, stdout, "1 album fixed")
}

func TestImportEdit(t *testing.T) {
	e := newEnv(t)
	mbs := newMBServer(t)
	mbs.add(release(1, relOpts{}))
	src := e.rip(t, "a", 2, "MUSICBRAINZ_ALBUMID", mbid(1), "GENRE", "Jazz")
	seen := editor(t, replace("# genre", "genre"))
	code, stdout, stderr := e.answer(t, "e\na\n", "import", src)
	assert.Equal(t, exitOK, code, "stdout: %s\nstderr: %s", stdout, stderr)
	assert.Contains(t, seen(0), "# from the rip; uncomment to keep")
	assert.Equal(t, []string{"Jazz"}, e.readTags(t, imported+"/01. Track 1.flac")["GENRE"])
	assert.True(t, e.albums(t)[0].Tracks[0].Fields["genre"].Override)
}
