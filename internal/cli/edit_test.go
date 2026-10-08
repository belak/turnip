package cli

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/alecthomas/assert/v2"

	"github.com/belak/turnip/internal/config"
	"github.com/belak/turnip/internal/crash"
	"github.com/belak/turnip/internal/fixture"
	"github.com/belak/turnip/internal/lock"
)

// allAlbums selects every album. A bare "true" would be read as the
// value of a preceding --apply.
const allAlbums = "len(tracks) > 0"

// retitle is an editor step renaming track 1.
var retitle = editStep{Replace: [][2]string{{`title = "Song 1"`, `title = "Edited"`}}}

const editedPath = "Artist/Album (2000)/01. Edited.flac"

func TestEditModes(t *testing.T) {
	e, tracks := imported(t, albumOpts{})
	seen := e.editor(t, retitle)
	before := e.snapshot(t)

	for _, args := range [][]string{{}, {"--apply"}, {"--dry-run"}} {
		code, _, stderr := e.cmd(t, append(append([]string{"edit"}, args...), allAlbums)...)
		assert.Equal(t, exitUsage, code)
		assert.Contains(t, stderr, "edit needs a terminal")
	}
	code, _, stderr := e.answer(t, "", "edit", "--apply", "--dry-run", allAlbums)
	assert.Equal(t, exitUsage, code)
	assert.Contains(t, stderr, "mutually exclusive")
	code, _, _ = e.answer(t, "", "edit")
	assert.Equal(t, exitUsage, code)
	assert.Equal(t, "", seen(0), "the editor never opened")

	code, stdout, _ := e.answer(t, "", "edit", `album == "nothing"`)
	assert.Equal(t, exitOK, code)
	assert.Contains(t, stdout, "no changes (no albums match)")

	// A dry run opens the editor, shows the diff, and changes nothing.
	code, stdout, stderr = e.answer(t, "", "edit", "--dry-run", allAlbums)
	assert.Equal(t, exitOK, code, "stdout: %s\nstderr: %s", stdout, stderr)
	assert.Contains(t, stdout, `pin       01. Song 1.flac title: "Song 1" -> "Edited"`)
	assert.Contains(t, stdout, `retag     ~TITLE "Song 1" -> "Edited"  (01. Song 1.flac)`)
	assert.Contains(t, stdout, "-> "+editedPath)
	assert.NotContains(t, stderr, "Apply these edits?")
	assert.Equal(t, before, e.snapshot(t))
	assert.Contains(t, seen(0), "[[album]]\n# Artist/Album (2000)\nid = \"a1\"  # read-only\n")
	_, show, _ := e.cmd(t, "show", allAlbums)
	assert.NotContains(t, show, "pinned")

	// --apply skips only the menu.
	e.editor(t, retitle)
	code, stdout, stderr = e.answer(t, "", "edit", "--apply", allAlbums)
	assert.Equal(t, exitOK, code, "stdout: %s\nstderr: %s", stdout, stderr)
	assert.NotContains(t, stderr, "Apply these edits?")
	assert.Contains(t, stdout, "1 album(s) edited: 1 applied")
	assert.False(t, e.exists(tracks[0]))
	assert.Equal(t, []string{"Edited"}, e.readTags(t, editedPath)["TITLE"])
}

func TestEditApproveAndDiscard(t *testing.T) {
	tests := []struct {
		name    string
		answer  string
		applied bool
	}{
		{name: "apply", answer: "a\n", applied: true},
		{name: "discard", answer: "d\n"},
		{name: "default is discard", answer: "\n"},
		{name: "end of input discards", answer: ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			e, tracks := imported(t, albumOpts{sidecars: true})
			e.editor(t, retitle)
			before := e.snapshot(t)
			code, stdout, stderr := e.answer(t, tt.answer, "edit", allAlbums)
			assert.Equal(t, exitOK, code, "stdout: %s\nstderr: %s", stdout, stderr)
			assert.Contains(t, stderr, "Apply these edits? [a]pply / [e]dit again / [d]iscard (default)")
			_, show, _ := e.cmd(t, "show", allAlbums)
			if !tt.applied {
				assert.Contains(t, stdout, "discarded; nothing changed")
				assert.Equal(t, before, e.snapshot(t))
				assert.NotContains(t, show, "pinned")
				return
			}
			assert.Equal(t, []string{"Edited"}, e.readTags(t, editedPath)["TITLE"])
			assert.True(t, e.exists("Artist/Album (2000)/01. Edited.lrc"), "the paired sidecar follows")
			assert.False(t, e.exists(tracks[0]))
			assert.Contains(t, show, "pinned Edited")

			// The pin is durable: nothing is left to do.
			code, stdout, _ = e.cmd(t, "reconcile", "--apply")
			assert.Equal(t, exitOK, code)
			assert.Contains(t, stdout, "no changes")
			_, status, _ := e.cmd(t, "status")
			assert.Contains(t, status, "config gate: clear")
			assert.NotContains(t, status, "out of date")
		})
	}
}

