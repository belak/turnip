package cli

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/alecthomas/assert/v2"

	"github.com/belak/turnip/internal/art"
	"github.com/belak/turnip/internal/catalog"
	"github.com/belak/turnip/internal/crash"
	"github.com/belak/turnip/internal/db"
	"github.com/belak/turnip/internal/fixture"
	"github.com/belak/turnip/internal/fsafe"
	"github.com/belak/turnip/internal/tags"
)

// albums loads the library.
func (e *env) albums(t *testing.T) []*catalog.Album {
	t.Helper()
	ctx := context.Background()
	d, err := db.Open(ctx, filepath.Join(e.dir, "data", "turnip", "turnip.db"))
	assert.NoError(t, err)
	defer d.Close()
	albums, err := catalog.Load(ctx, d.Q)
	assert.NoError(t, err)
	return albums
}

func (e *env) readTags(t *testing.T, rel string) map[string][]string {
	t.Helper()
	f, err := tags.Read(filepath.Join(e.master, rel))
	assert.NoError(t, err)
	return f.Tags
}

const imported = "Artist/Album (2000)"

func TestImportCopy(t *testing.T) {
	e := newEnv(t)
	mbs := newMBServer(t)
	mbs.add(release(1, relOpts{}))
	src := e.rip(t, "a", 2, "MUSICBRAINZ_ALBUMID", mbid(1), "GENRE", "Jazz", "COMMENT", "EAC")
	fixture.WriteFile(t, filepath.Join(src, "rip.log"), []byte("log"))
	fixture.WriteFile(t, filepath.Join(src, "list.m3u"), []byte("x"))
	before := hashTree(t, src)

	code, stdout, stderr := e.answer(t, "a\n", "import", src)
	assert.Equal(t, exitOK, code, "stdout: %s\nstderr: %s", stdout, stderr)
	for _, want := range []string{
		"Album · Artist · 2000 US · CAT-1",
		"2 files → 2 tracks",
		"→  " + imported + "/",
		"01 song1.flac  →  01. Track 1.flac",
		"Song 1  →  Track 1  MB",
		"GENRE    Jazz  " + "! no MusicBrainz value; lost unless kept (e)",
		"ReplayGain: measured for 2 tracks",
		"imported " + imported + "/",
		"1 album imported, 0 albums skipped",
	} {
		assert.Contains(t, stdout, want)
	}
	assert.Contains(t, stderr, "[a] apply  [e] edit tags  [d] different match  [l] local  [s] skip  [v] show all")

	assert.Equal(t, before, hashTree(t, src), "the source is never modified")
	assert.True(t, e.exists(imported+"/rip.log"))
	assert.False(t, e.exists(imported+"/list.m3u"), "excluded sidecars are not copied")
	got := e.readTags(t, imported+"/01. Track 1.flac")
	assert.Equal(t, []string{"Track 1"}, got["TITLE"])
	assert.Equal(t, []string{mbid(1)}, got["MUSICBRAINZ_ALBUMID"])
	assert.Equal(t, []string{"1999"}, got["ORIGINALDATE"])
	assert.Zero(t, got["GENRE"])
	assert.Zero(t, got["COMMENT"])
	assert.Equal(t, 1, len(got["REPLAYGAIN_TRACK_GAIN"]))

	albums := e.albums(t)
	assert.Equal(t, 1, len(albums))
	assert.Equal(t, mbid(1), albums[0].ReleaseID)
	assert.Equal(t, 0, len(albums[0].Tracks[0].Overrides()))

	// A second run skips it, without a request.
	n := len(mbs.requests())
	code, stdout, _ = e.answer(t, "", "import", src)
	assert.Equal(t, exitOK, code)
	assert.Contains(t, stdout, "already imported, as "+imported)
	assert.Equal(t, n, len(mbs.requests()))

	// fix finds nothing to change.
	_, stdout, _ = e.cmd(t, "fix", "-n")
	assert.Contains(t, stdout, "1 album unchanged")
}

func TestImportPromptsForRelease(t *testing.T) {
	e := newEnv(t)
	mbs := newMBServer(t)
	mbs.add(release(1, relOpts{tracks: 3}))
	mbs.add(release(2, relOpts{title: "Right"}))
	src := e.rip(t, "a", 2)

	input := "nonsense\nhttps://musicbrainz.org/release/" + mbid(1) + "\nd\n" + mbid(2) + "\na\n"
	code, stdout, stderr := e.answer(t, input, "import", src)
	assert.Equal(t, exitOK, code, "stdout: %s\nstderr: %s", stdout, stderr)
	assert.Contains(t, stderr, "is not a MusicBrainz release ID or URL")
	assert.Contains(t, stderr, `track 1-3 "Track 3" has no file`)
	assert.Contains(t, stderr, "[d] different match  [l] local  [s] skip")
	assert.True(t, e.exists("Artist/Right (2000)/01. Track 1.flac"))
}

