package cli

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/alecthomas/assert/v2"

	"github.com/belak/turnip/internal/crash"
	"github.com/belak/turnip/internal/db"
	"github.com/belak/turnip/internal/mb"
)

// Tests for build step 4: MusicBrainz matching, copying import, and
// refresh.

func TestImportInPlaceByTaggedID(t *testing.T) {
	e := newEnv(t)
	e.initRoot(t)
	srv := newMBServer(t)
	srv.add(release(1, relOpts{}))
	tracks := e.album(t, "Artist/Album (2000)", albumOpts{beets: true, extra: append(matchingTags(1), "COMMENT", "ripped")})

	// Unattended: matched by the tagged ID, every file mapped, nothing
	// differs, so it is imported.
	code, stdout, stderr := e.cmd(t, "import", "--apply", e.master)
	assert.Equal(t, exitOK, code, "stdout: %s\nstderr: %s", stdout, stderr)
	for _, want := range []string{
		"match     mb:" + mbid(1) + " Album - Artist [2000, US, CD, CAT-1, 2 tracks] (release ID in tags, fetched now)",
		"track     01. Song 1.flac -> 1.01 \"Song 1\" (0:00) (by disc, number, and duration)",
		"imported Artist/Album (2000)",
	} {
		assert.Contains(t, stdout, want)
	}
	got := e.readTags(t, tracks[0])
	assert.Equal(t, []string{"rec-1-1-1"}, got["MUSICBRAINZ_TRACKID"])
	assert.Equal(t, []string{"rt-1-1-1"}, got["MUSICBRAINZ_RELEASETRACKID"])
	_, comment := got["COMMENT"]
	assert.False(t, comment)

	// Every original tag is kept in the import snapshot, stripped ones too.
	d := e.openDB(t)
	snaps, err := d.Q.ListImportTags(context.Background())
	assert.NoError(t, err)
	for _, tag := range []string{"COMMENT", "ALBUM ARTIST", "YEAR", "REPLAYGAIN_TRACK_GAIN"} {
		assert.Contains(t, snaps[0].Tags, `"`+tag+`"`)
	}
	rels, err := d.Q.ListReleases(context.Background())
	assert.NoError(t, err)
	assert.Equal(t, 1, len(rels))
	assert.Equal(t, mbid(1), rels[0].Mbid)

	_, show, _ := e.cmd(t, "show", "matched")
	assert.Contains(t, show, "mb:"+mbid(1)+"  accepted ")
	assert.Contains(t, show, " title (1)")
	_, status, _ := e.cmd(t, "status")
	assert.NotContains(t, status, "as-is")
	assert.NotContains(t, status, "unmatched")
	assert.NotContains(t, status, "out of date")

	// show and status never contact MusicBrainz.
	before := len(srv.requests())
	e.cmd(t, "show", "true")
	e.cmd(t, "status")
	assert.Equal(t, before, len(srv.requests()))
}

func TestImportInPlaceFileVersusMB(t *testing.T) {
	setup := func(t *testing.T) (*env, []string) {
		e := newEnv(t)
		e.initRoot(t)
		srv := newMBServer(t)
		srv.add(release(1, relOpts{artist: "The Ensemble"}))
		// beets' rewrite leaked the bandleader into both artist tags.
		tracks := e.album(t, "Leader/Album (2000)", albumOpts{artist: "Leader",
			extra: []string{"MUSICBRAINZ_ALBUMID", mbid(1), "ALBUMARTISTSORT", "The Ensemble"}})
		return e, tracks
	}

	t.Run("unattended skips differences", func(t *testing.T) {
		e, _ := setup(t)
		before := e.snapshot(t)
		code, stdout, _ := e.cmd(t, "import", "--apply", e.master)
		assert.Equal(t, exitFailure, code, stdout)
		assert.Contains(t, stdout, "skipped: 3 field(s) differ between the files and MusicBrainz; review it: turnip import")
		assert.Equal(t, before, e.snapshot(t))
		_, status, _ := e.cmd(t, "status")
		assert.Contains(t, status, "catalog: 0 album(s)")
	})

	t.Run("keeping albumartist keeps the folder", func(t *testing.T) {
		e, tracks := setup(t)
		code, stdout, stderr := e.answer(t, "y\n\n\ni\n", "import", e.master)
		assert.Equal(t, exitOK, code, "stdout: %s\nstderr: %s", stdout, stderr)
		for _, want := range []string{
			`albumartist: file "Leader" -> MB "The Ensemble"; keep the file value?`,
			`01. Song 1.flac artist: file "Leader" -> MB "The Ensemble"; keep the file value?`,
		} {
			assert.Contains(t, stderr, want)
		}
		// Identifiers, derived fields, and gain are never offered.
		for _, never := range []string{"mb_", "year", "disc_tracks", "gain"} {
			assert.NotContains(t, stderr, never+":")
		}
		got := e.readTags(t, tracks[0])
		assert.Equal(t, []string{"Leader"}, got["ALBUMARTIST"])
		assert.Equal(t, []string{"The Ensemble"}, got["ARTIST"])
		assert.True(t, e.exists(tracks[0]))
		_, show, _ := e.cmd(t, "show", "true")
		assert.Contains(t, show, "pinned Leader")
	})

	t.Run("MusicBrainz wins by default", func(t *testing.T) {
		e, tracks := setup(t)
		code, stdout, stderr := e.answer(t, "\n\n\ni\n", "import", e.master)
		assert.Equal(t, exitOK, code, "stdout: %s\nstderr: %s", stdout, stderr)
		assert.False(t, e.exists(tracks[0]))
		moved := "The Ensemble/Album (2000)/01. Song 1.flac"
		got := e.readTags(t, moved)
		assert.Equal(t, []string{"The Ensemble"}, got["ALBUMARTIST"])
		assert.False(t, e.exists("Leader"))
		_, show, _ := e.cmd(t, "show", "true")
		assert.NotContains(t, show, "pinned")
	})
}