func TestEditUnchanged(t *testing.T) {
	e, _ := imported(t, albumOpts{})
	// Comments and whitespace are not changes.
	e.editor(t, editStep{Replace: [][2]string{{"[[album]]\n", "[[album]]\n# a note\n\n"}}})
	before := e.snapshot(t)
	code, stdout, stderr := e.answer(t, "", "edit", allAlbums)
	assert.Equal(t, exitOK, code, "stdout: %s\nstderr: %s", stdout, stderr)
	assert.Contains(t, stdout, "no changes")
	assert.NotContains(t, stderr, "Apply these edits?")
	assert.Equal(t, before, e.snapshot(t))
}

func TestEditorFails(t *testing.T) {
	e, _ := imported(t, albumOpts{})
	e.editor(t, editStep{Replace: [][2]string{{"not in the document", ""}}})
	code, _, stderr := e.answer(t, "a\n", "edit", allAlbums)
	assert.Equal(t, exitFailure, code)
	assert.Contains(t, stderr, "nothing changed")
}

func TestEditValidationReopens(t *testing.T) {
	e, _ := imported(t, albumOpts{})
	seen := e.editor(t,
		editStep{Replace: [][2]string{{`title = "Song 1"`, `title = ""`}, {"  disc = 1\n  number = 2", "  disc = 1\n  number = 2\n  albumartist = \"X\""}}},
		editStep{Replace: [][2]string{{`title = ""`, `title = "Fixed"`}, {"  albumartist = \"X\"\n", ""}}},
	)
	code, stdout, stderr := e.answer(t, "a\n", "edit", allAlbums)
	assert.Equal(t, exitOK, code, "stdout: %s\nstderr: %s", stdout, stderr)
	reopened := seen(1)
	assert.Contains(t, reopened, "# error: album a1, track t1 (01. Song 1.flac): title is required; it cannot be empty\n")
	assert.Contains(t, reopened, "# error: album a1, track t2 (02. Song 2.flac): albumartist is an album field")
	assert.Contains(t, reopened, `title = ""`, "the user's edits are kept")
	assert.Equal(t, []string{"Fixed"}, e.readTags(t, "Artist/Album (2000)/01. Fixed.flac")["TITLE"])
}

func TestEditGivesUpOnUnfixedErrors(t *testing.T) {
	e, _ := imported(t, albumOpts{})
	e.editor(t, editStep{Replace: [][2]string{{`pinned = []`, `pinned = ["year"]`}}})
	before := e.snapshot(t)
	code, stdout, stderr := e.answer(t, "", "edit", allAlbums)
	assert.Equal(t, exitFailure, code, "stdout: %s\nstderr: %s", stdout, stderr)
	assert.Contains(t, stderr, "pinned: year cannot be pinned on an album")
	assert.Contains(t, stderr, "the document still has errors; nothing changed")
	assert.Equal(t, before, e.snapshot(t))
}

