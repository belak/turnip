package cli

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/alecthomas/assert/v2"

	"github.com/belak/turnip/internal/crash"
)

func TestForget(t *testing.T) {
	e, tracks := imported(t, albumOpts{cover: 64, sidecars: true})
	e.editor(t, retitle)
	code, stdout, stderr := e.answer(t, "a\n", "edit", allAlbums)
	assert.Equal(t, exitOK, code, "stdout: %s\nstderr: %s", stdout, stderr)
	before := e.snapshot(t)

	code, _, stderr = e.cmd(t, "forget", allAlbums)
	assert.Equal(t, exitUsage, code)
	assert.Contains(t, stderr, "not a terminal")
	code, _, _ = e.cmd(t, "forget", "--apply")
	assert.Equal(t, exitUsage, code)

	code, stdout, _ = e.cmd(t, "forget", "--apply", `album == "nothing"`)
	assert.Equal(t, exitOK, code)
	assert.Contains(t, stdout, "no changes (no albums match)")

	// Preview and declining change nothing.
	code, stdout, _ = e.cmd(t, "forget", "--dry-run", allAlbums)
	assert.Equal(t, exitOK, code)
	assert.Contains(t, stdout, "forget    2 track(s), 3 other file(s), 1 pin(s); the files stay in place")
	for _, input := range []string{"\n", "n\n", ""} {
		code, stdout, stderr = e.answer(t, input, "forget", allAlbums)
		assert.Equal(t, exitOK, code)
		assert.Contains(t, stderr, "Forget 1 album(s)? [y]es / [n]o (default)")
		assert.Contains(t, stdout, "nothing forgotten")
	}
	_, status, _ := e.cmd(t, "status")
	assert.Contains(t, status, "catalog: 1 album(s)")

	code, stdout, stderr = e.answer(t, "y\n", "forget", allAlbums)
	assert.Equal(t, exitOK, code, "stdout: %s\nstderr: %s", stdout, stderr)
	assert.Contains(t, stdout, "forgot 1 album(s)")
	assert.Equal(t, before, e.snapshot(t), "files are untouched")

	_, status, _ = e.cmd(t, "status")
	assert.Contains(t, status, "catalog: 0 album(s), 0 track(s)")
	assert.Contains(t, status, "1 uncatalogued album director(ies); run: turnip import --dry-run PATH")
	assert.Contains(t, status, "uncatalogued: Artist/Album (2000) (forgotten; 2 audio file(s))")
	d := e.openDB(t)
	for _, table := range []string{"albums", "tracks", "assets", "import_tags", "pins", "analysis", "edition_suffixes"} {
		var n int
		assert.NoError(t, d.QueryRow("SELECT count(*) FROM "+table).Scan(&n))
		assert.Equal(t, 0, n, table)
	}

	// A scan finds the same directory; an in-place import takes it in again
	// from fresh tags, without the forgotten pins.
	code, _, _ = e.cmd(t, "doctor", "--scan")
	assert.Equal(t, exitOK, code)
	_, status, _ = e.cmd(t, "status")
	assert.Contains(t, status, "uncatalogued: Artist/Album (2000) (2 audio file(s))")
	code, stdout, stderr = e.answer(t, "i\n", "import", e.master)
	assert.Equal(t, exitOK, code, "stdout: %s\nstderr: %s", stdout, stderr)
	_, show, _ := e.cmd(t, "show", allAlbums)
	assert.NotContains(t, show, "pinned")
	assert.True(t, e.exists("Artist/Album (2000)/01. Edited.flac"), tracks[0])
}

// forget is the way out for an album with a lost file, even while the
// config gate is blocked.
func TestForgetUnblocksReconcile(t *testing.T) {
	e, tracks := imported(t, albumOpts{})
	e.album(t, "Artist/Other (2000)", albumOpts{title: "Other", tone: 1500})
	code, stdout, stderr := e.answer(t, "i\n", "import", e.master)
	assert.Equal(t, exitOK, code, "stdout: %s\nstderr: %s", stdout, stderr)
	assert.NoError(t, os.Remove(filepath.Join(e.master, tracks[1])))
	e.cmd(t, "doctor", "--scan")
	e.writeConfig(t, renameConfig)

	code, stdout, _ = e.cmd(t, "reconcile", "--apply")
	assert.Equal(t, exitFailure, code)
	assert.Contains(t, stdout, "missing master file")
	_, status, _ := e.cmd(t, "status")
	assert.Contains(t, status, "config gate: blocked")
	assert.Contains(t, status, "missing: "+tracks[1])

	code, stdout, stderr = e.cmd(t, "forget", "--apply", `album == "Album"`)
	assert.Equal(t, exitOK, code, "stdout: %s\nstderr: %s", stdout, stderr)
	assert.True(t, e.exists(tracks[0]), "files are untouched")
	_, status, _ = e.cmd(t, "status")
	assert.NotContains(t, status, "missing")
	assert.Contains(t, status, "uncatalogued: Artist/Album (2000) (forgotten; 2 audio file(s))")

	code, stdout, stderr = e.cmd(t, "reconcile", "--apply")
	assert.Equal(t, exitOK, code, "stdout: %s\nstderr: %s", stdout, stderr)
	_, status, _ = e.cmd(t, "status")
	assert.Contains(t, status, "config gate: clear")
	assert.Contains(t, status, "catalog: 1 album(s)")
	assert.True(t, e.exists(tracks[0]), "the forgotten album is not moved")
}