func TestImportConflictingReleaseIDs(t *testing.T) {
	e := newEnv(t)
	e.initRoot(t)
	srv := newMBServer(t)
	srv.add(release(1, relOpts{}))
	srv.add(release(2, relOpts{country: "GB"}))
	e.album(t, "Artist/Album (2000)", albumOpts{extra: []string{"ALBUMARTISTSORT", "Artist"}, trackExtra: func(i int) []string {
		return []string{"MUSICBRAINZ_ALBUMID", mbid(i)}
	}})

	code, stdout, _ := e.cmd(t, "import", "--apply", e.master)
	assert.Equal(t, exitFailure, code, stdout)
	assert.Contains(t, stdout, "ambiguous the files name 2 releases")
	assert.Contains(t, stdout, "skipped: the files name 2 different releases")

	// Choosing one in review resolves it.
	code, stdout, stderr := e.answer(t, "d\n2\ni\n", "import", e.master)
	assert.Equal(t, exitOK, code, "stdout: %s\nstderr: %s", stdout, stderr)
	_, show, _ := e.cmd(t, "show", "true")
	assert.Contains(t, show, "mb:"+mbid(2))
}

func TestImportCopy(t *testing.T) {
	e := newEnv(t)
	e.initRoot(t)
	srv := newMBServer(t)
	srv.add(release(1, relOpts{discs: []int{3}}))
	srv.add(release(2, relOpts{format: "Vinyl"}))
	srv.add(release(3, relOpts{}))
	srv.search = []string{mbid(1), mbid(2), mbid(3)}
	src, _ := e.rip(t, "Some Rip", albumOpts{sidecars: true, extra: []string{"COMMENT", "x"}})
	fixtureFile(t, src, "list.m3u", "x")
	fixtureFile(t, src, "notes.txt", "notes")
	fixtureFile(t, src, "rip.cue", "FILE \"01. Song 1.flac\" WAVE\n")
	e.writeJPEG(t, filepath.Join(src, "Folder.jpg"), 300)
	before := hashTree(t, src)

	// A search result is never imported unattended.
	code, stdout, _ := e.cmd(t, "import", "--apply", src)
	assert.Equal(t, exitFailure, code, stdout)
	assert.Contains(t, stdout, "skipped: a search result needs review")
	assert.Equal(t, before, hashTree(t, src))

	code, stdout, stderr := e.answer(t, "i\n", "import", src)
	assert.Equal(t, exitOK, code, "stdout: %s\nstderr: %s", stdout, stderr)
	for _, want := range []string{
		// The CD with the right track count outranks vinyl and the 3-track release.
		"match     mb:" + mbid(3),
		"copy      01. Song 1.flac\n            -> Artist/Album (2000)/01. Song 1.flac",
		"sidecar   rip.log -> Artist/Album (2000)/rip.log",
		"paired    01. Song 1.lrc -> Artist/Album (2000)/01. Song 1.lrc",
		"cover     Folder.jpg -> Artist/Album (2000)/cover.jpg",
		"left      list.m3u (excluded): not catalogued, left in place",
		"imported " + src + " as Artist/Album (2000)",
	} {
		assert.Contains(t, stdout, want)
	}
	assert.Equal(t, before, hashTree(t, src), "the source is never changed")
	assert.Equal(t, 0, len(e.staging(t)))
	assert.Equal(t, []string{
		"Artist/Album (2000)/01. Song 1.flac", "Artist/Album (2000)/01. Song 1.lrc", "Artist/Album (2000)/02. Song 2.flac",
		"Artist/Album (2000)/cover.jpg", "Artist/Album (2000)/notes.txt", "Artist/Album (2000)/rip.cue", "Artist/Album (2000)/rip.log",
	}, keys(e.snapshot(t)))
	got := e.readTags(t, "Artist/Album (2000)/01. Song 1.flac")
	assert.Equal(t, []string{mbid(3)}, got["MUSICBRAINZ_ALBUMID"])
	assert.True(t, strings.HasSuffix(got["REPLAYGAIN_ALBUM_GAIN"][0], " dB"))

	// Nothing is out of date, and reconcile has nothing to do.
	code, stdout, _ = e.cmd(t, "reconcile", "--apply")
	assert.Equal(t, exitOK, code, stdout)
	assert.Contains(t, stdout, "no changes")

	// The same source again is skipped, exit 0.
	code, stdout, _ = e.cmd(t, "import", "--apply", src)
	assert.Equal(t, exitOK, code, stdout)
	assert.Contains(t, stdout, "already imported: "+src)

	// Another source of the same release is refused.
	other, _ := e.rip(t, "Other Rip", albumOpts{extra: []string{"MUSICBRAINZ_ALBUMID", mbid(3)}})
	code, stdout, _ = e.cmd(t, "import", "--apply", other)
	assert.Equal(t, exitFailure, code, stdout)
	assert.Contains(t, stdout, "is already in library as Artist/Album (2000)")

	// forget drops the source record with the album.
	code, stdout, stderr = e.cmd(t, "forget", "--apply", "matched")
	assert.Equal(t, exitOK, code, "stdout: %s\nstderr: %s", stdout, stderr)
	d := e.openDB(t)
	sources, err := d.Q.ListImportSources(context.Background())
	assert.NoError(t, err)
	assert.Equal(t, 0, len(sources))
}