func TestEditUnpin(t *testing.T) {
	e, _ := imported(t, albumOpts{})
	// Pin the album artist; the album moves to the leader's folder.
	e.editor(t, editStep{Replace: [][2]string{{`albumartist = "Artist"`, `albumartist = "Leader"`}}})
	code, stdout, stderr := e.answer(t, "a\n", "edit", allAlbums)
	assert.Equal(t, exitOK, code, "stdout: %s\nstderr: %s", stdout, stderr)
	assert.True(t, e.exists("Leader/Album (2000)/01. Song 1.flac"))
	assert.False(t, e.exists("Artist"))

	// Unpinning and changing the value together is rejected; then unpin.
	seen := e.editor(t,
		editStep{Replace: [][2]string{{`pinned = ["albumartist"]`, `pinned = []`}, {`albumartist = "Leader"`, `albumartist = "Other"`}}},
		editStep{Replace: [][2]string{{`albumartist = "Other"`, `albumartist = "Leader"`}}},
	)
	code, stdout, stderr = e.answer(t, "a\n", "edit", allAlbums)
	assert.Equal(t, exitOK, code, "stdout: %s\nstderr: %s", stdout, stderr)
	assert.Contains(t, seen(0), "albumartist = \"Leader\"\n# upstream: \"Artist\"\n")
	assert.Contains(t, seen(1), "# error: album a1: albumartist: change the value or unpin, not both")
	assert.Contains(t, stdout, `unpin     albumartist: "Leader" -> "Artist" (upstream)`)
	assert.True(t, e.exists("Artist/Album (2000)/01. Song 1.flac"))
	assert.False(t, e.exists("Leader"))
	_, show, _ := e.cmd(t, "show", allAlbums)
	assert.NotContains(t, show, "pinned")
}

func TestEditAgain(t *testing.T) {
	e, _ := imported(t, albumOpts{})
	seen := e.editor(t, retitle, editStep{Replace: [][2]string{{`title = "Song 2"`, `title = "Also"`}}})
	code, stdout, stderr := e.answer(t, "e\na\n", "edit", allAlbums)
	assert.Equal(t, exitOK, code, "stdout: %s\nstderr: %s", stdout, stderr)
	assert.Contains(t, seen(1), `title = "Edited"`, "edit again keeps the saved document")
	assert.Equal(t, []string{"Edited"}, e.readTags(t, editedPath)["TITLE"])
	assert.Equal(t, []string{"Also"}, e.readTags(t, "Artist/Album (2000)/02. Also.flac")["TITLE"])
}

func TestEditOneApprovalForSeveralAlbums(t *testing.T) {
	e, _ := imported(t, albumOpts{})
	e.album(t, "Artist/Other (2000)", albumOpts{title: "Other", tone: 1500})
	code, stdout, stderr := e.answer(t, "i\n", "import", e.master)
	assert.Equal(t, exitOK, code, "stdout: %s\nstderr: %s", stdout, stderr)
	e.editor(t, editStep{Replace: [][2]string{{`date = "2000"`, `date = "2001"`}, {`date = "2000"`, `date = "2002"`}}})
	code, stdout, stderr = e.answer(t, "a\n", "edit", allAlbums)
	assert.Equal(t, exitOK, code, "stdout: %s\nstderr: %s", stdout, stderr)
	assert.Equal(t, 1, strings.Count(stderr, "Apply these edits?"))
	assert.Contains(t, stdout, "2 album(s) edited: 2 applied")
	assert.True(t, e.exists("Artist/Album (2001)/01. Song 1.flac"))
	assert.True(t, e.exists("Artist/Other (2002)/01. Song 1.flac"))
}

func TestEditPinsEmptyAndNumbers(t *testing.T) {
	e, _ := imported(t, albumOpts{extra: []string{"COMPOSER", "Writer"}})
	e.editor(t, editStep{Replace: [][2]string{
		{`composer = "Writer"`, `composer = ""`},
		{"  number = 2", "  number = 7"},
		{`pinned = []`, `pinned = ["genre"]`},
	}})
	code, stdout, stderr := e.answer(t, "a\n", "edit", allAlbums)
	assert.Equal(t, exitOK, code, "stdout: %s\nstderr: %s", stdout, stderr)
	_, ok := e.readTags(t, "Artist/Album (2000)/01. Song 1.flac")["COMPOSER"]
	assert.False(t, ok, "pinned empty removes the tag")
	assert.Equal(t, []string{"7"}, e.readTags(t, "Artist/Album (2000)/07. Song 2.flac")["TRACKNUMBER"])
	_, show, _ := e.cmd(t, "show", allAlbums)
	assert.Contains(t, show, `pinned ""`)
	assert.Contains(t, show, "pinned 7")
}