func TestForgetRootGate(t *testing.T) {
	e, _ := imported(t, albumOpts{})
	assert.NoError(t, os.RemoveAll(filepath.Join(e.master, ".turnip")))
	code, _, _ := e.cmd(t, "forget", "--apply", allAlbums)
	assert.Equal(t, exitUsage, code)
	_, status, _ := e.cmd(t, "status")
	assert.Contains(t, status, "catalog: 1 album(s)")
}

// After an interrupted move an album's tracks sit in two directories;
// both are listed as uncatalogued.
func TestForgetAfterInterruptedMove(t *testing.T) {
	e, _ := imported(t, albumOpts{tracks: 3})
	e.editor(t, editStep{Replace: [][2]string{{`albumartist = "Artist"`, `albumartist = "Leader"`}}})
	ctx, cancel := context.WithCancel(context.Background())
	setCancelHook(t, crash.PathRenamed, cancel)
	code, _, _ := answerCtx(t, ctx, e, "a\n", "edit", allAlbums)
	assert.Equal(t, exitFailure, code)
	assert.True(t, e.exists("Leader/Album (2000)/01. Song 1.flac"))
	assert.True(t, e.exists("Artist/Album (2000)/02. Song 2.flac"))

	before := e.snapshot(t)
	code, stdout, stderr := e.cmd(t, "forget", "--apply", allAlbums)
	assert.Equal(t, exitOK, code, "stdout: %s\nstderr: %s", stdout, stderr)
	assert.Equal(t, before, e.snapshot(t))
	_, status, _ := e.cmd(t, "status")
	assert.Contains(t, status, "2 uncatalogued album director(ies)")
	assert.Contains(t, status, "uncatalogued: Artist/Album (2000) (forgotten; 2 audio file(s))")
	assert.Contains(t, status, "uncatalogued: Leader/Album (2000) (forgotten; 1 audio file(s))")
	assert.NotContains(t, status, "uncatalogued: . ")
}

func TestForgetDiscDirectories(t *testing.T) {
	t.Run("interrupted multi-disc import", func(t *testing.T) {
		e := newEnv(t)
		e.initRoot(t)
		e.album(t, "Artist/Album (2000)", albumOpts{tracks: 4, discs: 2})
		ctx, cancel := context.WithCancel(context.Background())
		setCancelHook(t, crash.ContentRenamed, cancel)
		code, _, _ := answerCtx(t, ctx, e, "i\n", "import", e.master)
		assert.Equal(t, exitFailure, code)
		assert.True(t, e.exists("Artist/Album (2000)/CD2/02 Song 4.flac"))

		code, stdout, stderr := e.cmd(t, "forget", "--apply", allAlbums)
		assert.Equal(t, exitOK, code, "stdout: %s\nstderr: %s", stdout, stderr)
		_, status, _ := e.cmd(t, "status")
		assert.Contains(t, status, "uncatalogued: Artist/Album (2000) (forgotten; 4 audio file(s))")
		assert.Contains(t, status, "1 uncatalogued album director(ies)")
	})
	t.Run("album named like a disc", func(t *testing.T) {
		e := newEnv(t)
		e.initRoot(t)
		e.album(t, "Artist/Album (2000)", albumOpts{tracks: 4, discs: 2})
		code, stdout, stderr := e.answer(t, "i\n", "import", e.master)
		assert.Equal(t, exitOK, code, "stdout: %s\nstderr: %s", stdout, stderr)
		e.editor(t, editStep{Replace: [][2]string{{`album = "Album"`, `album = "CD1 Records"`}}})
		code, stdout, stderr = e.answer(t, "a\n", "edit", allAlbums)
		assert.Equal(t, exitOK, code, "stdout: %s\nstderr: %s", stdout, stderr)

		// Then a date edit killed before any file is written, so the
		// tracks are no longer at their desired paths.
		e.editor(t, editStep{Replace: [][2]string{{`date = "2000"`, `date = "2001"`}}})
		e.crashAt(t, crash.IntentCommitted, "a\n", "edit", allAlbums)

		before := e.snapshot(t)
		code, _, _ = e.cmd(t, "forget", "--apply", allAlbums)
		assert.Equal(t, exitOK, code)
		assert.Equal(t, before, e.snapshot(t))
		_, status, _ := e.cmd(t, "status")
		assert.Contains(t, status, "uncatalogued: Artist/CD1 Records (2000) (forgotten; 4 audio file(s))")
		assert.Contains(t, status, "1 uncatalogued album director(ies)")
	})
}