func TestImportCopyExplicitRelease(t *testing.T) {
	e := newEnv(t)
	e.initRoot(t)
	srv := newMBServer(t)
	srv.add(release(5, relOpts{title: "Real Title", trackArtist: []mb.Credit{
		{Name: "Artist", JoinPhrase: " feat. ", Artist: mb.Artist{ID: "a1", Name: "Artist", SortName: "Artist"}},
		{Name: "Guest", Artist: mb.Artist{ID: "a2", Name: "Guest", SortName: "Guest"}},
	}}))
	src, _ := e.rip(t, "Rip", albumOpts{})

	code, stdout, stderr := e.cmd(t, "import", "--apply", "--release", mbid(5), src)
	assert.Equal(t, exitOK, code, "stdout: %s\nstderr: %s", stdout, stderr)
	got := e.readTags(t, "Artist/Real Title (2000)/01. Song 1 (feat. Guest).flac")
	assert.Equal(t, []string{"Artist"}, got["ARTIST"])
	assert.Equal(t, []string{"Song 1 (feat. Guest)"}, got["TITLE"])
	assert.Equal(t, []string{"a1", "a2"}, got["MUSICBRAINZ_ARTISTID"])

	code, _, stderr = e.cmd(t, "import", "--dry-run", "--release", "nope", src)
	assert.Equal(t, exitUsage, code)
	assert.Contains(t, stderr, "not a MusicBrainz release ID")
}

func TestImportFeaturedArtistsOff(t *testing.T) {
	e := newEnv(t)
	e.initRoot(t)
	e.writeConfig(t, "[policy]\nfeatured_artists = false\n")
	srv := newMBServer(t)
	srv.add(release(5, relOpts{trackArtist: []mb.Credit{
		{Name: "Artist", JoinPhrase: " feat. ", Artist: mb.Artist{ID: "a1", Name: "Artist"}},
		{Name: "Guest", Artist: mb.Artist{ID: "a2", Name: "Guest"}},
	}}))
	src, _ := e.rip(t, "Rip", albumOpts{})
	code, stdout, stderr := e.cmd(t, "import", "--apply", "--release", mbid(5), src)
	assert.Equal(t, exitOK, code, "stdout: %s\nstderr: %s", stdout, stderr)
	got := e.readTags(t, "Artist/Album (2000)/01. Song 1.flac")
	assert.Equal(t, []string{"Artist feat. Guest"}, got["ARTIST"])
}

