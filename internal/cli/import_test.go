package cli

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/alecthomas/assert/v2"

	"github.com/belak/turnip/internal/crash"
	"github.com/belak/turnip/internal/fixture"
	"github.com/belak/turnip/internal/testkit"
)

func importEnv(t *testing.T) (*env, *mbServer, string, string) {
	t.Helper()
	e := newEnv(t)
	srv := newMBServer(t)
	srv.add(testkit.Release(1, testkit.ReleaseOpts{Tracks: 2, Titles: []string{"So What", "Blue in Green"}}))
	src := e.rip(t, "kob", 2, "MUSICBRAINZ_ALBUMID", testkit.MBID(1))
	fixture.WriteFile(t, filepath.Join(src, "rip.log"), []byte("log"))
	fixture.WriteFile(t, filepath.Join(src, "list.m3u"), []byte("m3u"))
	return e, srv, src, filepath.Join(e.root, "Artist", "Album (2000)")
}

func TestImport(t *testing.T) {
	e, _, src, target := importEnv(t)
	before := hashTree(t, src)

	code, out, stderr := e.cmd(t, "import", "-n", src)
	assert.Equal(t, exitPending, code, stderr)
	assert.Contains(t, out, "copy "+src+"/ → "+target+"/")
	assert.Contains(t, out, "also copied: rip.log\n")
	assert.Contains(t, out, "not copied: list.m3u (excluded by [sidecars])")
	entries, err := os.ReadDir(e.root)
	assert.NoError(t, err)
	assert.Equal(t, 0, len(entries), "-n writes nothing under the root")

	code, out, stderr = e.answer(t, "a\n", "import", src)
	assert.Equal(t, exitOK, code, stderr)
	assert.Contains(t, stderr, "copying 1/")
	assert.Contains(t, out, src+": imported to "+target+"/")
	assert.Equal(t, before, hashTree(t, src), "the source is never modified")
	assert.Equal(t, []string{"So What"}, readTags(t, filepath.Join(target, "01. So What.flac"))["TITLE"])
	assert.Equal(t, "log", readFile(t, filepath.Join(target, "rip.log")))
	_, err = os.Stat(filepath.Join(target, "list.m3u"))
	assert.True(t, os.IsNotExist(err), "the sidecar filter drops playlists")
	_, err = os.Stat(filepath.Join(e.root, ".turnip-staging"))
	assert.True(t, os.IsNotExist(err), "staging is gone")

	code, out, _ = e.cmd(t, "fix", target)
	assert.Equal(t, exitOK, code)
	assert.Equal(t, target+": up to date\n", out)
}

func TestImportMove(t *testing.T) {
	e, _, src, target := importEnv(t)
	code, out, stderr := e.answer(t, "a\n", "import", "--move", src)
	assert.Equal(t, exitOK, code, stderr)
	assert.Contains(t, out, src+": copied files removed")
	assert.Contains(t, out, src+": left in place, not imported: list.m3u")
	entries, err := os.ReadDir(src)
	assert.NoError(t, err)
	assert.Equal(t, 1, len(entries))
	_, err = os.Stat(filepath.Join(target, "02. Blue in Green.flac"))
	assert.NoError(t, err)
}

func TestImportKeep(t *testing.T) {
	e, _, src, target := importEnv(t)
	assert.NoError(t, os.WriteFile(filepath.Join(src, "list.m3u"), nil, 0o644))
	writeAlbum(t, src, 2, "MUSICBRAINZ_ALBUMID", testkit.MBID(1), "GENRE", "Jazz")
	code, _, stderr := e.answer(t, "a\n", "import", "--keep", "genre", src)
	assert.Equal(t, exitOK, code, stderr)
	assert.Equal(t, []string{"Jazz"}, readTags(t, filepath.Join(target, "01. So What.flac"))["GENRE"])
	assert.Contains(t, readFile(t, filepath.Join(target, "turnip.toml")), "[album]\ngenre = \"Jazz\"\n")
	_, err := os.Stat(filepath.Join(src, "turnip.toml"))
	assert.True(t, os.IsNotExist(err), "the source gets no turnip.toml")
}