func TestImportDryRunNoTerminal(t *testing.T) {
	e := newEnv(t)
	mbs := newMBServer(t)
	mbs.add(release(1, relOpts{}))
	e.rip(t, "tagged", 2, "MUSICBRAINZ_ALBUMID", mbid(1))
	untagged := e.rip(t, "untagged", 2, "ALBUM", "Other")

	code, stdout, stderr := e.cmd(t, "import", "-n", filepath.Join(e.dir, "rips"))
	assert.Equal(t, exitFailure, code, "stdout: %s\nstderr: %s", stdout, stderr)
	assert.Contains(t, stdout, "→  "+imported+"/")
	assert.Contains(t, stdout, "skipped "+untagged+": no release ID in its tags")
	assert.Contains(t, stdout, "1 album skipped, 1 album not imported")
	assert.Equal(t, 0, len(e.albums(t)))
}

func TestImportLocal(t *testing.T) {
	e := newEnv(t)
	src := e.rip(t, "a", 1, "ALBUMARTIST", "", "ALBUM", "", "GENRE", "Jazz")
	code, stdout, stderr := e.answer(t, "a\n", "import", "--local", src)
	assert.Equal(t, exitOK, code, "stdout: %s\nstderr: %s", stdout, stderr)
	rel := "Unknown Artist/Unknown Album (2000)/01. Song 1.flac"
	assert.True(t, e.exists(rel), stdout)
	assert.Equal(t, []string{"Jazz"}, e.readTags(t, rel)["GENRE"])
	albums := e.albums(t)
	assert.True(t, albums[0].Local())
	assert.True(t, albums[0].Tracks[0].Fields["genre"].Override)

	// A second unknown album collides, and is skipped.
	other := e.rip(t, "b", 1, "ALBUMARTIST", "", "ALBUM", "", "TITLE", "Other")
	code, stdout, stderr = e.answer(t, "s\n", "import", "--local", other)
	assert.Equal(t, exitOK, code)
	assert.Contains(t, stderr, other+": Unknown Artist/Unknown Album (2000)/ is another album's path")
	assert.Contains(t, stdout, "1 album skipped")
}

func TestImportMove(t *testing.T) {
	e := newEnv(t)
	src := e.rip(t, "a", 1)
	fixture.WriteFile(t, filepath.Join(src, "list.m3u"), []byte("x"))
	code, _, stderr := e.answer(t, "a\n", "import", "--local", "--move", src)
	assert.Equal(t, exitOK, code, stderr)
	assert.Contains(t, stderr, "left in place, not imported: list.m3u")
	assert.Equal(t, map[string]string{"list.m3u": hashTree(t, src)["list.m3u"]}, hashTree(t, src))

	src2 := e.rip(t, "b", 1, "ALBUM", "B")
	code, _, stderr = e.answer(t, "a\n", "import", "--local", "--move", src2)
	assert.Equal(t, exitOK, code, stderr)
	_, err := os.Stat(src2)
	assert.True(t, os.IsNotExist(err))
}

func TestImportInPlace(t *testing.T) {
	e := newEnv(t)
	writeAlbum(t, filepath.Join(e.master, "old/a"), 2)
	writeAlbum(t, filepath.Join(e.master, "old/b"), 1, "ALBUM", "Second")
	before := e.snapshot(t)

	code, stdout, stderr := e.answer(t, "a\na\n", "import", "--local", e.master)
	assert.Equal(t, exitOK, code, "stdout: %s\nstderr: %s", stdout, stderr)
	assert.Contains(t, stdout, "old/a/  →  "+imported+"/")
	assert.Contains(t, stdout, "2 albums imported")
	assert.True(t, e.exists(imported+"/01. Song 1.flac"))
	assert.True(t, e.exists("Artist/Second (2000)/01. Song 1.flac"))
	assert.False(t, e.exists("old"))
	assert.Equal(t, len(before), len(e.snapshot(t)))

	code, stdout, _ = e.answer(t, "", "import", "--local", e.master)
	assert.Equal(t, exitOK, code)
	assert.Contains(t, stdout, "already in the library")
}

func TestImportSkip(t *testing.T) {
	e := newEnv(t)
	src := e.rip(t, "a", 1)
	code, stdout, _ := e.answer(t, "s\n", "import", src)
	assert.Equal(t, exitOK, code)
	assert.Contains(t, stdout, "0 albums imported, 1 album skipped")
	assert.Equal(t, 0, len(e.albums(t)))

	code, stdout, _ = e.answer(t, "l\ns\n", "import", src)
	assert.Equal(t, exitOK, code)
	assert.Contains(t, stdout, "1 album skipped")
}

func TestImportNested(t *testing.T) {
	e := newEnv(t)
	src := e.rip(t, "multi/CD1", 1)
	fixture.WriteFile(t, filepath.Join(filepath.Dir(src), "00 intro.flac"), nil)
	code, stdout, _ := e.answer(t, "a\n", "import", "--local", filepath.Dir(src))
	assert.Equal(t, exitFailure, code)
	assert.Contains(t, stdout, "audio in subdirectories (CD1); an album is one directory")
}

