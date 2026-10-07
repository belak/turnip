package cli

import (
	"context"
	"testing"

	"github.com/alecthomas/assert/v2"

	"github.com/belak/turnip/internal/crash"
	"github.com/belak/turnip/internal/db/dbq"
	"github.com/belak/turnip/internal/mb"
)

// linked makes an env with one album imported in place, matched to
// release 1, and the gate armed.
func linked(t *testing.T, o relOpts) (*env, *mbServer, []string) {
	t.Helper()
	e := newEnv(t)
	e.initRoot(t)
	srv := newMBServer(t)
	srv.add(release(1, o))
	tracks := e.album(t, "Artist/Album (2000)", albumOpts{extra: matchingTags(1)})
	code, stdout, stderr := e.cmd(t, "import", "--apply", e.master)
	assert.Equal(t, exitOK, code, "stdout: %s\nstderr: %s", stdout, stderr)
	code, stdout, stderr = e.cmd(t, "reconcile", "--apply")
	assert.Equal(t, exitOK, code, "stdout: %s\nstderr: %s", stdout, stderr)
	return e, srv, tracks
}

func upstreamTitle(srv *mbServer, title string) {
	srv.update(mbid(1), func(r *mb.Release) { r.Media[0].Tracks[0].Title = title })
}

func TestRefreshUnchanged(t *testing.T) {
	e, srv, _ := linked(t, relOpts{})
	code, stdout, _ := e.cmd(t, "refresh", "--apply", "--no-cache")
	assert.Equal(t, exitOK, code, stdout)
	assert.Equal(t, "no changes (1 linked album(s) unchanged)\n", stdout)
	// Cached responses younger than refresh_cache_hours are reused.
	before := len(srv.requests())
	code, _, _ = e.cmd(t, "refresh", "--apply")
	assert.Equal(t, exitOK, code)
	assert.Equal(t, before, len(srv.requests()))
}

func TestRefreshSkipKeepsSnapshot(t *testing.T) {
	e, srv, tracks := linked(t, relOpts{})
	upstreamTitle(srv, "Better Title")
	before := e.snapshot(t)

	code, stdout, stderr := e.answer(t, "s\n", "refresh", "--no-cache")
	assert.Equal(t, exitOK, code, "stdout: %s\nstderr: %s", stdout, stderr)
	for _, want := range []string{
		`upstream  (1) title: "Song 1" -> "Better Title"`,
		"move      Artist/Album (2000)/01. Song 1.flac\n            -> Artist/Album (2000)/01. Better Title.flac",
		"skipped Artist/Album (2000); the old release stays accepted",
	} {
		assert.Contains(t, stdout, want)
	}
	assert.Equal(t, before, e.snapshot(t))

	// The fetched release is only in the lookup cache: reconcile and show
	// still use the accepted one.
	code, stdout, _ = e.cmd(t, "reconcile", "--apply")
	assert.Equal(t, exitOK, code, stdout)
	assert.Contains(t, stdout, "no changes")
	_, show, _ := e.cmd(t, "show", "true")
	assert.NotContains(t, show, "Better Title")

	// Apply accepts it and writes the files.
	code, stdout, stderr = e.answer(t, "a\n", "refresh")
	assert.Equal(t, exitOK, code, "stdout: %s\nstderr: %s", stdout, stderr)
	assert.False(t, e.exists(tracks[0]))
	got := e.readTags(t, "Artist/Album (2000)/01. Better Title.flac")
	assert.Equal(t, []string{"Better Title"}, got["TITLE"])
	_, show, _ = e.cmd(t, "show", "true")
	assert.Contains(t, show, "Better Title")
	e.recovers(t, nil)
}

func TestRefreshUnpinDefaultsNo(t *testing.T) {
	e, srv, _ := linked(t, relOpts{})
	// Pin track 1's title, then have upstream adopt it.
	e.editor(t, editStep{Replace: [][2]string{{`title = "Song 1"`, `title = "Fixed"`}}})
	code, stdout, stderr := e.answer(t, "a\n", "edit", "true")
	assert.Equal(t, exitOK, code, "stdout: %s\nstderr: %s", stdout, stderr)
	upstreamTitle(srv, "Fixed")

	_, status, _ := e.cmd(t, "status")
	assert.NotContains(t, status, "match the upstream value")

	// Unattended never unpins.
	code, stdout, _ = e.cmd(t, "refresh", "--apply", "--no-cache")
	assert.Equal(t, exitOK, code, stdout)
	assert.Contains(t, stdout, `agrees    (1) title: upstream now matches the pinned value "Fixed"`)
	_, show, _ := e.cmd(t, "show", "true")
	assert.Contains(t, show, "pinned Fixed")
	_, status, _ = e.cmd(t, "status")
	assert.Contains(t, status, "pins: 1 pin(s) match the upstream value")

	// The offer only comes when upstream newly agrees.
	code, stdout, _ = e.cmd(t, "refresh", "--dry-run", "--no-cache")
	assert.Equal(t, exitOK, code, stdout)
	assert.Contains(t, stdout, "unchanged")
}