func TestImportUnderRoot(t *testing.T) {
	e := newEnv(t)
	dir := filepath.Join(e.root, "x")
	writeAlbum(t, dir, 1)
	code, _, stderr := e.cmd(t, "import", dir)
	assert.Equal(t, exitUsage, code)
	assert.Contains(t, stderr, "is already under the root")
	assert.Contains(t, stderr, "run turnip fix")
}

func TestImportTargetTaken(t *testing.T) {
	e, _, src, target := importEnv(t)
	writeAlbum(t, target, 1, "TITLE", "Other", "TRACKNUMBER", "7")
	code, _, stderr := e.cmd(t, "import", "-n", src)
	assert.Equal(t, exitFailure, code)
	assert.Contains(t, stderr, target+"/ already exists and holds other audio than "+src+"/")
}

// TestImportCrashAfterMove kills import once the copy is at its target,
// before --move. Running import again finds the album already imported,
// finishes it there, and removes the source.
func TestImportCrashAfterMove(t *testing.T) {
	e, _, src, target := importEnv(t)
	e.crashAt(t, crash.AlbumMoved, "a\n", "import", "--move", src)
	_, err := os.Stat(filepath.Join(target, "01. So What.flac"))
	assert.NoError(t, err)
	_, err = os.Stat(filepath.Join(src, "01 song1.flac"))
	assert.NoError(t, err, "the source is still there")

	code, out, stderr := e.answer(t, "a\n", "import", "--move", src)
	assert.Equal(t, exitOK, code, stderr)
	assert.Contains(t, out, "already imported to "+target+"/; finishing there")
	assert.Contains(t, out, src+": copied files removed")
}

// TestImportCrashInStaging kills import after the copy is staged. -n
// leaves the leftover alone; the next run replaces it and imports again.
func TestImportCrashInStaging(t *testing.T) {
	e, _, src, target := importEnv(t)
	e.crashAt(t, crash.ImportStaged, "a\n", "import", src)
	staging, err := os.ReadDir(filepath.Join(e.root, ".turnip-staging"))
	assert.NoError(t, err)
	assert.Equal(t, 1, len(staging))

	code, _, stderr := e.cmd(t, "import", "-n", src)
	assert.Equal(t, exitPending, code, stderr)
	staging, err = os.ReadDir(filepath.Join(e.root, ".turnip-staging"))
	assert.NoError(t, err)
	assert.Equal(t, 1, len(staging), "-n writes nothing under the root")

	code, _, stderr = e.answer(t, "a\n", "import", src)
	assert.Equal(t, exitOK, code, stderr)
	_, err = os.Stat(filepath.Join(target, "01. So What.flac"))
	assert.NoError(t, err)
	_, err = os.Stat(filepath.Join(e.root, ".turnip-staging"))
	assert.True(t, os.IsNotExist(err))
}

// TestImportCopyPlansDifferently excludes a sidecar the source's plan
// chose as the cover: the copy's plan differs, so it is shown again
// before anything is applied.
func TestImportCopyPlansDifferently(t *testing.T) {
	e, _, src, target := importEnv(t)
	e.writeConfig(t, "[sidecars]\nexclude = [\"folder.jpg\"]\n")
	fixture.WriteJPEG(t, filepath.Join(src, "folder.jpg"), 300, 300)

	code, _, stderr := e.answer(t, "a\nq\n", "import", src)
	assert.Equal(t, exitOK, code, stderr)
	assert.Contains(t, stderr, "nothing written")
	entries, err := os.ReadDir(e.root)
	assert.NoError(t, err)
	assert.Equal(t, 0, len(entries), "quitting removes the staged copy")

	code, out, stderr := e.answer(t, "a\na\n", "import", src)
	assert.Equal(t, exitOK, code, stderr)
	assert.Contains(t, stderr, "the copy plans differently from the source")
	assert.Contains(t, out, "cover.jpg from folder.jpg")
	assert.Contains(t, out, "no cover file, and no image to make one from")
	_, err = os.Stat(filepath.Join(target, "cover.jpg"))
	assert.True(t, os.IsNotExist(err))
	_, err = os.Stat(filepath.Join(target, "01. So What.flac"))
	assert.NoError(t, err)
}