func TestImportUnmappedDispositions(t *testing.T) {
	setup := func(t *testing.T) (*env, string, *mbServer) {
		e := newEnv(t)
		e.initRoot(t)
		srv := newMBServer(t)
		srv.add(release(1, relOpts{discs: []int{3}}))
		// Track 3 of the rip is numbered 9: it maps to nothing, and
		// release track 3 is missing from the files.
		src, _ := e.rip(t, "Rip", albumOpts{tracks: 3, extra: []string{"MUSICBRAINZ_ALBUMID", mbid(1)},
			names: []string{"01. Song 1.flac", "02. Song 2.flac", "09. Song 3.flac"},
			trackExtra: func(i int) []string {
				if i == 3 {
					return []string{"TRACKNUMBER", "9"}
				}
				return nil
			}})
		return e, src, srv
	}

	t.Run("unattended and preview", func(t *testing.T) {
		e, src, _ := setup(t)
		code, stdout, _ := e.cmd(t, "import", "--apply", src)
		assert.Equal(t, exitFailure, code, stdout)
		assert.Contains(t, stdout, "skipped: not every file maps to a release track")
		code, stdout, _ = e.cmd(t, "import", "--dry-run", src)
		assert.Equal(t, exitOK, code, stdout)
		for _, want := range []string{
			"unmapped  09. Song 3.flac (0:00): maps to no release track; needs a decision",
			`missing   1.03 "Song 3" (0:00): release track not among the files`,
			"needs review: not every file maps to a release track",
		} {
			assert.Contains(t, stdout, want)
		}
		assert.Equal(t, []string{}, keys(e.snapshot(t)))
	})

	t.Run("local track", func(t *testing.T) {
		e, src, _ := setup(t)
		code, stdout, stderr := e.answer(t, "l\ni\n", "import", src)
		assert.Equal(t, exitOK, code, "stdout: %s\nstderr: %s", stdout, stderr)
		assert.Contains(t, stdout, "local     09. Song 3.flac: unmatched local track, from its own tags")
		assert.True(t, e.exists("Artist/Album (2000)/09. Song 3.flac"))
		_, status, _ := e.cmd(t, "status")
		assert.Contains(t, status, "unmatched: 1 track(s) in matched albums")
		_, show, _ := e.cmd(t, "show", "true")
		assert.Contains(t, show, "unmatched (9)")
	})

	t.Run("map by hand", func(t *testing.T) {
		e, src, _ := setup(t)
		code, stdout, stderr := e.answer(t, "m\n1\ni\n", "import", src)
		assert.Equal(t, exitOK, code, "stdout: %s\nstderr: %s", stdout, stderr)
		assert.Contains(t, stdout, `track     09. Song 3.flac -> 1.03 "Song 3" (0:00) (by chosen in review)`)
		assert.True(t, e.exists("Artist/Album (2000)/03. Song 3.flac"))
	})

	t.Run("skip file", func(t *testing.T) {
		e, src, _ := setup(t)
		code, stdout, stderr := e.answer(t, "s\ni\n", "import", src)
		assert.Equal(t, exitOK, code, "stdout: %s\nstderr: %s", stdout, stderr)
		assert.Contains(t, stdout, "skip      09. Song 3.flac: not imported")
		assert.Equal(t, []string{"Artist/Album (2000)/01. Song 1.flac", "Artist/Album (2000)/02. Song 2.flac"}, keys(e.snapshot(t)))
	})
}

func TestImportFilenameHints(t *testing.T) {
	e := newEnv(t)
	e.initRoot(t)
	srv := newMBServer(t)
	srv.add(release(1, relOpts{titles: []string{"Intro", "Outro"}}))
	src, _ := e.rip(t, "Rip", albumOpts{drop: []string{"TITLE", "TRACKNUMBER"}, names: []string{"01. Intro.flac", "02 - Outro.flac"},
		extra: []string{"MUSICBRAINZ_ALBUMID", mbid(1)}})

	// Hints map the files by number; MusicBrainz supplies the titles.
	code, stdout, _ := e.cmd(t, "import", "--dry-run", src)
	assert.Equal(t, exitOK, code, stdout)
	assert.Contains(t, stdout, `track     01. Intro.flac -> 1.01 "Intro" (0:00) (by disc, number, and duration)`)

	// As-is, the hints are shown as such and written only by the import.
	code, stdout, stderr := e.answer(t, "a\ni\n", "import", src)
	assert.Equal(t, exitOK, code, "stdout: %s\nstderr: %s", stdout, stderr)
	assert.Contains(t, stdout, `hint      01. Intro.flac: title "Intro", number "1", from filename`)
	got := e.readTags(t, "Artist/Album (2000)/02. Outro.flac")
	assert.Equal(t, []string{"Outro"}, got["TITLE"])
	assert.Equal(t, []string{"2"}, got["TRACKNUMBER"])
	_, show, _ := e.cmd(t, "show", "true")
	assert.Contains(t, show, "pinned Outro")
}

func TestImportCopyMultiDisc(t *testing.T) {
	e := newEnv(t)
	e.initRoot(t)
	srv := newMBServer(t)
	srv.add(release(1, relOpts{discs: []int{2, 2}}))
	src, _ := e.rip(t, "Rip", albumOpts{tracks: 4, discs: 2, drop: []string{"DISCNUMBER"}, extra: []string{"MUSICBRAINZ_ALBUMID", mbid(1)}})
	code, stdout, stderr := e.cmd(t, "import", "--apply", src)
	assert.Equal(t, exitOK, code, "stdout: %s\nstderr: %s", stdout, stderr)
	for _, want := range []string{"1.01. Song 1.flac", "1.02. Song 2.flac", "2.01. Song 3.flac", "2.02. Song 4.flac"} {
		assert.True(t, e.exists(filepath.Join("Artist/Album (2000)", want)), want)
	}
	got := e.readTags(t, "Artist/Album (2000)/2.01. Song 3.flac")
	assert.Equal(t, []string{"2"}, got["DISCNUMBER"])
	assert.Equal(t, []string{"2"}, got["DISCTOTAL"])
}

