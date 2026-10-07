package cli

import (
	"bytes"
	"context"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/alecthomas/assert/v2"

	"github.com/belak/turnip/internal/config"
	"github.com/belak/turnip/internal/db"
	"github.com/belak/turnip/internal/fixture"
	"github.com/belak/turnip/internal/lock"
)

// imported makes an env with one album imported in place and the gate
// armed by a full reconcile.
func imported(t *testing.T, o albumOpts) (*env, []string) {
	t.Helper()
	e := newEnv(t)
	e.initRoot(t)
	tracks := e.album(t, "Artist/Album (2000)", o)
	code, stdout, stderr := e.answer(t, "i\n", "import", e.master)
	assert.Equal(t, exitOK, code, "stdout: %s\nstderr: %s", stdout, stderr)
	code, stdout, stderr = e.cmd(t, "reconcile", "--apply")
	assert.Equal(t, exitOK, code, "stdout: %s\nstderr: %s", stdout, stderr)
	return e, tracks
}

// metaflac edits a master file's tags outside Turnip.
func (e *env) metaflac(t *testing.T, rel string, args ...string) {
	t.Helper()
	out, err := exec.Command("metaflac", append(args, filepath.Join(e.master, rel))...).CombinedOutput()
	assert.NoError(t, err, string(out))
}

// renameConfig changes the album path rule, which changes the master
// policy and moves every album.
const renameConfig = `[paths]
album = ['albumartist', 'album + " [" + pad(year, 4) + "]"', 'pad(number, 2) + " - " + title']
`

func TestPolicyGate(t *testing.T) {
	e, _ := imported(t, albumOpts{tracks: 2})

	_, stdout, _ := e.cmd(t, "status")
	assert.Contains(t, stdout, "config gate: clear")

	// A profile-only change does not block.
	assert.NoError(t, os.Mkdir(filepath.Join(e.dir, "mp3"), 0o755))
	e.writeConfig(t, "[profiles.mp3]\nroot = \""+filepath.Join(e.dir, "mp3")+"\"\n")
	_, stdout, _ = e.cmd(t, "status")
	assert.Contains(t, stdout, "config gate: clear")

	// A path rule change blocks writers, but not reconcile or readers.
	e.writeConfig(t, renameConfig)
	code, _, stderr := e.cmd(t, "import", "--dry-run", e.master)
	assert.Equal(t, exitUsage, code)
	assert.Contains(t, stderr, "run: turnip reconcile")
	code, stdout, stderr = e.cmd(t, "status")
	assert.Equal(t, exitOK, code)
	assert.Contains(t, stdout, "config gate: blocked")
	assert.Contains(t, stderr, "master policy in the config changed")

	// A dry run proposes the moves and changes nothing.
	before := e.snapshot(t)
	code, stdout, _ = e.cmd(t, "reconcile", "--dry-run")
	assert.Equal(t, exitOK, code, stdout)
	assert.Contains(t, stdout, "-> Artist/Album [2000]/01 - Song 1.flac")
	assert.Equal(t, before, e.snapshot(t))

	// A scoped reconcile is allowed but leaves the gate blocked.
	code, stdout, stderr = e.cmd(t, "reconcile", "--apply", `album == "nothing"`)
	assert.Equal(t, exitOK, code, "stdout: %s\nstderr: %s", stdout, stderr)
	_, stdout, _ = e.cmd(t, "status")
	assert.Contains(t, stdout, "config gate: blocked")

	// A full reconcile moves everything, removes emptied directories, and
	// clears the gate.
	code, stdout, stderr = e.cmd(t, "reconcile", "--apply")
	assert.Equal(t, exitOK, code, "stdout: %s\nstderr: %s", stdout, stderr)
	assert.True(t, e.exists("Artist/Album [2000]/01 - Song 1.flac"))
	assert.False(t, e.exists("Artist/Album (2000)"))
	_, stdout, _ = e.cmd(t, "status")
	assert.Contains(t, stdout, "config gate: clear")
	code, _, _ = e.cmd(t, "import", "--dry-run", e.master)
	assert.Equal(t, exitOK, code)
}