func TestEditGates(t *testing.T) {
	t.Run("config gate", func(t *testing.T) {
		e, _ := imported(t, albumOpts{})
		seen := e.editor(t, retitle)
		e.writeConfig(t, renameConfig)
		code, _, stderr := e.answer(t, "a\n", "edit", allAlbums)
		assert.Equal(t, exitUsage, code)
		assert.Contains(t, stderr, "run: turnip reconcile")
		assert.Equal(t, "", seen(0))
	})
	t.Run("root marker", func(t *testing.T) {
		e, _ := imported(t, albumOpts{})
		seen := e.editor(t, retitle)
		assert.NoError(t, os.RemoveAll(filepath.Join(e.master, ".turnip")))
		code, _, stderr := e.answer(t, "a\n", "edit", allAlbums)
		assert.Equal(t, exitUsage, code, stderr)
		assert.Equal(t, "", seen(0))
	})
	t.Run("second writer", func(t *testing.T) {
		e, _ := imported(t, albumOpts{})
		seen := e.editor(t, retitle)
		dbPath, err := config.DefaultDatabasePath()
		assert.NoError(t, err)
		l, err := lock.Acquire(lock.Path(dbPath))
		assert.NoError(t, err)
		t.Cleanup(func() { _ = l.Release() })
		code, _, stderr := e.answer(t, "a\n", "edit", allAlbums)
		assert.Equal(t, exitFailure, code)
		assert.Contains(t, stderr, "another turnip is writing")
		assert.Equal(t, "", seen(0))
	})
}

func TestEditOutsideEditDuringSession(t *testing.T) {
	tests := []struct {
		name string
		// change edits track 2 outside Turnip while the editor is open.
		change func(t *testing.T, e *env, track string)
		input  string
		args   []string
		code   int
		want   string
		// title is track 2's title afterwards; pinned says whether track
		// 1's edit was saved.
		title  string
		pinned bool
	}{
		{
			name: "apply skips the album",
			change: func(t *testing.T, e *env, tr string) {
				e.metaflac(t, tr, "--remove-tag=TITLE", "--set-tag=TITLE=Outside")
			},
			args: []string{"--apply"}, code: exitFailure, want: "skipped: outside edits need a decision", title: "Outside",
		},
		{
			name:   "preserved mtime",
			change: func(t *testing.T, e *env, tr string) { e.sameSizeEdit(t, tr, "Song X") },
			args:   []string{"--apply"}, code: exitFailure, want: `TITLE: file "Song X"`, title: "Song X",
		},
		{
			name: "overwrite",
			change: func(t *testing.T, e *env, tr string) {
				e.metaflac(t, tr, "--remove-tag=TITLE", "--set-tag=TITLE=Outside")
			},
			input: "o\na\n", code: exitOK, want: "conflict  02. Song 2.flac: edited outside Turnip", title: "Song 2", pinned: true,
		},
		{
			name: "pin file value",
			change: func(t *testing.T, e *env, tr string) {
				e.metaflac(t, tr, "--remove-tag=TITLE", "--set-tag=TITLE=Outside")
			},
			input: "p\na\n", code: exitOK, want: "-> Artist/Album (2000)/02. Outside.flac", title: "Outside", pinned: true,
		},
		{
			name: "skip album",
			change: func(t *testing.T, e *env, tr string) {
				e.metaflac(t, tr, "--remove-tag=TITLE", "--set-tag=TITLE=Outside")
			},
			input: "s\na\n", code: exitFailure, want: "skipped Artist/Album (2000)", title: "Outside",
		},
		{
			name: "replaced audio",
			change: func(t *testing.T, e *env, tr string) {
				fixture.FLAC{Tone: 2000, Tags: fixture.Tags("TITLE", "Song 2")}.Write(t, filepath.Join(e.master, tr))
			},
			args: []string{"--apply"}, code: exitFailure, want: "audio differs from the catalog", title: "Song 2",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			e, tracks := imported(t, albumOpts{})
			e.editor(t, retitle)
			setHook(t, crash.EditorClosed, func() { tt.change(t, e, tracks[1]) })
			code, stdout, stderr := e.answer(t, tt.input, append(append([]string{"edit"}, tt.args...), allAlbums)...)
			assert.Equal(t, tt.code, code, "stdout: %s\nstderr: %s", stdout, stderr)
			assert.Contains(t, stdout+stderr, tt.want)

			title2 := tracks[1]
			if tt.pinned && tt.title != "Song 2" {
				title2 = "Artist/Album (2000)/02. " + tt.title + ".flac"
			}
			assert.Equal(t, []string{tt.title}, e.readTags(t, title2)["TITLE"])
			_, show, _ := e.cmd(t, "show", allAlbums)
			if !tt.pinned {
				assert.NotContains(t, show, "pinned")
				assert.True(t, e.exists(tracks[0]), "nothing written")
				return
			}
			assert.Contains(t, show, "pinned Edited")
			assert.Equal(t, []string{"Edited"}, e.readTags(t, editedPath)["TITLE"])
			code, stdout, _ = e.cmd(t, "reconcile", "--apply")
			assert.Equal(t, exitOK, code)
			assert.Contains(t, stdout, "no changes")
		})
	}
}