func TestRefreshUnpinApproved(t *testing.T) {
	e, srv, _ := linked(t, relOpts{})
	e.editor(t, editStep{Replace: [][2]string{{`title = "Song 1"`, `title = "Fixed"`}}})
	code, _, _ := e.answer(t, "a\n", "edit", "true")
	assert.Equal(t, exitOK, code)
	upstreamTitle(srv, "Fixed")

	code, stdout, stderr := e.answer(t, "y\na\n", "refresh", "--no-cache")
	assert.Equal(t, exitOK, code, "stdout: %s\nstderr: %s", stdout, stderr)
	assert.Contains(t, stderr, "unpin (1) title, now that upstream matches?")
	_, show, _ := e.cmd(t, "show", "true")
	assert.NotContains(t, show, "pinned")
	assert.Contains(t, show, "Fixed")
}

func TestRefreshDeclinedUnpinKeepsPin(t *testing.T) {
	e, srv, _ := linked(t, relOpts{})
	e.editor(t, editStep{Replace: [][2]string{{`title = "Song 1"`, `title = "Fixed"`}}})
	code, _, _ := e.answer(t, "a\n", "edit", "true")
	assert.Equal(t, exitOK, code)
	upstreamTitle(srv, "Fixed")
	code, stdout, stderr := e.answer(t, "\na\n", "refresh", "--no-cache")
	assert.Equal(t, exitOK, code, "stdout: %s\nstderr: %s", stdout, stderr)
	_, show, _ := e.cmd(t, "show", "true")
	assert.Contains(t, show, "pinned Fixed")
}

func TestRefreshTrackListChanged(t *testing.T) {
	e, srv, _ := linked(t, relOpts{})
	srv.update(mbid(1), func(r *mb.Release) {
		r.Media[0].Tracks = r.Media[0].Tracks[:1]
	})
	before := e.snapshot(t)
	code, stdout, _ := e.cmd(t, "refresh", "--apply", "--no-cache")
	assert.Equal(t, exitFailure, code, stdout)
	assert.Contains(t, stdout, "skipped: release changed; needs rematch")
	assert.Equal(t, before, e.snapshot(t))
	_, status, _ := e.cmd(t, "status")
	assert.Contains(t, status, "needs rematch: Artist/Album (2000)")
}

func TestRefreshApplyUnattended(t *testing.T) {
	e, srv, _ := linked(t, relOpts{})
	srv.update(mbid(1), func(r *mb.Release) { r.Title = "Retitled" })
	code, stdout, stderr := e.cmd(t, "refresh", "--apply", "--no-cache", `album == "Album"`)
	assert.Equal(t, exitOK, code, "stdout: %s\nstderr: %s", stdout, stderr)
	assert.True(t, e.exists("Artist/Retitled (2000)/01. Song 1.flac"))
	assert.False(t, e.exists("Artist/Album (2000)"))

	// Preview changes nothing durable.
	srv.update(mbid(1), func(r *mb.Release) { r.Title = "Again" })
	before := e.snapshot(t)
	code, stdout, _ = e.cmd(t, "refresh", "--dry-run", "--no-cache")
	assert.Equal(t, exitOK, code, stdout)
	assert.Contains(t, stdout, `upstream  album: "Retitled" -> "Again"`)
	assert.Equal(t, before, e.snapshot(t))
	d := e.openDB(t)
	rels, err := d.Q.ListReleases(context.Background())
	assert.NoError(t, err)
	assert.Contains(t, rels[0].Data, "Retitled")
}

func TestRefreshGates(t *testing.T) {
	e, _, _ := linked(t, relOpts{})
	code, _, stderr := e.cmd(t, "refresh")
	assert.Equal(t, exitUsage, code)
	assert.Contains(t, stderr, "not a terminal")
	e.writeConfig(t, "[art]\nmaster_max = 50\n")
	code, _, stderr = e.cmd(t, "refresh", "--apply")
	assert.Equal(t, exitUsage, code)
	assert.Contains(t, stderr, "run: turnip reconcile")
}

func TestRefreshLookupFailure(t *testing.T) {
	e, srv, _ := linked(t, relOpts{})
	srv.update(mbid(1), func(r *mb.Release) { r.ID = "gone" })
	srv.mu.Lock()
	delete(srv.releases, mbid(1))
	srv.mu.Unlock()
	code, stdout, stderr := e.cmd(t, "refresh", "--apply", "--no-cache")
	assert.Equal(t, exitFailure, code, stdout)
	assert.Contains(t, stderr, "not found on MusicBrainz")
}