func TestConfigValidation(t *testing.T) {
	e := newEnv(t)
	e.writeConfig(t, "[profiles.mp3]\nroot = \""+filepath.Join(e.master, "mp3")+"\"\n")
	assert.NoError(t, os.Mkdir(filepath.Join(e.master, "mp3"), 0o755))
	code, _, stderr := e.cmd(t, "reconcile", "--apply")
	assert.Equal(t, exitUsage, code)
	assert.Contains(t, stderr, "overlaps library.master")
}

func TestOutsideEdit(t *testing.T) {
	tests := []struct {
		name   string
		input  string
		args   []string
		code   int
		title  string
		pinned bool
		path   string
	}{
		{name: "apply skips", args: []string{"--apply"}, code: exitFailure, title: "Edited"},
		{name: "skip album", input: "s\n", code: exitFailure, title: "Edited"},
		{name: "overwrite", input: "o\ny\n", code: exitOK, title: "Song 1"},
		{name: "pin file value", input: "p\ny\n", code: exitOK, title: "Edited", pinned: true, path: "Artist/Album (2000)/01. Edited.flac"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			e, tracks := imported(t, albumOpts{})
			e.metaflac(t, tracks[0], "--remove-tag=TITLE", "--set-tag=TITLE=Edited")
			// Change the policy too, so the gate shows whether the run
			// completed.
			e.writeConfig(t, "[policy]\nfeatured_in_title = \"(ft. {})\"\n")

			code, stdout, stderr := e.answer(t, tt.input, append([]string{"reconcile"}, tt.args...)...)
			assert.Equal(t, tt.code, code, "stdout: %s\nstderr: %s", stdout, stderr)
			assert.Contains(t, stdout, "conflict  01. Song 1.flac: edited outside Turnip")
			assert.Contains(t, stdout, `TITLE: file "Edited", last written "Song 1", desired "Song 1"`)
			path := tracks[0]
			if tt.path != "" {
				path = tt.path
				assert.Contains(t, stdout, "-> "+tt.path)
			}
			assert.Equal(t, []string{tt.title}, e.readTags(t, path)["TITLE"])

			_, status, _ := e.cmd(t, "status")
			if tt.code == exitOK {
				assert.Contains(t, status, "config gate: clear")
				assert.NotContains(t, status, "conflicts:")
			} else {
				assert.Contains(t, status, "config gate: blocked")
				assert.Contains(t, status, "conflicts: 1 track(s)")
			}
			if tt.pinned {
				_, show, _ := e.cmd(t, "show", `album == "Album"`)
				assert.Contains(t, show, `title (1)`)
				assert.Contains(t, show, "pinned Edited")
				// The pin sticks: another reconcile finds nothing.
				code, stdout, _ = e.cmd(t, "reconcile", "--apply")
				assert.Equal(t, exitOK, code)
				assert.Contains(t, stdout, "no changes")
			}
		})
	}
}

func TestPreservedMtimeEdit(t *testing.T) {
	e, tracks := imported(t, albumOpts{})
	path := filepath.Join(e.master, tracks[0])
	info, err := os.Stat(path)
	assert.NoError(t, err)
	// Same-length edit inside the padding, with the mtime put back: the
	// cached stat cannot see it, but the write's precondition reread does.
	e.metaflac(t, tracks[0], "--remove-tag=TITLE", "--set-tag=TITLE=Song X")
	assert.NoError(t, os.Chtimes(path, info.ModTime(), info.ModTime()))
	after, err := os.Stat(path)
	assert.NoError(t, err)
	assert.Equal(t, info.Size(), after.Size())

	e.writeConfig(t, renameConfig)
	code, stdout, stderr := e.cmd(t, "reconcile", "--apply")
	assert.Equal(t, exitFailure, code, "stdout: %s\nstderr: %s", stdout, stderr)
	assert.Contains(t, stderr, "changed since the proposal")
	assert.Equal(t, []string{"Song X"}, e.readTags(t, tracks[0])["TITLE"])

	assert.True(t, e.exists(tracks[0]), "not moved")

	// The next run sees the edit as a conflict.
	code, stdout, _ = e.cmd(t, "reconcile", "--apply")
	assert.Equal(t, exitFailure, code)
	assert.Contains(t, stdout, "conflict  01. Song 1.flac")
}