func TestImportCopyNestedLayouts(t *testing.T) {
	e := newEnv(t)
	e.initRoot(t)
	newMBServer(t)
	e.rip(t, "Box/Deep/Album", albumOpts{})
	code, _, stderr := e.cmd(t, "import", "--dry-run", filepath.Join(e.dir, "rips"))
	assert.Equal(t, exitFailure, code)
	assert.Contains(t, stderr, "audio more than one directory below PATH, not imported")
}

func TestImportEditionCollision(t *testing.T) {
	e := newEnv(t)
	e.initRoot(t)
	srv := newMBServer(t)
	srv.add(release(1, relOpts{}))
	srv.add(release(2, relOpts{country: "GB"}))
	first, _ := e.rip(t, "One", albumOpts{extra: []string{"MUSICBRAINZ_ALBUMID", mbid(1)}})
	second, _ := e.rip(t, "Two", albumOpts{tone: 900, extra: []string{"MUSICBRAINZ_ALBUMID", mbid(2)}})

	code, stdout, stderr := e.cmd(t, "import", "--apply", first)
	assert.Equal(t, exitOK, code, "stdout: %s\nstderr: %s", stdout, stderr)
	// A different release of the same album is a new edition, which needs
	// a suffix: blocked.
	code, stdout, _ = e.cmd(t, "import", "--apply", second)
	assert.Equal(t, exitFailure, code, stdout)
	assert.Contains(t, stdout, "Artist/Album (2000) collides with the album at Artist/Album (2000); an edition suffix is needed")
}

func TestImportPreviewAndDeclineLeaveNoIntent(t *testing.T) {
	e := newEnv(t)
	e.initRoot(t)
	srv := newMBServer(t)
	srv.add(release(1, relOpts{}))
	src, _ := e.rip(t, "Rip", albumOpts{extra: []string{"MUSICBRAINZ_ALBUMID", mbid(1)}})
	srv.add(release(2, relOpts{title: "Other", date: "2001"}))
	e.album(t, "Artist/Other (2001)", albumOpts{title: "Other", date: "2001", tone: 800, extra: matchingTags(2)})
	before := e.snapshot(t)

	for _, run := range []func() (int, string, string){
		func() (int, string, string) { return e.cmd(t, "import", "--dry-run", src, e.master) },
		func() (int, string, string) { return e.answer(t, "s\ns\n", "import", src, e.master) },
		func() (int, string, string) { return e.answer(t, "", "import", src, e.master) },
	} {
		code, stdout, stderr := run()
		assert.Equal(t, exitOK, code, "stdout: %s\nstderr: %s", stdout, stderr)
		assert.Equal(t, before, e.snapshot(t))
		assert.Equal(t, 0, len(e.staging(t)))
	}
	d := e.openDB(t)
	ctx := context.Background()
	albums, _ := d.Q.ListAlbums(ctx)
	rels, _ := d.Q.ListReleases(ctx)
	pins, _ := d.Q.ListPins(ctx)
	sources, _ := d.Q.ListImportSources(ctx)
	assert.Equal(t, 0, len(albums)+len(rels)+len(pins)+len(sources))
	// The lookup cache may fill.
	_, _, ok, err := (db.MBCache{Q: d.Q}).Get(ctx, mb.ReleaseKey(mbid(1)))
	assert.NoError(t, err)
	assert.True(t, ok)
	// Later previews answered from the cache.
	assert.Equal(t, 2, len(srv.requests()))
}

func TestImportNoCache(t *testing.T) {
	e := newEnv(t)
	e.initRoot(t)
	srv := newMBServer(t)
	srv.add(release(1, relOpts{}))
	src, _ := e.rip(t, "Rip", albumOpts{extra: []string{"MUSICBRAINZ_ALBUMID", mbid(1)}})
	e.cmd(t, "import", "--dry-run", src)
	e.cmd(t, "import", "--dry-run", src)
	assert.Equal(t, 1, len(srv.requests()))
	e.cmd(t, "import", "--dry-run", "--no-cache", src)
	assert.Equal(t, 2, len(srv.requests()))
}

func TestImportLookupFailure(t *testing.T) {
	e := newEnv(t)
	e.initRoot(t)
	newMBServer(t)
	src, _ := e.rip(t, "Rip", albumOpts{extra: []string{"MUSICBRAINZ_ALBUMID", mbid(9)}})
	code, stdout, _ := e.cmd(t, "import", "--apply", src)
	assert.Equal(t, exitFailure, code, stdout)
	assert.Contains(t, stdout, "not found on MusicBrainz")
	assert.Contains(t, stdout, "skipped: no MusicBrainz release ID match")
}

