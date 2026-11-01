package cli

import (
	"path/filepath"
	"testing"

	"github.com/alecthomas/assert/v2"

	"github.com/belak/turnip/internal/catalog"
)

// One album per release: A is imported on release 1 and edited to another
// album title, which moves it out of the way, so a second rip of release 1
// would not collide with it by path.
const (
	sharedA   = "Artist/Better (2000)"
	sharedErr = "release 00000000-0000-4000-8000-000000000001 is already in the library as Artist/Better (2000)/"
)

// importMoved imports A on release 1 and moves it to sharedA.
func (e *env) importMoved(t *testing.T, mbs *mbServer) {
	t.Helper()
	e.importOne(t, mbs)
	editor(t, replace(`"Album"`, `"Better"`))
	code, stdout, stderr := e.answer(t, "a\n", "edit", filepath.Join(e.master, imported))
	assert.Equal(t, exitOK, code, "stdout: %s\nstderr: %s", stdout, stderr)
}

// album returns the library album at rel.
func (e *env) album(t *testing.T, rel string) *catalog.Album {
	t.Helper()
	for _, al := range e.albums(t) {
		if al.Path == rel {
			return al
		}
	}
	t.Fatalf("no album at %s", rel)
	return nil
}

// assertOnlyA checks that the library holds A alone, unchanged, and that
// nothing was copied to the default path.
func (e *env) assertOnlyA(t *testing.T) {
	t.Helper()
	als := e.albums(t)
	assert.Equal(t, 1, len(als))
	assert.Equal(t, sharedA, als[0].Path)
	assert.Equal(t, mbid(1), als[0].ReleaseID)
	assert.False(t, e.exists(imported))
}

func TestSharedReleaseTag(t *testing.T) {
	e := newEnv(t)
	mbs := newMBServer(t)
	e.importMoved(t, mbs)
	before := hashTree(t, filepath.Join(e.master, sharedA))

	src := e.rip(t, "b", 2, "MUSICBRAINZ_ALBUMID", mbid(1))
	code, stdout, stderr := e.answer(t, "s\n", "import", src)
	assert.Equal(t, exitOK, code, "stdout: %s\nstderr: %s", stdout, stderr)
	assert.Contains(t, stderr, sharedErr)
	assert.Contains(t, stderr, "[d] different match")
	assert.Contains(t, stdout, "0 albums imported, 1 album skipped")
	e.assertOnlyA(t)
	assert.Equal(t, before, hashTree(t, filepath.Join(e.master, sharedA)))
}

func TestSharedReleaseFlag(t *testing.T) {
	e := newEnv(t)
	mbs := newMBServer(t)
	e.importMoved(t, mbs)

	src := e.rip(t, "b", 2)
	code, stdout, stderr := e.answer(t, "s\n", "import", "--release", mbid(1), src)
	assert.Equal(t, exitOK, code, "stdout: %s\nstderr: %s", stdout, stderr)
	assert.Contains(t, stderr, sharedErr)
	assert.Contains(t, stdout, "0 albums imported, 1 album skipped")
	e.assertOnlyA(t)
}

// A second rip of a release already in the library imports local.
func TestSharedReleaseLocal(t *testing.T) {
	e := newEnv(t)
	mbs := newMBServer(t)
	e.importMoved(t, mbs)

	src := e.rip(t, "b", 2, "MUSICBRAINZ_ALBUMID", mbid(1))
	code, stdout, stderr := e.answer(t, "l\na\n", "import", src)
	assert.Equal(t, exitOK, code, "stdout: %s\nstderr: %s", stdout, stderr)
	assert.Contains(t, stderr, sharedErr)
	assert.Contains(t, stdout, "1 album imported")
	b := e.album(t, imported)
	assert.True(t, b.Local())
	assert.Equal(t, mbid(1), e.album(t, sharedA).ReleaseID)
}

func TestSharedReleaseEdit(t *testing.T) {
	e := newEnv(t)
	mbs := newMBServer(t)
	e.importMoved(t, mbs)
	e.local(t, "Other/Local (2000)", 2)

	seen := editor(t, replace(`release = "" makes`, `release makes`, `""`, `"`+mbid(1)+`"`), replace(`"`+mbid(1)+`"`, `""`))
	code, stdout, stderr := e.answer(t, "", "edit", filepath.Join(e.master, "Other/Local (2000)"))
	assert.Equal(t, exitOK, code, "stdout: %s\nstderr: %s", stdout, stderr)
	assert.Contains(t, stderr, "Other/Local (2000): "+sharedErr)
	assert.Contains(t, seen(1), sharedErr)
	assert.NotContains(t, stdout, "fixed")
	assert.True(t, e.album(t, "Other/Local (2000)").Local())
	assert.Equal(t, mbid(1), e.album(t, sharedA).ReleaseID)
}

// Import's edit refuses the release too, before anything is written.
func TestSharedReleaseImportEdit(t *testing.T) {
	e := newEnv(t)
	mbs := newMBServer(t)
	e.importMoved(t, mbs)

	src := e.rip(t, "b", 2)
	seen := editor(t, replace(`release = "" makes`, `release makes`, `""`, `"`+mbid(1)+`"`), replace(`"`+mbid(1)+`"`, `""`))
	code, stdout, stderr := e.answer(t, "e\ns\n", "import", "--local", src)
	assert.Equal(t, exitOK, code, "stdout: %s\nstderr: %s", stdout, stderr)
	assert.Contains(t, seen(1), sharedErr)
	assert.Contains(t, stdout, "0 albums imported, 1 album skipped")
	e.assertOnlyA(t)
}

// Local albums have no release, so any number of them coexist.
func TestSharedReleaseLocals(t *testing.T) {
	e := newEnv(t)
	src := e.rip(t, "a", 1)
	code, stdout, stderr := e.answer(t, "a\n", "import", "--local", src)
	assert.Equal(t, exitOK, code, "stdout: %s\nstderr: %s", stdout, stderr)
	src = e.rip(t, "b", 1, "ALBUM", "Second")
	code, stdout, stderr = e.answer(t, "a\n", "import", "--local", src)
	assert.Equal(t, exitOK, code, "stdout: %s\nstderr: %s", stdout, stderr)
	als := e.albums(t)
	assert.Equal(t, 2, len(als))
	assert.True(t, als[0].Local() && als[1].Local())
}