func TestReplacedAndMissingFiles(t *testing.T) {
	t.Run("replaced", func(t *testing.T) {
		e, tracks := imported(t, albumOpts{})
		fixture.FLAC{Tone: 2000, Tags: fixture.Tags("TITLE", "Other")}.Write(t, filepath.Join(e.master, tracks[0]))
		code, stdout, _ := e.cmd(t, "reconcile", "--apply")
		assert.Equal(t, exitFailure, code)
		assert.Contains(t, stdout, "audio differs from the catalog")
	})
	t.Run("missing", func(t *testing.T) {
		e, tracks := imported(t, albumOpts{})
		assert.NoError(t, os.Remove(filepath.Join(e.master, tracks[1])))
		code, stdout, _ := e.cmd(t, "reconcile", "--apply")
		assert.Equal(t, exitFailure, code)
		assert.Contains(t, stdout, "missing master file: "+tracks[1])
		_, status, _ := e.cmd(t, "status")
		assert.Contains(t, status, "missing: 1 file(s) in 1 album(s)")
	})
}

func TestFileSafety(t *testing.T) {
	tests := []struct {
		name  string
		setup func(t *testing.T, e *env)
		want  string
	}{
		{
			name: "unrelated file at a destination",
			setup: func(t *testing.T, e *env) {
				fixture.WriteFile(t, filepath.Join(e.master, "Artist/Album [2000]/01 - Song 1.flac"), []byte("not ours"))
			},
			want: "destination exists and is not this album's: Artist/Album [2000]/01 - Song 1.flac",
		},
		{
			name: "non-empty destination directory",
			setup: func(t *testing.T, e *env) {
				fixture.WriteFile(t, filepath.Join(e.master, "Artist/Album [2000]/notes.txt"), []byte("x"))
			},
			want: "destination directory holds other files: Artist/Album [2000]/notes.txt",
		},
		{
			name: "symlink in the destination path",
			setup: func(t *testing.T, e *env) {
				assert.NoError(t, os.Symlink(e.dir, filepath.Join(e.master, "Artist/Album [2000]")))
			},
			want: "symlink at",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			e, _ := imported(t, albumOpts{})
			e.writeConfig(t, renameConfig)
			tt.setup(t, e)
			before := e.snapshot(t)
			code, stdout, stderr := e.cmd(t, "reconcile", "--apply")
			assert.Equal(t, exitFailure, code, "stdout: %s\nstderr: %s", stdout, stderr)
			assert.Contains(t, stdout, tt.want)
			assert.Equal(t, before, e.snapshot(t))
		})
	}
}

func TestImportOntoUncataloguedDirectory(t *testing.T) {
	e := newEnv(t)
	e.initRoot(t)
	// Tagged as Other but sitting in the wrong folder; its rendered folder
	// already holds an uncatalogued album.
	e.album(t, "Misfiled", albumOpts{artist: "Other", title: "Thing"})
	e.album(t, "Other/Thing (2000)", albumOpts{artist: "Other", title: "Thing", tone: 1500, extra: []string{"ALBUM", "Thing"}})
	code, stdout, _ := e.answer(t, "s\n", "import", filepath.Join(e.master, "Misfiled"))
	assert.Equal(t, exitFailure, code)
	assert.Contains(t, stdout, "destination exists and is not this album's")
}

func TestSecondWriter(t *testing.T) {
	e := newEnv(t)
	e.initRoot(t)
	dbPath, err := config.DefaultDatabasePath()
	assert.NoError(t, err)
	l, err := lock.Acquire(lock.Path(dbPath))
	assert.NoError(t, err)
	t.Cleanup(func() { _ = l.Release() })

	code, _, stderr := e.cmd(t, "reconcile", "--apply")
	assert.Equal(t, exitFailure, code)
	assert.Contains(t, stderr, "another turnip is writing (pid")

	_, stdout, _ := e.cmd(t, "doctor")
	assert.Contains(t, stdout, "held by pid")
}