func TestImportChangedDuringReview(t *testing.T) {
	t.Run("copy source edited", func(t *testing.T) {
		e := newEnv(t)
		e.initRoot(t)
		srv := newMBServer(t)
		srv.add(release(1, relOpts{}))
		src, tracks := e.rip(t, "Rip", albumOpts{extra: []string{"MUSICBRAINZ_ALBUMID", mbid(1)}})
		r := &sideEffectReader{lines: []string{"i"}, before: map[int]func(){0: func() {
			sameSizeEditAt(t, filepath.Join(src, tracks[0]), "Song X")
		}}}
		code, stdout, stderr := e.answerWith(t, r, "import", src)
		assert.Equal(t, exitFailure, code, stdout)
		assert.Contains(t, stderr, "changed since the proposal; rerun to review it")
		assert.Equal(t, []string{}, keys(e.snapshot(t)))
		assert.Equal(t, 0, len(e.staging(t)))
	})

	t.Run("in-place file edited", func(t *testing.T) {
		e := newEnv(t)
		e.initRoot(t)
		srv := newMBServer(t)
		srv.add(release(1, relOpts{}))
		tracks := e.album(t, "Artist/Album (2000)", albumOpts{extra: matchingTags(1)})
		r := &sideEffectReader{lines: []string{"i"}, before: map[int]func(){0: func() { e.sameSizeEdit(t, tracks[1], "Song X") }}}
		code, stdout, stderr := e.answerWith(t, r, "import", e.master)
		assert.Equal(t, exitFailure, code, stdout)
		assert.Contains(t, stderr, "changed since the proposal; rerun to review it")
		_, status, _ := e.cmd(t, "status")
		assert.Contains(t, status, "catalog: 0 album(s)")
	})

	t.Run("destination appears", func(t *testing.T) {
		e := newEnv(t)
		e.initRoot(t)
		srv := newMBServer(t)
		srv.add(release(1, relOpts{}))
		src, _ := e.rip(t, "Rip", albumOpts{extra: []string{"MUSICBRAINZ_ALBUMID", mbid(1)}})
		r := &sideEffectReader{lines: []string{"i"}, before: map[int]func(){0: func() {
			fixtureFile(t, e.master, "Artist/Album (2000)/stray.txt", "x")
		}}}
		code, stdout, stderr := e.answerWith(t, r, "import", src)
		assert.Equal(t, exitFailure, code, stdout)
		assert.Contains(t, stderr, "destination changed since the proposal: destination directory holds other files")
		assert.Equal(t, []string{"Artist/Album (2000)/stray.txt"}, keys(e.snapshot(t)))
	})
}

func TestImportCopyDestinationRules(t *testing.T) {
	t.Run("uncatalogued directory", func(t *testing.T) {
		e := newEnv(t)
		e.initRoot(t)
		srv := newMBServer(t)
		srv.add(release(1, relOpts{}))
		src, _ := e.rip(t, "Rip", albumOpts{extra: []string{"MUSICBRAINZ_ALBUMID", mbid(1)}})
		fixtureFile(t, e.master, "Artist/Album (2000)/old.log", "x")
		code, stdout, _ := e.cmd(t, "import", "--apply", src)
		assert.Equal(t, exitFailure, code, stdout)
		assert.Contains(t, stdout, "destination directory holds other files: Artist/Album (2000)/old.log")
	})

	t.Run("empty directory is fine", func(t *testing.T) {
		e := newEnv(t)
		e.initRoot(t)
		srv := newMBServer(t)
		srv.add(release(1, relOpts{}))
		src, _ := e.rip(t, "Rip", albumOpts{extra: []string{"MUSICBRAINZ_ALBUMID", mbid(1)}})
		assert.NoError(t, os.MkdirAll(filepath.Join(e.master, "Artist/Album (2000)"), 0o755))
		code, stdout, stderr := e.cmd(t, "import", "--apply", src)
		assert.Equal(t, exitOK, code, "stdout: %s\nstderr: %s", stdout, stderr)
	})

	t.Run("symlink", func(t *testing.T) {
		e := newEnv(t)
		e.initRoot(t)
		srv := newMBServer(t)
		srv.add(release(1, relOpts{}))
		src, _ := e.rip(t, "Rip", albumOpts{extra: []string{"MUSICBRAINZ_ALBUMID", mbid(1)}})
		elsewhere := t.TempDir()
		assert.NoError(t, os.Symlink(elsewhere, filepath.Join(e.master, "Artist")))
		code, stdout, _ := e.cmd(t, "import", "--apply", src)
		assert.Equal(t, exitFailure, code, stdout)
		assert.Contains(t, stdout, "symlink at")
		entries, _ := os.ReadDir(elsewhere)
		assert.Equal(t, 0, len(entries))
	})

	t.Run("case-folded collision", func(t *testing.T) {
		e := newEnv(t)
		e.initRoot(t)
		srv := newMBServer(t)
		srv.add(release(1, relOpts{}))
		src, _ := e.rip(t, "Rip", albumOpts{extra: []string{"MUSICBRAINZ_ALBUMID", mbid(1)}})
		fixtureFile(t, e.master, "ARTIST/x.txt", "x")
		code, stdout, _ := e.cmd(t, "import", "--apply", src)
		assert.Equal(t, exitFailure, code, stdout)
		assert.Contains(t, stdout, "collides with existing ARTIST")
	})
}