func TestImportCover(t *testing.T) {
	e := newEnv(t)
	mbs := newMBServer(t)
	mbs.add(release(1, relOpts{}))
	mbs.cover(mbid(1), fixture.JPEG(t, 1200, 1200))
	src := e.rip(t, "a", 1, "MUSICBRAINZ_ALBUMID", mbid(1))
	mbs.add(release(1, relOpts{tracks: 1}))
	fixture.WriteJPEG(t, filepath.Join(src, "folder.jpg"), 300, 300)

	code, stdout, stderr := e.answer(t, "a\n", "import", src)
	assert.Equal(t, exitOK, code, "stdout: %s\nstderr: %s", stdout, stderr)
	assert.Contains(t, stdout, "cover.jpg: written from the Cover Art Archive (1200×1200 JPEG")
	data, err := os.ReadFile(filepath.Join(e.master, imported, "cover.jpg"))
	assert.NoError(t, err)
	info, err := art.Inspect(data)
	assert.NoError(t, err)
	assert.Equal(t, 1200, info.Width, "the master keeps the largest image")
	assert.True(t, e.exists(imported+"/folder.jpg"))
	f, err := tags.Read(filepath.Join(e.master, imported, "01. Track 1.flac"))
	assert.NoError(t, err)
	info, err = art.Inspect(f.Front)
	assert.NoError(t, err)
	assert.Equal(t, 1024, info.Width)
}

func TestImportCrashAfterPublish(t *testing.T) {
	e := newEnv(t)
	mbs := newMBServer(t)
	mbs.add(release(1, relOpts{}))
	src := e.rip(t, "a", 2, "MUSICBRAINZ_ALBUMID", mbid(1))

	e.crashAt(t, crash.ImportPublished, "a\n", "import", src)
	assert.True(t, e.exists(imported+"/01 song1.flac"), "published before the crash")
	assert.Equal(t, 0, len(e.albums(t)))

	code, stdout, stderr := e.answer(t, "a\n", "import", src)
	assert.Equal(t, exitOK, code, "stdout: %s\nstderr: %s", stdout, stderr)
	assert.True(t, e.exists(imported+"/01. Track 1.flac"))
	assert.Equal(t, 1, len(e.albums(t)))
}

// earlierCopy writes a one-track rip with notes.txt, and a copy of its
// audio at the import's template path, as an interrupted import leaves
// it before the notes are added.
func earlierCopy(t *testing.T, e *env) (src, dst string) {
	t.Helper()
	src = e.rip(t, "a", 1)
	fixture.WriteFile(t, filepath.Join(src, "notes.txt"), []byte("notes"))
	dst = filepath.Join(e.master, imported)
	assert.NoError(t, os.MkdirAll(dst, 0o755))
	assert.NoError(t, fsafe.Copy(filepath.Join(src, "01 song1.flac"), filepath.Join(dst, "01 song1.flac")))
	return src, dst
}

func TestImportEarlierCopy(t *testing.T) {
	t.Run("exact", func(t *testing.T) {
		e := newEnv(t)
		src, dst := earlierCopy(t, e)
		fixture.WriteFile(t, filepath.Join(dst, "notes.txt"), []byte("notes"))
		code, stdout, stderr := e.answer(t, "a\n", "import", "--local", "--move", src)
		assert.Equal(t, exitOK, code, "stdout: %s\nstderr: %s", stdout, stderr)
		assert.Equal(t, 1, len(e.albums(t)))
		assert.True(t, e.exists(imported+"/notes.txt"))
		_, err := os.Stat(src)
		assert.True(t, os.IsNotExist(err))
	})

	for _, tt := range []struct {
		name  string
		setup func(t *testing.T, dst string)
		want  string
	}{
		{"missing", func(t *testing.T, dst string) {}, "missing notes.txt"},
		{"different", func(t *testing.T, dst string) {
			fixture.WriteFile(t, filepath.Join(dst, "notes.txt"), []byte("other"))
		}, "different notes.txt"},
		{"extra", func(t *testing.T, dst string) {
			fixture.WriteFile(t, filepath.Join(dst, "notes.txt"), []byte("notes"))
			fixture.WriteFile(t, filepath.Join(dst, "extra.txt"), []byte("x"))
		}, "extra extra.txt"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			e := newEnv(t)
			src, dst := earlierCopy(t, e)
			tt.setup(t, dst)
			before, master := hashTree(t, src), e.snapshot(t)
			code, stdout, stderr := e.answer(t, "s\n", "import", "--local", "--move", src)
			assert.Equal(t, exitOK, code, "stdout: %s\nstderr: %s", stdout, stderr)
			assert.Contains(t, stderr, imported+"/ already exists and differs from this rip: "+tt.want)
			assert.Equal(t, before, hashTree(t, src))
			assert.Equal(t, master, e.snapshot(t))
			assert.Equal(t, 0, len(e.albums(t)))
		})
	}
}