func TestAnalysisToggle(t *testing.T) {
	e, tracks := imported(t, albumOpts{})
	gain := e.readTags(t, tracks[0])["REPLAYGAIN_TRACK_GAIN"]
	assert.Equal(t, 1, len(gain))

	e.writeConfig(t, "[analysis]\nreplaygain = false\n")
	code, stdout, stderr := e.cmd(t, "reconcile", "--apply")
	assert.Equal(t, exitOK, code, "stdout: %s\nstderr: %s", stdout, stderr)
	_, ok := e.readTags(t, tracks[0])["REPLAYGAIN_TRACK_GAIN"]
	assert.False(t, ok)

	// Re-enabling rewrites the stored measurements without measuring: a
	// broken rsgain on PATH would fail any measurement.
	fake := t.TempDir()
	assert.NoError(t, os.WriteFile(filepath.Join(fake, "rsgain"), []byte("#!/bin/sh\nexit 9\n"), 0o755))
	t.Setenv("PATH", fake+string(os.PathListSeparator)+os.Getenv("PATH"))
	e.writeConfig(t, "")
	code, stdout, stderr = e.cmd(t, "reconcile", "--apply")
	assert.Equal(t, exitOK, code, "stdout: %s\nstderr: %s", stdout, stderr)
	assert.NotContains(t, stdout, "measure")
	assert.Equal(t, gain, e.readTags(t, tracks[0])["REPLAYGAIN_TRACK_GAIN"])

	// A stale settings key re-measures.
	d, err := db.Open(context.Background(), filepath.Join(e.dir, "data", "turnip", "turnip.db"))
	assert.NoError(t, err)
	_, err = d.Exec("UPDATE analysis SET settings_key = 'old'")
	assert.NoError(t, err)
	assert.NoError(t, d.Close())
	code, stdout, _ = e.cmd(t, "reconcile", "--apply")
	assert.Equal(t, exitFailure, code, "the broken rsgain is used")
	assert.Contains(t, stdout, "measure   ReplayGain for 2 track(s)")
}

func TestInterrupt(t *testing.T) {
	e, tracks := imported(t, albumOpts{tracks: 3})
	e.writeConfig(t, renameConfig)

	ctx, cancel := context.WithCancel(context.Background())
	// Cancel as the first move publishes; that move finishes and is
	// recorded, then the run stops.
	setCancelHook(t, "path-renamed", cancel)
	code, stdout, stderr := runCtx(t, ctx, "--config", e.config, "reconcile", "--apply")
	assert.Equal(t, exitFailure, code, "stdout: %s\nstderr: %s", stdout, stderr)
	assert.Contains(t, stderr, "interrupted")
	assert.Equal(t, 0, len(e.staging(t)))
	moved := 0
	for _, tr := range tracks {
		if !e.exists(tr) {
			moved++
		}
	}
	assert.Equal(t, 1, moved)

	_, status, _ := e.cmd(t, "status")
	assert.Contains(t, status, "out of date")
	assert.Contains(t, status, "config gate: blocked")

	code, stdout, stderr = e.cmd(t, "reconcile", "--apply")
	assert.Equal(t, exitOK, code, "stdout: %s\nstderr: %s", stdout, stderr)
	assert.NotContains(t, stdout, "conflict")
	_, status, _ = e.cmd(t, "status")
	assert.Contains(t, status, "config gate: clear")
	assert.False(t, e.exists("Artist/Album (2000)"))
}

func TestInterruptAtPrompt(t *testing.T) {
	e, tracks := imported(t, albumOpts{})
	e.metaflac(t, tracks[0], "--remove-tag=TITLE", "--set-tag=TITLE=Edited")

	// Nothing ever arrives on stdin; Ctrl-C must still end the prompt.
	stdin, w := io.Pipe()
	t.Cleanup(func() { _ = w.Close() })
	ctx, cancel := context.WithCancel(context.Background())
	time.AfterFunc(200*time.Millisecond, cancel)
	var stdout, stderr bytes.Buffer
	code := Run(ctx, []string{"--config", e.config, "reconcile"}, IO{Stdin: stdin, Stdout: &stdout, Stderr: &stderr, TTY: true, MusicBrainz: mbService})
	assert.Equal(t, exitFailure, code, "stdout: %s\nstderr: %s", stdout.String(), stderr.String())
	assert.Contains(t, stderr.String(), "interrupted")
	assert.Equal(t, []string{"Edited"}, e.readTags(t, tracks[0])["TITLE"])
}