func TestHardKillCopyImport(t *testing.T) {
	setup := func(t *testing.T) (*env, string, map[string]string) {
		e := newEnv(t)
		e.initRoot(t)
		srv := newMBServer(t)
		srv.add(release(1, relOpts{}))
		src, _ := e.rip(t, "Rip", albumOpts{sidecars: true, cover: 64, extra: []string{"MUSICBRAINZ_ALBUMID", mbid(1)}})
		return e, src, hashTree(t, src)
	}
	album := []string{
		"Artist/Album (2000)/01. Song 1.flac", "Artist/Album (2000)/01. Song 1.lrc", "Artist/Album (2000)/02. Song 2.flac",
		"Artist/Album (2000)/cover.jpg", "Artist/Album (2000)/rip.log",
	}

	t.Run("before publication leaves only staging", func(t *testing.T) {
		e, src, before := setup(t)
		e.crashAt(t, crash.ImportStaged, "i\n", "import", src)
		assert.Equal(t, []string{}, keys(e.snapshot(t)))
		assert.NotEqual(t, 0, len(e.staging(t)))
		assert.Equal(t, before, hashTree(t, src))

		// The next writer clears staging; importing again works.
		code, stdout, stderr := e.cmd(t, "import", "--apply", src)
		assert.Equal(t, exitOK, code, "stdout: %s\nstderr: %s", stdout, stderr)
		assert.Equal(t, 0, len(e.staging(t)))
		e.recovers(t, album)
	})

	t.Run("after publication, before the commit", func(t *testing.T) {
		e, src, before := setup(t)
		e.crashAt(t, crash.ImportPublished, "i\n", "import", src)
		assert.Equal(t, album, keys(e.snapshot(t)))
		assert.Equal(t, before, hashTree(t, src))

		// doctor --scan reports the uncatalogued album ...
		code, stdout, _ := e.cmd(t, "doctor", "--scan")
		assert.Equal(t, exitOK, code, stdout)
		assert.Contains(t, stdout, "uncatalogued: Artist/Album (2000) (2 audio file(s))")
		// ... and an in-place import takes it in unattended: it carries
		// its release ID and already matches.
		code, stdout, stderr := e.cmd(t, "import", "--apply", e.master)
		assert.Equal(t, exitOK, code, "stdout: %s\nstderr: %s", stdout, stderr)
		e.recovers(t, album)
		// No source record was made, so the source counts as another
		// rip of a release already in the library.
		code, stdout, _ = e.cmd(t, "import", "--apply", src)
		assert.Equal(t, exitFailure, code, stdout)
		assert.Contains(t, stdout, "already in library as Artist/Album (2000)")
	})

	t.Run("after the commit", func(t *testing.T) {
		e, src, _ := setup(t)
		e.crashAt(t, crash.ImportCommitted, "i\n", "import", src)
		e.recovers(t, album)
		code, stdout, _ := e.cmd(t, "import", "--apply", src)
		assert.Equal(t, exitOK, code, stdout)
		assert.Contains(t, stdout, "already imported")
	})
}

func TestInterruptCopyImport(t *testing.T) {
	e := newEnv(t)
	e.initRoot(t)
	srv := newMBServer(t)
	srv.add(release(1, relOpts{}))
	src, _ := e.rip(t, "Rip", albumOpts{extra: []string{"MUSICBRAINZ_ALBUMID", mbid(1)}})
	ctx, cancel := context.WithCancel(context.Background())
	setCancelHook(t, crash.ImportStaged, cancel)
	code, stdout, stderr := runCtx(t, ctx, "--config", e.config, "import", "--apply", src)
	assert.Equal(t, exitFailure, code, "stdout: %s\nstderr: %s", stdout, stderr)
	assert.Contains(t, stderr, "interrupted; nothing was imported")
	assert.Contains(t, stderr, "interrupted; remaining albums were not imported")
	assert.Contains(t, stdout, "1 album(s) proposed: 0 imported")
	assert.Equal(t, []string{}, keys(e.snapshot(t)))
	assert.Equal(t, 0, len(e.staging(t)))
}

func TestHardKillMatchedInPlaceImport(t *testing.T) {
	for _, point := range []string{crash.ImportCommitted, crash.ContentRenamed} {
		t.Run(point, func(t *testing.T) {
			e := newEnv(t)
			e.initRoot(t)
			srv := newMBServer(t)
			srv.add(release(1, relOpts{titles: []string{"New Title"}}))
			e.album(t, "Artist/Album (2000)", albumOpts{beets: true, extra: matchingTags(1)})
			e.crashAt(t, point, "\ni\n", "import", e.master)
			e.recovers(t, []string{"Artist/Album (2000)/01. New Title.flac", "Artist/Album (2000)/02. Song 2.flac"})
			_, show, _ := e.cmd(t, "show", "true")
			assert.Contains(t, show, "mb:"+mbid(1))
		})
	}
}