func TestEditChangeAtApproval(t *testing.T) {
	tests := []struct {
		name   string
		step   editStep
		change func(t *testing.T, e *env, tracks []string)
	}{
		{
			name:   "the edited track",
			step:   retitle,
			change: func(t *testing.T, e *env, tracks []string) { e.sameSizeEdit(t, tracks[0], "Song X") },
		},
		{
			name:   "an unchanged track",
			step:   retitle,
			change: func(t *testing.T, e *env, tracks []string) { e.sameSizeEdit(t, tracks[1], "Song X") },
		},
		{
			name: "a pin-only edit",
			step: editStep{Replace: [][2]string{{`pinned = []`, `pinned = ["album"]`}}},
			change: func(t *testing.T, e *env, tracks []string) {
				assert.NoError(t, os.Remove(filepath.Join(e.master, tracks[1])))
			},
		},
		{
			name: "a sidecar",
			step: retitle,
			change: func(t *testing.T, e *env, tracks []string) {
				fixture.WriteFile(t, filepath.Join(e.master, "Artist/Album (2000)/rip.log"), []byte("new"))
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			e, tracks := imported(t, albumOpts{sidecars: true})
			e.editor(t, tt.step)
			// An outside change while the menu waits.
			r := &sideEffectReader{lines: []string{"a"}, before: map[int]func(){0: func() { tt.change(t, e, tracks) }}}
			code, stdout, stderr := e.answerWith(t, r, "edit", allAlbums)
			assert.Equal(t, exitFailure, code, "stdout: %s\nstderr: %s", stdout, stderr)
			assert.Contains(t, stderr, "edits to this album were not saved")
			assert.True(t, e.exists(tracks[0]), "nothing written")
			_, show, _ := e.cmd(t, "show", allAlbums)
			assert.NotContains(t, show, "pinned")
		})
	}

	// The next run sees an outside edit as a conflict.
	e, tracks := imported(t, albumOpts{})
	e.editor(t, retitle)
	r := &sideEffectReader{lines: []string{"a"}, before: map[int]func(){0: func() { e.sameSizeEdit(t, tracks[1], "Song X") }}}
	code, _, stderr := e.answerWith(t, r, "edit", allAlbums)
	assert.Equal(t, exitFailure, code)
	assert.Contains(t, stderr, "changed since the proposal")
	code, stdout, _ := e.cmd(t, "reconcile", "--apply")
	assert.Equal(t, exitFailure, code)
	assert.Contains(t, stdout, "conflict  02. Song 2.flac")
}

// A pin chosen at a conflict can move an album onto another's new
// directory; the final plans are checked again.
func TestEditConflictPinCollides(t *testing.T) {
	e, tracks := imported(t, albumOpts{})
	e.album(t, "Artist/Other (2000)", albumOpts{title: "Other", tone: 1500})
	code, stdout, stderr := e.answer(t, "i\n", "import", e.master)
	assert.Equal(t, exitOK, code, "stdout: %s\nstderr: %s", stdout, stderr)
	e.editor(t, editStep{Replace: [][2]string{{`genre = ""`, `genre = "Jazz"`}, {`album = "Other"`, `album = "Third"`}}})
	var before map[string]string
	setHook(t, crash.EditorClosed, func() {
		for _, tr := range tracks {
			e.metaflac(t, tr, "--remove-tag=ALBUM", "--set-tag=ALBUM=Third")
		}
		before = e.snapshot(t)
	})
	code, stdout, stderr = e.answer(t, "p\no\na\n", "edit", allAlbums)
	assert.Equal(t, exitFailure, code, "stdout: %s\nstderr: %s", stdout, stderr)
	assert.Contains(t, stdout, "Artist/Third (2000) collides with 1 other album(s)")
	assert.Equal(t, before, e.snapshot(t))
	_, show, _ := e.cmd(t, "show", allAlbums)
	assert.NotContains(t, show, "pinned")
}

