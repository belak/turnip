package cli

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/alecthomas/assert/v2"

	"github.com/belak/turnip/internal/art"
	"github.com/belak/turnip/internal/crash"
	"github.com/belak/turnip/internal/fixture"
	"github.com/belak/turnip/internal/marker"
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
	assert.Contains(t, out, "warning: skipped by import.*_sidecars: list.m3u\n")
	assert.Contains(t, out, "ALBUM (every track)\n  ALBUM: = Album\n", "import lists the tags that stay")
	assert.Contains(t, out, "STEPS\n  copy      2 tracks from the rip\n  copy      rip.log\n")
	assert.Contains(t, out, "  move      album to "+target+"/\n")
	assert.Equal(t, []string{marker.Library}, dirNames(t, e.root), "-n writes nothing under the root")

	// -v logs every file on lines of their own, with no live line.
	code, out, stderr = e.answer(t, "a\n", "-v", "import", src)
	assert.Equal(t, exitOK, code, stderr)
	assert.Contains(t, stderr, "  copy 1/2 01 song1.flac\n")
	assert.Contains(t, stderr, "  copy 1/1 rip.log\n")
	assert.Contains(t, stderr, "  write 2/2 02 song2.flac\n")
	assert.Contains(t, squash(stderr), "[ OK ] copy 2 tracks\n")
	assert.Contains(t, squash(stderr), "[ OK ] copy rip.log\n")
	assert.NotContains(t, stderr, "\r")
	assert.Contains(t, out, "imported: "+target+"/\n")
	assert.Equal(t, before, hashTree(t, src), "the source is never modified")
	assert.Equal(t, []string{"So What"}, readTags(t, filepath.Join(target, "01. So What.flac"))["TITLE"])
	assert.Equal(t, "log", readFile(t, filepath.Join(target, "rip.log")))
	_, err := os.Stat(filepath.Join(target, "list.m3u"))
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
	assert.Contains(t, squash(stderr), "[ OK ] cleanup 3 files from the rip\n")
	assert.Contains(t, out, "left in the rip: list.m3u\n")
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
// before --move. Running import again finds the album already imported
// and stops, leaving the rip.
func TestImportCrashAfterMove(t *testing.T) {
	e, _, src, target := importEnv(t)
	e.crashAt(t, crash.AlbumMoved, "a\n", "import", "--move", src)
	_, err := os.Stat(filepath.Join(target, "01. So What.flac"))
	assert.NoError(t, err)

	code, _, stderr := e.answer(t, "a\n", "import", "--move", src)
	assert.Equal(t, exitFailure, code)
	assert.Contains(t, stderr, src+": already imported to "+target+"/; nothing done")
	_, err = os.Stat(filepath.Join(src, "01 song1.flac"))
	assert.NoError(t, err, "the source is still there")
}

// TestImportChooseAgain picks another release than the tags' from the
// change screen; the copy is planned and tagged against it.
func TestImportChooseAgain(t *testing.T) {
	e, srv, src, target := importEnv(t)
	srv.add(testkit.Release(2, testkit.ReleaseOpts{Tracks: 2, Titles: []string{"Other", "Blue"}}))
	code, out, stderr := e.answer(t, "r\n"+testkit.MBID(2)+"\na\n", "import", src)
	assert.Equal(t, exitOK, code, stderr)
	assert.Contains(t, out, "imported: "+target+"/\n")
	got := readTags(t, filepath.Join(target, "01. Other.flac"))
	assert.Equal(t, []string{"Other"}, got["TITLE"])
	assert.Equal(t, []string{testkit.MBID(2)}, got["MUSICBRAINZ_ALBUMID"])
}