func TestImportReviewEditAndReleaseID(t *testing.T) {
	e := newEnv(t)
	e.initRoot(t)
	srv := newMBServer(t)
	srv.add(release(1, relOpts{}))
	srv.add(release(2, relOpts{title: "Second Pressing"}))
	src, _ := e.rip(t, "Rip", albumOpts{extra: []string{"MUSICBRAINZ_ALBUMID", mbid(1)}})
	e.editor(t, editStep{Replace: [][2]string{{`title = "Song 2"`, `title = "Edited"`}}})

	// Different match by ID, then Edit, then one approval.
	input := "d\nhttps://musicbrainz.org/release/" + mbid(2) + "\ne\ni\n"
	code, stdout, stderr := e.answer(t, input, "import", src)
	assert.Equal(t, exitOK, code, "stdout: %s\nstderr: %s", stdout, stderr)
	assert.Contains(t, stdout, "match     mb:"+mbid(2))
	// Import this album is the approval: no confirmation follows it.
	assert.NotContains(t, stderr[strings.Index(stderr, "turnip: importing"):], "[")
	got := e.readTags(t, "Artist/Second Pressing (2000)/02. Edited.flac")
	assert.Equal(t, []string{"Edited"}, got["TITLE"])
	_, show, _ := e.cmd(t, "show", "true")
	assert.Contains(t, show, "pinned Edited")
	assert.Contains(t, show, "mb:"+mbid(2))
}

func TestImportCopyCueNote(t *testing.T) {
	e := newEnv(t)
	e.initRoot(t)
	srv := newMBServer(t)
	srv.add(release(1, relOpts{discs: []int{1, 1}}))
	src, _ := e.rip(t, "Rip", albumOpts{discs: 2, extra: []string{"MUSICBRAINZ_ALBUMID", mbid(1)}})
	fixtureFile(t, src, "CD1/disc.cue", "FILE \"01 Song 1.flac\" WAVE\n")
	code, stdout, _ := e.cmd(t, "import", "--dry-run", src)
	assert.Equal(t, exitOK, code, stdout)
	assert.Contains(t, stdout, `sidecar   CD1/disc.cue -> Artist/Album (2000)/CD1/disc.cue`)
	assert.Contains(t, stdout, `note      cue CD1/disc.cue: FILE "01 Song 1.flac" will no longer match its track after the renames`)
}

func TestImportSameReleaseAfterFailedWrite(t *testing.T) {
	e := newEnv(t)
	e.initRoot(t)
	srv := newMBServer(t)
	srv.add(release(1, relOpts{}))
	// Two in-place rips of one release: one under a beets aunique suffix.
	e.album(t, "Artist/Album (2000) [old]", albumOpts{extra: matchingTags(1)})
	first := e.album(t, "Artist/Album (2000)", albumOpts{tone: 900, extra: matchingTags(1)})
	// The first commits, then an outside edit makes its write fail.
	setHook(t, crash.ImportCommitted, func() { e.sameSizeEdit(t, first[0], "Song Z") })
	code, stdout, stderr := e.cmd(t, "import", "--apply", e.master)
	assert.Equal(t, exitFailure, code, "stdout: %s\nstderr: %s", stdout, stderr)
	assert.Contains(t, stderr, "changed since the proposal (outside edit)")
	assert.Contains(t, stdout, "is already in library as Artist/Album (2000);")
	d := e.openDB(t)
	rels, err := d.Q.ListReleases(context.Background())
	assert.NoError(t, err)
	assert.Equal(t, 1, len(rels))
}

func TestImportSkippedProposalReservesNothing(t *testing.T) {
	e := newEnv(t)
	e.initRoot(t)
	srv := newMBServer(t)
	srv.add(release(1, relOpts{}))
	srv.add(release(2, relOpts{country: "GB"}))
	a, _ := e.rip(t, "A", albumOpts{extra: []string{"MUSICBRAINZ_ALBUMID", mbid(1)}})
	b, _ := e.rip(t, "B", albumOpts{tone: 900, extra: []string{"MUSICBRAINZ_ALBUMID", mbid(2)}})

	// Previewed together, the second would collide with the first.
	code, stdout, _ := e.cmd(t, "import", "--dry-run", a, b)
	assert.Equal(t, exitFailure, code, stdout)
	assert.Contains(t, stdout, "an edition suffix is needed")

	// Skipping the first leaves the directory free for the second.
	code, stdout, stderr := e.answer(t, "s\ni\n", "import", a, b)
	assert.Equal(t, exitOK, code, "stdout: %s\nstderr: %s", stdout, stderr)
	assert.Contains(t, stdout, "imported "+b+" as Artist/Album (2000)")
}