// pinnedNotWritten leaves album Album pinned to album "X" with nothing
// written, as after a kill right after the edit's intent commit. Artist/X
// (2000) does not exist, but the catalog reserves it.
func pinnedNotWritten(t *testing.T, e *env) {
	t.Helper()
	e.editor(t, editStep{Replace: [][2]string{{`album = "Album"`, `album = "X"`}}})
	e.crashAt(t, crash.IntentCommitted, "a\n", "edit", `album == "Album"`)
	assert.False(t, e.exists("Artist/X (2000)"))
}

// An album refused at approval keeps its stored pins, so another album
// may not take the directory they reserve.
func TestEditRecheckFailureKeepsReservation(t *testing.T) {
	e, tracks := imported(t, albumOpts{})
	e.album(t, "Artist/Other (2000)", albumOpts{title: "Other", tone: 1500})
	code, stdout, stderr := e.answer(t, "i\n", "import", e.master)
	assert.Equal(t, exitOK, code, "stdout: %s\nstderr: %s", stdout, stderr)
	pinnedNotWritten(t, e)

	e.editor(t, editStep{Replace: [][2]string{{`album = "X"`, `album = "Y"`}, {`album = "Other"`, `album = "X"`}}})
	r := &sideEffectReader{lines: []string{"a"}, before: map[int]func(){0: func() { e.sameSizeEdit(t, tracks[0], "Song X") }}}
	code, stdout, stderr = e.answerWith(t, r, "edit", allAlbums)
	assert.Equal(t, exitFailure, code, "stdout: %s\nstderr: %s", stdout, stderr)
	assert.Contains(t, stderr, "Artist/Other (2000): Artist/X (2000) collides with the album at Artist/Album (2000); an edition suffix is needed; edits to this album were not saved")
	assert.True(t, e.exists("Artist/Other (2000)/01. Song 1.flac"))
	assert.False(t, e.exists("Artist/X (2000)"))
	_, show, _ := e.cmd(t, "show", `album == "Other"`)
	assert.NotContains(t, show, "pinned")
}

// Dropping colliding plans can reserve another directory, which drops
// more plans.
func TestEditChainedCollisions(t *testing.T) {
	e, _ := imported(t, albumOpts{})
	e.album(t, "Artist/Other (2000)", albumOpts{title: "Other", tone: 1500})
	e.album(t, "Artist/Third (2000)", albumOpts{title: "Third", tone: 2500})
	code, stdout, stderr := e.answer(t, "i\ni\n", "import", e.master)
	assert.Equal(t, exitOK, code, "stdout: %s\nstderr: %s", stdout, stderr)
	pinnedNotWritten(t, e)

	e.editor(t, editStep{Replace: [][2]string{
		{`album = "X"`, `album = "T"`}, {`album = "Other"`, `album = "T"`}, {`album = "Third"`, `album = "X"`},
	}})
	code, stdout, _ = e.answer(t, "", "edit", "--dry-run", allAlbums)
	assert.Equal(t, exitFailure, code)
	assert.Equal(t, 3, strings.Count(stdout, "would skip: blocked"), stdout)
	assert.Contains(t, stdout, "Artist/X (2000) collides with the album at Artist/Album (2000)")
}