// TestImportDiscPerFolder imports a rip split into folders, without
// DISCNUMBER tags, only with --disc-per-folder: the folders give the discs
// in name order, the tracks land in the album directory, and each folder
// keeps its sidecars.
func TestImportDiscPerFolder(t *testing.T) {
	e := newEnv(t)
	srv := newMBServer(t)
	r := testkit.Release(1, testkit.ReleaseOpts{Titles: []string{"One", "Two"}})
	disc2 := testkit.Release(1, testkit.ReleaseOpts{Titles: []string{"Three", "Four"}}).Media[0]
	disc2.Position = 2
	for i := range disc2.Tracks {
		disc2.Tracks[i].ID += "-d2"
		disc2.Tracks[i].Recording.ID += "-d2"
	}
	r.Media = append(r.Media, disc2)
	srv.add(r)
	src := filepath.Join(e.dir, "rips", "two discs")
	for d, folder := range []string{"CD1", "CD2"} {
		for n := 1; n <= 2; n++ {
			tags := fixture.Tags("ALBUMARTIST", "Artist", "ALBUM", "Album", "TRACKNUMBER", fmt.Sprint(n),
				"MUSICBRAINZ_ALBUMID", testkit.MBID(1))
			fixture.FLAC{Tags: tags, Tone: 400 + 100*d + 37*n}.Write(t, filepath.Join(src, folder, fmt.Sprintf("%02d.flac", n)))
		}
		fixture.WriteFile(t, filepath.Join(src, folder, "rip.log"), []byte("log "+folder))
	}
	target := filepath.Join(e.root, "Artist", "Album (2000)")

	code, _, stderr := e.cmd(t, "import", "-n", src)
	assert.Equal(t, exitFailure, code)
	assert.Contains(t, stderr, "import with --disc-per-folder")

	code, out, stderr := e.answer(t, "a\n", "import", "--disc-per-folder", src)
	assert.Equal(t, exitOK, code, stderr)
	assert.Contains(t, out, "imported: "+target+"/\n")
	for name, want := range map[string]string{"1.01. One.flac": "1", "1.02. Two.flac": "1", "2.01. Three.flac": "2", "2.02. Four.flac": "2"} {
		assert.Equal(t, []string{want}, readTags(t, filepath.Join(target, name))["DISCNUMBER"], name)
	}
	assert.Equal(t, "log CD1", readFile(t, filepath.Join(target, "CD1", "rip.log")))
	assert.Equal(t, "log CD2", readFile(t, filepath.Join(target, "CD2", "rip.log")))

	code, out, _ = e.cmd(t, "fix", target)
	assert.Equal(t, exitOK, code)
	assert.Equal(t, target+": up to date\n", out)
}

// TestImportMoveConfig moves by import.move, which --copy overrides for
// one run; --move with --copy is a usage error.
func TestImportMoveConfig(t *testing.T) {
	e, _, src, _ := importEnv(t)
	e.writeConfig(t, "[import]\nmove = true\n")
	code, _, stderr := e.cmd(t, "import", "--move", "--copy", "-n", src)
	assert.Equal(t, exitUsage, code)
	assert.Contains(t, stderr, "--move and --copy are mutually exclusive")

	code, out, stderr := e.cmd(t, "import", "--copy", "-n", src)
	assert.Equal(t, exitPending, code, stderr)
	assert.NotContains(t, out, "cleanup", "--copy keeps the rip")

	code, _, stderr = e.answer(t, "a\n", "import", src)
	assert.Equal(t, exitOK, code, stderr)
	assert.Contains(t, squash(stderr), "[ OK ] cleanup 3 files from the rip\n")
	_, err := os.Stat(filepath.Join(src, "01 song1.flac"))
	assert.True(t, os.IsNotExist(err), "import.move removes the copied files")
}