func TestHardKillRefresh(t *testing.T) {
	for _, point := range []string{crash.IntentCommitted, crash.ContentRenamed, crash.PathRenamed} {
		t.Run(point, func(t *testing.T) {
			e, srv, _ := linked(t, relOpts{})
			upstreamTitle(srv, "Better Title")
			e.crashAt(t, point, "", "refresh", "--apply", "--no-cache")
			e.recovers(t, []string{"Artist/Album (2000)/01. Better Title.flac", "Artist/Album (2000)/02. Song 2.flac"})
		})
	}
}

// twoLinked makes an env with "One" and "Two" by Artist imported in place
// and matched to releases 1 and 2.
func twoLinked(t *testing.T) (*env, *mbServer) {
	t.Helper()
	e := newEnv(t)
	e.initRoot(t)
	srv := newMBServer(t)
	srv.add(release(1, relOpts{title: "One"}))
	srv.add(release(2, relOpts{title: "Two"}))
	e.album(t, "Artist/One (2000)", albumOpts{title: "One", extra: matchingTags(1)})
	e.album(t, "Artist/Two (2000)", albumOpts{title: "Two", tone: 900, extra: matchingTags(2)})
	code, stdout, stderr := e.cmd(t, "import", "--apply", e.master)
	assert.Equal(t, exitOK, code, "stdout: %s\nstderr: %s", stdout, stderr)
	code, stdout, stderr = e.cmd(t, "reconcile", "--apply")
	assert.Equal(t, exitOK, code, "stdout: %s\nstderr: %s", stdout, stderr)
	return e, srv
}

func retitleAlbum(srv *mbServer, n int, title string) {
	srv.update(mbid(n), func(r *mb.Release) { r.Title = title })
}

func TestRefreshConflictPinCollides(t *testing.T) {
	e, srv := twoLinked(t)
	// One's interrupted intent already reserves Artist/X (2000).
	d := e.openDB(t)
	assert.NoError(t, d.Q.SetAlbumPin(context.Background(), dbq.SetAlbumPinParams{AlbumID: 1, Field: "album", Value: "X"}))
	// Two is edited outside Turnip to the same album title and changes
	// upstream.
	for _, f := range []string{"01. Song 1.flac", "02. Song 2.flac"} {
		e.metaflac(t, "Artist/Two (2000)/"+f, "--remove-tag=ALBUM", "--set-tag=ALBUM=X")
	}
	srv.update(mbid(2), func(r *mb.Release) { r.Media[0].Tracks[0].Title = "Changed" })

	// Pinning the file's ALBUM would move Two onto One's directory.
	code, stdout, stderr := e.answer(t, "p\no\na\n", "refresh", "--no-cache", `album == "Two"`)
	assert.Equal(t, exitFailure, code, "stdout: %s\nstderr: %s", stdout, stderr)
	assert.Contains(t, stdout, "Artist/X (2000) collides with the album at Artist/One (2000)")
	assert.True(t, e.exists("Artist/Two (2000)/01. Song 1.flac"))
	rels, err := d.Q.ListReleases(context.Background())
	assert.NoError(t, err)
	assert.NotContains(t, rels[1].Data, "Changed")
	pins, _ := d.Q.ListPins(context.Background())
	assert.Equal(t, 1, len(pins))
}

func TestRefreshPlansAgainstAcceptedIntent(t *testing.T) {
	t.Run("a failed write still reserves the directory", func(t *testing.T) {
		e, srv := twoLinked(t)
		retitleAlbum(srv, 1, "X")
		retitleAlbum(srv, 2, "X")
		// One's snapshot commits, then an outside edit makes its write
		// fail.
		setHook(t, crash.IntentCommitted, func() { e.sameSizeEdit(t, "Artist/One (2000)/01. Song 1.flac", "Song Z") })
		code, stdout, stderr := e.cmd(t, "refresh", "--apply", "--no-cache")
		assert.Equal(t, exitFailure, code, "stdout: %s\nstderr: %s", stdout, stderr)
		assert.Contains(t, stdout, "Artist/X (2000) collides with the album at Artist/One (2000)")
		assert.True(t, e.exists("Artist/Two (2000)/01. Song 1.flac"))
		d := e.openDB(t)
		rels, _ := d.Q.ListReleases(context.Background())
		assert.Contains(t, rels[0].Data, `"title":"X"`)
		assert.NotContains(t, rels[1].Data, `"title":"X"`)
	})

	t.Run("a directory freed earlier can be taken", func(t *testing.T) {
		e, srv := twoLinked(t)
		retitleAlbum(srv, 1, "Uno")
		retitleAlbum(srv, 2, "One")
		code, stdout, stderr := e.cmd(t, "refresh", "--apply", "--no-cache")
		assert.Equal(t, exitOK, code, "stdout: %s\nstderr: %s", stdout, stderr)
		assert.True(t, e.exists("Artist/Uno (2000)/01. Song 1.flac"))
		assert.True(t, e.exists("Artist/One (2000)/01. Song 1.flac"))
		assert.False(t, e.exists("Artist/Two (2000)"))
		e.recovers(t, nil)
	})
}