func TestEditBlocked(t *testing.T) {
	t.Run("missing file", func(t *testing.T) {
		e, tracks := imported(t, albumOpts{})
		e.editor(t, retitle)
		assert.NoError(t, os.Remove(filepath.Join(e.master, tracks[1])))
		code, stdout, _ := e.answer(t, "", "edit", "--apply", allAlbums)
		assert.Equal(t, exitFailure, code)
		assert.Contains(t, stdout, "missing master file")
		assert.Contains(t, stdout, "skipped: blocked; edits to this album are not saved")
		assert.True(t, e.exists(tracks[0]))
	})
	t.Run("collision with another album", func(t *testing.T) {
		e, _ := imported(t, albumOpts{})
		e.album(t, "Artist/Other (2000)", albumOpts{title: "Other", tone: 1500})
		code, stdout, stderr := e.answer(t, "i\n", "import", e.master)
		assert.Equal(t, exitOK, code, "stdout: %s\nstderr: %s", stdout, stderr)
		e.editor(t, editStep{Replace: [][2]string{{`album = "Other"`, `album = "Album"`}}})
		code, stdout, _ = e.answer(t, "", "edit", "--dry-run", allAlbums)
		assert.Equal(t, exitFailure, code)
		assert.Contains(t, stdout, "an edition suffix is needed")
		assert.Contains(t, stdout, "would skip: blocked")
	})
}

func TestEditInterrupt(t *testing.T) {
	t.Run("during the editor session", func(t *testing.T) {
		e, _ := imported(t, albumOpts{})
		e.editor(t, retitle)
		ctx, cancel := context.WithCancel(context.Background())
		setCancelHook(t, crash.EditorClosed, cancel)
		before := e.snapshot(t)
		code, _, stderr := answerCtx(t, ctx, e, "a\n", "edit", allAlbums)
		assert.Equal(t, exitFailure, code)
		assert.Contains(t, stderr, "interrupted; nothing changed")
		assert.Equal(t, before, e.snapshot(t))
	})
	t.Run("mid-write", func(t *testing.T) {
		e, _ := imported(t, albumOpts{tracks: 3})
		e.editor(t, editStep{Replace: [][2]string{{`albumartist = "Artist"`, `albumartist = "Leader"`}}})
		ctx, cancel := context.WithCancel(context.Background())
		setCancelHook(t, crash.ContentRenamed, cancel)
		code, stdout, stderr := answerCtx(t, ctx, e, "a\n", "edit", allAlbums)
		assert.Equal(t, exitFailure, code, "stdout: %s\nstderr: %s", stdout, stderr)
		assert.Contains(t, stderr, "interrupted; the pins are saved")
		assert.Equal(t, 0, len(e.staging(t)))
		_, status, _ := e.cmd(t, "status")
		assert.Contains(t, status, "out of date")
		e.recovers(t, nil)
		assert.True(t, e.exists("Leader/Album (2000)/03. Song 3.flac"))
	})
}

func TestHardKillEdit(t *testing.T) {
	leader := editStep{Replace: [][2]string{{`albumartist = "Artist"`, `albumartist = "Leader"`}}}
	moved := []string{
		"Leader/Album (2000)/01. Song 1.flac", "Leader/Album (2000)/01. Song 1.lrc",
		"Leader/Album (2000)/02. Song 2.flac", "Leader/Album (2000)/cover.jpg", "Leader/Album (2000)/rip.log",
	}
	tests := []struct {
		name  string
		step  editStep
		point string
		want  []string
	}{
		{name: "after committing the pins", step: leader, point: crash.IntentCommitted, want: moved},
		{name: "retag, between rename and record", step: leader, point: crash.ContentRenamed, want: moved},
		{name: "second retag", step: leader, point: crash.ContentRenamed + ":2", want: moved},
		{name: "move after a retag", step: leader, point: crash.PathRenamed, want: moved},
		{name: "cover move", step: leader, point: crash.PathRenamed + ":3", want: moved},
		{name: "sidecar move", step: leader, point: crash.PathRenamed + ":5", want: moved},
		{
			name: "track rename", step: retitle, point: crash.PathRenamed,
			want: []string{
				"Artist/Album (2000)/01. Edited.flac", "Artist/Album (2000)/01. Edited.lrc",
				"Artist/Album (2000)/02. Song 2.flac", "Artist/Album (2000)/cover.jpg", "Artist/Album (2000)/rip.log",
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			e, _ := imported(t, albumOpts{cover: 64, sidecars: true})
			e.editor(t, tt.step)
			e.crashAt(t, tt.point, "a\n", "edit", allAlbums)
			e.recovers(t, tt.want)
			_, show, _ := e.cmd(t, "show", allAlbums)
			assert.Contains(t, show, "pinned")
		})
	}
}