// TestImportAlreadyImported finds a rip already in the library where its
// own tags put it, before asking for a release, and leaves the rip.
func TestImportAlreadyImported(t *testing.T) {
	e := newEnv(t)
	src := e.rip(t, "a", 2)
	code, _, stderr := e.answer(t, "a\n", "import", "--local", src)
	assert.Equal(t, exitOK, code, stderr)
	target := filepath.Join(e.root, "Artist", "Album (2000)")

	// No release in the tags, and no terminal to ask on: found anyway.
	code, _, stderr = e.cmd(t, "import", "--move", src)
	assert.Equal(t, exitFailure, code)
	assert.Contains(t, stderr, src+": already imported to "+target+"/; nothing done")
	_, err := os.Stat(filepath.Join(src, "01 song1.flac"))
	assert.NoError(t, err, "the rip is left alone")

	code, _, stderr = e.cmd(t, "import", filepath.Join(e.dir, "rips", "missing"))
	assert.Equal(t, exitUsage, code)
	assert.Contains(t, stderr, filepath.Join(e.dir, "rips", "missing")+": no such file or directory")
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

// TestImportCover takes the cover from an image the sidecar filter excludes: art
// owns it, so it becomes the target's cover.jpg, is not copied as a
// sidecar, and --move removes it from the rip.
func TestImportCover(t *testing.T) {
	e, _, src, target := importEnv(t)
	e.writeConfig(t, "[import]\nexclude_sidecars = [\"folder.jpg\"]\n")
	folder := fixture.JPEG(t, 300, 300)
	fixture.WriteFile(t, filepath.Join(src, "folder.jpg"), folder)

	code, out, stderr := e.answer(t, "a\n", "import", "--move", src)
	assert.Equal(t, exitOK, code, stderr)
	assert.Contains(t, out, "source: folder.jpg, 300x300 JPEG\n  target: cover.jpg\n")
	assert.NotContains(t, out, "folder.jpg (excluded", "art's image is not a sidecar")
	assert.Equal(t, string(folder), readFile(t, filepath.Join(target, "cover.jpg")))
	_, err := os.Stat(filepath.Join(target, "folder.jpg"))
	assert.True(t, os.IsNotExist(err), "the image itself is not copied")
	_, err = os.Stat(filepath.Join(src, "folder.jpg"))
	assert.True(t, os.IsNotExist(err), "--move removes what art used")
}

// TestImportLargerCover replaces the rip's small cover with the Cover Art
// Archive's larger front; the copy plans the same, so the import goes
// through.
func TestImportLargerCover(t *testing.T) {
	e, srv, src, target := importEnv(t)
	srv.cover(testkit.MBID(1), fixture.JPEG(t, 1200, 1200))
	fixture.WriteFile(t, filepath.Join(src, "cover.jpg"), fixture.JPEG(t, 300, 300))

	code, out, stderr := e.answer(t, "a\n", "import", src)
	assert.Equal(t, exitOK, code, stderr)
	assert.Contains(t, out, "target: cover.jpg, replacing the rip's cover.jpg (300x300 JPEG)\n")
	info, err := art.Inspect([]byte(readFile(t, filepath.Join(target, "cover.jpg"))))
	assert.NoError(t, err)
	assert.Equal(t, 1200, info.Width)
}

// TestImportRipChanged changes a rip file while the screen is open (from
// $EDITOR, saving nothing): the copy no longer plans as reviewed, so
// nothing is applied and the staged copy is removed.
func TestImportRipChanged(t *testing.T) {
	e, _, src, target := importEnv(t)
	t.Setenv("EDITOR", fmt.Sprintf("metaflac --remove-tag=TITLE --set-tag=TITLE=Changed '%s'; true",
		filepath.Join(src, "01 song1.flac")))

	code, _, stderr := e.answer(t, "e\na\n", "import", src)
	assert.Equal(t, exitFailure, code, stderr)
	assert.Contains(t, stderr, src+" changed since it was reviewed; nothing was applied")
	_, err := os.Stat(target)
	assert.True(t, os.IsNotExist(err))
	assert.Equal(t, []string{marker.Library}, dirNames(t, e.root), "the staged copy is removed")
}

// TestImportCompress compresses the copy, unless --no-compress.
func TestImportCompress(t *testing.T) {
	e := newEnv(t)
	src := e.rip(t, "a", 2)
	code, out, stderr := e.cmd(t, "import", "-n", "--local", src)
	assert.Equal(t, exitPending, code, stderr)
	assert.Contains(t, out, "  compress  2 files with flac -8\n")
	code, out, stderr = e.cmd(t, "import", "-n", "--local", "--no-compress", src)
	assert.Equal(t, exitPending, code, stderr)
	assert.NotContains(t, out, "compress  ")

	code, _, stderr = e.answer(t, "a\n", "import", "--local", src)
	assert.Equal(t, exitOK, code, stderr)
	assert.Contains(t, squash(stderr), "[ OK ] compress 2 files with flac -8")
	code, out, _ = e.cmd(t, "compress", filepath.Join(e.root, "Artist", "Album (2000)"))
	assert.Equal(t, exitOK, code)
	assert.Contains(t, out, "up to date", "the copy was compressed")
}

// TestImportMP3 imports an MP3 as one of the album's tracks, not as a
// sidecar.
func TestImportMP3(t *testing.T) {
	e := newEnv(t)
	src := e.rip(t, "a", 1)
	fixture.FLAC{Tags: fixture.Tags("ALBUMARTIST", "Artist", "ARTIST", "Artist", "ALBUM", "Album", "DATE", "2000",
		"TITLE", "Bonus", "TRACKNUMBER", "2"), Tone: 800}.WriteMP3(t, filepath.Join(src, "02 bonus.mp3"))
	code, out, stderr := e.answer(t, "a\n", "import", "--local", src)
	assert.Equal(t, exitOK, code, stderr)
	assert.Contains(t, out, "02 bonus.mp3 -> 02. Bonus.mp3 (MP3)")
	assert.Contains(t, out, "copy      2 tracks from the rip")
	got := readTags(t, filepath.Join(e.root, "Artist", "Album (2000)", "02. Bonus.mp3"))
	assert.Equal(t, []string{"Bonus"}, got["TITLE"])
}
