package cli

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/alecthomas/assert/v2"

	"github.com/belak/turnip/internal/art"
	"github.com/belak/turnip/internal/crash"
	"github.com/belak/turnip/internal/db/dbq"
	"github.com/belak/turnip/internal/fsafe"
	"github.com/belak/turnip/internal/mp3"
	"github.com/belak/turnip/internal/tags"
)

// exportEnv is an imported, reconciled album plus an initialized mp3
// profile root, with extra in the profile's table.
func exportEnv(t *testing.T, o albumOpts, extra string) *env {
	t.Helper()
	e, _ := imported(t, o)
	e.addProfile(t, extra)
	return e
}

func (e *env) addProfile(t *testing.T, extra string) {
	t.Helper()
	e.mp3 = filepath.Join(e.dir, "mp3")
	assert.NoError(t, os.MkdirAll(e.mp3, 0o755))
	e.profileExtra = extra
	e.writeConfig(t, "")
	code, stdout, stderr := e.cmd(t, "doctor", "--init-root", e.mp3)
	assert.Equal(t, exitOK, code, "stdout: %s\nstderr: %s", stdout, stderr)
}

// exported is exportEnv followed by a first export.
func exported(t *testing.T, o albumOpts, extra string) *env {
	t.Helper()
	e := exportEnv(t, o, extra)
	e.export(t, exitOK, "--apply")
	return e
}

// export runs turnip export mp3 and checks its exit code.
func (e *env) export(t *testing.T, want int, args ...string) string {
	t.Helper()
	code, stdout, stderr := e.cmd(t, append(append([]string{"export"}, args...), "mp3")...)
	assert.Equal(t, want, code, "stdout: %s\nstderr: %s", stdout, stderr)
	return stdout
}

// mp3Files hashes every file in the profile root except .turnip.
func (e *env) mp3Files(t *testing.T) map[string]string {
	t.Helper()
	out := map[string]string{}
	err := filepath.WalkDir(e.mp3, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() && d.Name() == ".turnip" {
			return filepath.SkipDir
		}
		if d.Type().IsRegular() {
			rel, _ := filepath.Rel(e.mp3, path)
			out[rel], _, err = fsafe.Hash(path)
		}
		return err
	})
	assert.NoError(t, err)
	return out
}

func (e *env) mp3Read(t *testing.T, rel string) *tags.File {
	t.Helper()
	f, err := tags.Read(filepath.Join(e.mp3, rel))
	assert.NoError(t, err)
	return f
}

func (e *env) frames(t *testing.T, rel string) string {
	t.Helper()
	h, err := mp3.FrameHash(filepath.Join(e.mp3, rel))
	assert.NoError(t, err)
	return h
}

func (e *env) outputRows(t *testing.T) []dbq.Output {
	t.Helper()
	rows, err := e.openDB(t).Q.ListOutputs(context.Background(), "mp3")
	assert.NoError(t, err)
	return rows
}

func (e *env) outputAnalysis(t *testing.T) []dbq.OutputAnalysis {
	t.Helper()
	rows, err := e.openDB(t).Q.ListOutputAnalysis(context.Background(), "mp3")
	assert.NoError(t, err)
	return rows
}

func (e *env) mp3Staging(t *testing.T) []string {
	t.Helper()
	entries, err := os.ReadDir(filepath.Join(e.mp3, ".turnip", "staging"))
	if os.IsNotExist(err) {
		return nil
	}
	assert.NoError(t, err)
	var out []string
	for _, en := range entries {
		out = append(out, en.Name())
	}
	return out
}

const (
	mp3Dir   = "Artist/Album (2000)"
	mp3One   = "Artist/Album (2000)/01. Song 1.mp3"
	mp3Two   = "Artist/Album (2000)/02. Song 2.mp3"
	mp3Cover = "Artist/Album (2000)/cover.jpg"
)

// time0 is an mtime no test writes.
var time0 = time.Unix(1_000_000_000, 0)

// recomposer is a tag-only edit: track 1 gains a composer, which is in no
// path.
var recomposer = editStep{Replace: [][2]string{{`composer = ""`, `composer = "Someone"`}}}

func TestExportFirstAndNoop(t *testing.T) {
	e := exportEnv(t, albumOpts{cover: 64, sidecars: true, beets: true}, "")
	master := e.snapshot(t)

	out := e.export(t, exitOK, "--apply")
	assert.Contains(t, out, "encode    01. Song 1.mp3: new")
	assert.Contains(t, out, "measure   ReplayGain on 2 output(s)")
	assert.Contains(t, out, "cover     cover.jpg: new")
	assert.Equal(t, master, e.snapshot(t), "the master is never written")
	// No sidecars: the log and the lyrics file stay in the master.
	assert.Equal(t, []string{mp3One, mp3Two, mp3Cover}, keys(e.mp3Files(t)))
	assert.Equal(t, 0, len(e.mp3Staging(t)))

	// Tags come from desired state through the allowlist; gain is the
	// output's own.
	f := e.mp3Read(t, mp3One)
	master1 := e.readTags(t, "Artist/Album (2000)/01. Song 1.flac")
	for tag, v := range master1 {
		if !strings.HasPrefix(tag, "REPLAYGAIN_") {
			assert.Equal(t, v, f.Tags[tag], tag)
		}
	}
	an := e.outputAnalysis(t)
	assert.Equal(t, 2, len(an))
	assert.Contains(t, f.Tags["REPLAYGAIN_TRACK_GAIN"][0], " dB")
	assert.Equal(t, "mpeg", f.Audio.Format)

	// cover.jpg is a baseline JPEG at art_max and is the embedded image.
	cover, err := os.ReadFile(filepath.Join(e.mp3, mp3Cover))
	assert.NoError(t, err)
	info, err := art.Inspect(cover)
	assert.NoError(t, err)
	assert.Equal(t, art.Info{Format: art.JPEG, Width: 64, Height: 64}, info)
	assert.Equal(t, cover, f.Front)
	assert.Equal(t, 1, len(f.Images))

	for _, o := range e.outputRows(t) {
		assert.Equal(t, "applied", o.State, o.Path)
	}
	before := e.mp3Files(t)
	out = e.export(t, exitOK, "--apply")
	assert.Contains(t, out, "no changes")
	assert.Equal(t, before, e.mp3Files(t))
	_, status, _ := e.cmd(t, "status")
	assert.Contains(t, status, "profile mp3: up to date")
}

func TestExportModes(t *testing.T) {
	e := exportEnv(t, albumOpts{}, "")
	code, _, stderr := e.cmd(t, "export", "mp3")
	assert.Equal(t, exitUsage, code)
	assert.Contains(t, stderr, "not a terminal")
	code, _, _ = e.cmd(t, "export", "--dry-run", "--apply", "mp3")
	assert.Equal(t, exitUsage, code)
	code, _, stderr = e.cmd(t, "export", "--apply", "card")
	assert.Equal(t, exitUsage, code)
	assert.Contains(t, stderr, `no profile "card" in the config; configured: mp3`)
	code, _, _ = e.cmd(t, "export", "--apply")
	assert.Equal(t, exitUsage, code)

	// Preview and declining change nothing durable.
	out := e.export(t, exitOK, "--dry-run")
	assert.Contains(t, out, "encode    01. Song 1.mp3: new")
	assert.Equal(t, 0, len(e.mp3Files(t)))
	assert.Equal(t, 0, len(e.outputRows(t)))
	for _, input := range []string{"\n", "n\n", ""} {
		code, stdout, stderr := e.answer(t, input, "export", "mp3")
		assert.Equal(t, exitOK, code, "stdout: %s\nstderr: %s", stdout, stderr)
		assert.Contains(t, stderr, "Export 1 album(s)? [y]es / [n]o (default)")
		assert.Contains(t, stdout, "nothing applied")
	}
	assert.Equal(t, 0, len(e.mp3Files(t)))
	assert.Equal(t, 0, len(e.outputAnalysis(t)))
	_, status, _ := e.cmd(t, "status")
	assert.Contains(t, status, "profile mp3: 2 output(s) out of date in 1 album(s), 0 pending; run: turnip export mp3")

	code, stdout, stderr := e.answer(t, "y\n", "export", "mp3")
	assert.Equal(t, exitOK, code, "stdout: %s\nstderr: %s", stdout, stderr)
	assert.Equal(t, 2, len(e.mp3Files(t)))
}

func TestExportGates(t *testing.T) {
	e := exportEnv(t, albumOpts{}, "")
	// The profile root needs its marker.
	assert.NoError(t, os.RemoveAll(filepath.Join(e.mp3, ".turnip")))
	code, _, stderr := e.cmd(t, "export", "--apply", "mp3")
	assert.Equal(t, exitUsage, code)
	assert.Contains(t, stderr, "no marker")
	_, status, _ := e.cmd(t, "status")
	assert.Contains(t, status, "profile mp3")

	// Roots must be disjoint.
	e.mp3 = filepath.Join(e.master, "mp3")
	assert.NoError(t, os.MkdirAll(e.mp3, 0o755))
	e.writeConfig(t, "")
	code, _, stderr = e.cmd(t, "export", "--apply", "mp3")
	assert.Equal(t, exitUsage, code)
	assert.Contains(t, stderr, "overlaps")

	// The config gate applies; a profile-only change does not trip it.
	e2 := exportEnv(t, albumOpts{}, "")
	e2.writeConfig(t, renameConfig)
	code, _, stderr = e2.cmd(t, "export", "--apply", "mp3")
	assert.Equal(t, exitUsage, code)
	assert.Contains(t, stderr, "run: turnip reconcile")
}

func TestExportRetagWithoutEncode(t *testing.T) {
	e := exported(t, albumOpts{cover: 64}, "")
	frames := e.frames(t, mp3One)
	analysis := e.outputAnalysis(t)

	e.editor(t, recomposer)
	code, stdout, stderr := e.answer(t, "a\n", "edit", allAlbums)
	assert.Equal(t, exitOK, code, "stdout: %s\nstderr: %s", stdout, stderr)
	_, status, _ := e.cmd(t, "status")
	assert.Contains(t, status, "profile mp3: 1 output(s) out of date in 1 album(s)")

	out := e.export(t, exitOK, "--apply")
	assert.Contains(t, out, "retag     01. Song 1.mp3: +COMPOSER")
	assert.NotContains(t, out, "encode")
	assert.NotContains(t, out, "measure")
	assert.Equal(t, []string{"Someone"}, e.mp3Read(t, mp3One).Tags["COMPOSER"])
	assert.Equal(t, frames, e.frames(t, mp3One), "a retag keeps the MPEG frames")
	assert.Equal(t, analysis, e.outputAnalysis(t), "a retag keeps the output gain")
	assert.Contains(t, e.export(t, exitOK, "--apply"), "no changes")
}

func TestExportRenameOnly(t *testing.T) {
	e := exported(t, albumOpts{cover: 64}, "")
	before := e.mp3Files(t)
	analysis := e.outputAnalysis(t)
	e.writeConfig(t, renameConfig)
	code, stdout, stderr := e.cmd(t, "reconcile", "--apply")
	assert.Equal(t, exitOK, code, "stdout: %s\nstderr: %s", stdout, stderr)

	out := e.export(t, exitOK, "--apply")
	assert.Contains(t, out, "move      Artist/Album (2000)/01. Song 1.mp3\n            -> Artist/Album [2000]/01 - Song 1.mp3")
	assert.Contains(t, out, "cover     Artist/Album (2000)/cover.jpg -> Artist/Album [2000]/cover.jpg")
	assert.NotContains(t, out, "encode")
	assert.NotContains(t, out, "retag")
	after := e.mp3Files(t)
	assert.Equal(t, []string{"Artist/Album [2000]/01 - Song 1.mp3", "Artist/Album [2000]/02 - Song 2.mp3", "Artist/Album [2000]/cover.jpg"}, keys(after))
	assert.Equal(t, before[mp3One], after["Artist/Album [2000]/01 - Song 1.mp3"])
	assert.Equal(t, analysis, e.outputAnalysis(t), "a move keeps the output gain")
	_, err := os.Stat(filepath.Join(e.mp3, mp3Dir))
	assert.True(t, os.IsNotExist(err), "the emptied directory is removed")
	_, err = os.Stat(filepath.Join(e.mp3, "Artist"))
	assert.NoError(t, err)
	assert.Contains(t, e.export(t, exitOK, "--apply"), "no changes")
}

func TestExportReencode(t *testing.T) {
	e := exported(t, albumOpts{}, "")
	analysis := e.outputAnalysis(t)
	before := e.mp3Files(t)

	// A profile-only change leaves master writers alone and makes the
	// outputs out of date.
	e.profileExtra = "encoder_args = [\"-V2\"]\n"
	e.writeConfig(t, "")
	code, stdout, _ := e.cmd(t, "reconcile", "--dry-run")
	assert.Equal(t, exitOK, code)
	assert.Contains(t, stdout, "no changes")
	_, status, _ := e.cmd(t, "status")
	assert.Contains(t, status, "config gate: clear")
	assert.Contains(t, status, "profile mp3: 2 output(s) out of date")

	out := e.export(t, exitOK, "--apply")
	assert.Contains(t, out, "encode    01. Song 1.mp3: lame arguments changed")
	assert.Contains(t, out, "measure   ReplayGain")
	after := e.mp3Files(t)
	assert.NotEqual(t, before[mp3One], after[mp3One])
	assert.NotEqual(t, analysis[0].MeasuredAt, e.outputAnalysis(t)[0].MeasuredAt, "an encode measures again")

	// A new encoder version re-encodes too.
	t.Setenv("PATH", wrapHelpers(t, map[string]string{"lame": `if [ "$1" = --version ]; then echo "LAME 64bits version 9.9"; exit 0; fi`}))
	out = e.export(t, exitOK, "--apply")
	assert.Contains(t, out, "encode    01. Song 1.mp3: lame 4.0 -> 9.9")
}

// helperNames are the helpers wrapHelpers controls.
var helperNames = []string{"flac", "lame", "rsgain", "metaflac"}

// wrapHelpers returns a PATH where flac, lame, rsgain, and metaflac are
// scripts running prefix[name] before the real helper (prefix may exit;
// "$REAL" is the real helper), and a helper mapped to "" is missing. The
// rest of PATH is kept, minus directories holding a real helper.
func wrapHelpers(t *testing.T, prefix map[string]string) string {
	t.Helper()
	bin := t.TempDir()
	for _, name := range helperNames {
		pre, ok := prefix[name]
		if ok && pre == "" {
			continue
		}
		real, err := exec.LookPath(name)
		assert.NoError(t, err)
		script := "#!/bin/sh\nREAL=" + real + "\n" + pre + "\nexec \"$REAL\" \"$@\"\n"
		assert.NoError(t, os.WriteFile(filepath.Join(bin, name), []byte(script), 0o755))
	}
	dirs := []string{bin}
	for _, dir := range filepath.SplitList(os.Getenv("PATH")) {
		if !slices.ContainsFunc(helperNames, func(name string) bool {
			_, err := os.Stat(filepath.Join(dir, name))
			return err == nil
		}) {
			dirs = append(dirs, dir)
		}
	}
	return strings.Join(dirs, string(filepath.ListSeparator))
}

func TestExportOutputChanges(t *testing.T) {
	e := exported(t, albumOpts{tracks: 3, cover: 64}, "")
	three := "Artist/Album (2000)/03. Song 3.mp3"
	frames := e.frames(t, mp3Two)
	assert.NoError(t, os.Remove(filepath.Join(e.mp3, mp3One)))
	// A tag edit keeps the frames, so a retag replaces it; garbage needs
	// an encode.
	want := e.mp3Read(t, mp3Two)
	assert.NoError(t, tags.WriteOutput(filepath.Join(e.mp3, mp3Two), map[string][]string{"TITLE": {"Hand edit"}}, nil))
	assert.NoError(t, os.WriteFile(filepath.Join(e.mp3, three), []byte("not an mp3"), 0o644))
	assert.NoError(t, os.Remove(filepath.Join(e.mp3, mp3Cover)))

	out := e.export(t, exitOK, "--apply")
	assert.Contains(t, out, "encode    01. Song 1.mp3: missing; recreating")
	assert.Contains(t, out, "retag     02. Song 2.mp3: modified outside Turnip; replacing")
	assert.Contains(t, out, "encode    03. Song 3.mp3: modified outside Turnip; replacing")
	assert.Contains(t, out, "cover     cover.jpg: missing; recreating")
	got := e.mp3Read(t, mp3Two)
	assert.Equal(t, want.Tags, got.Tags)
	assert.Equal(t, want.Front, got.Front)
	assert.Equal(t, frames, e.frames(t, mp3Two))
	assert.Equal(t, 4, len(e.mp3Files(t)))
	assert.Contains(t, e.export(t, exitOK, "--apply"), "no changes")
}

func TestExportMissingMaster(t *testing.T) {
	e := exportEnv(t, albumOpts{}, "")
	e.album(t, "Other/Record (2001)", albumOpts{artist: "Other", title: "Record", date: "2001", tone: 900})
	code, stdout, stderr := e.answer(t, "i\n", "import", e.master)
	assert.Equal(t, exitOK, code, "stdout: %s\nstderr: %s", stdout, stderr)
	assert.NoError(t, os.Remove(filepath.Join(e.master, "Artist/Album (2000)/02. Song 2.flac")))

	out := e.export(t, exitFailure, "--apply")
	assert.Contains(t, out, "blocked   missing master file: Artist/Album (2000)/02. Song 2.flac")
	assert.Contains(t, out, "1 applied, 1 skipped")
	assert.Equal(t, []string{"Other/Record (2001)/01. Song 1.mp3", "Other/Record (2001)/02. Song 2.mp3"}, keys(e.mp3Files(t)))
}

func TestExportFormatGate(t *testing.T) {
	// A Zircon-style album, one 24-bit track among 16-bit ones, is
	// supported; a 96 kHz track skips its whole album.
	e := exportEnv(t, albumOpts{tracks: 3, format: func(i int) (int, int) {
		if i == 2 {
			return 44100, 24
		}
		return 44100, 16
	}}, "")
	e.album(t, "Hi/Res (2001)", albumOpts{artist: "Hi", title: "Res", date: "2001", tone: 900, format: func(i int) (int, int) {
		if i == 2 {
			return 96000, 24
		}
		return 48000, 24
	}})
	code, stdout, stderr := e.answer(t, "i\n", "import", e.master)
	assert.Equal(t, exitOK, code, "stdout: %s\nstderr: %s", stdout, stderr)
	_, status, _ := e.cmd(t, "status")
	assert.Contains(t, status, "profile mp3: 1 album(s) skipped by the format gate")

	for range 2 {
		out := e.export(t, exitFailure, "--apply")
		assert.Contains(t, out, "skipped   02. Song 2.flac: unsupported audio format 96 kHz, 24-bit, 2 channel(s)")
	}
	files := keys(e.mp3Files(t))
	assert.Equal(t, 3, len(files))
	assert.False(t, slices.ContainsFunc(files, func(f string) bool { return strings.HasPrefix(f, "Hi/") }))
	f := e.mp3Read(t, "Artist/Album (2000)/02. Song 2.mp3")
	assert.Equal(t, 44100, f.Audio.SampleRate)
}

func TestExportFailureKeepsOutput(t *testing.T) {
	e := exported(t, albumOpts{}, "")
	before := e.mp3Files(t)
	rows := e.outputRows(t)
	e.profileExtra = "encoder_args = [\"-V2\"]\n"
	e.writeConfig(t, "")

	// An encoder whose output is truncated fails verification.
	t.Setenv("PATH", wrapHelpers(t, map[string]string{"lame": `case "$*" in *--decode*) ;; *--version*) ;; *) for last; do :; done; ` +
		`"$REAL" "$@" || exit $?; head -c 3000 "$last" > "$last.t"; mv "$last.t" "$last"; exit 0;; esac`}))
	code, stdout, stderr := e.cmd(t, "export", "--apply", "mp3")
	assert.Equal(t, exitFailure, code, "stdout: %s\nstderr: %s", stdout, stderr)
	assert.Contains(t, stderr, "sample frames")
	assert.Equal(t, before, e.mp3Files(t), "the previous output stays")
	assert.Equal(t, rows, e.outputRows(t))
	assert.Equal(t, 0, len(e.mp3Staging(t)))

	// A failing decode.
	t.Setenv("PATH", wrapHelpers(t, map[string]string{"flac": `case "$*" in *--decode*) echo broken >&2; exit 1;; esac`}))
	code, _, stderr = e.cmd(t, "export", "--apply", "mp3")
	assert.Equal(t, exitFailure, code)
	assert.Contains(t, stderr, "broken")
	assert.Equal(t, before, e.mp3Files(t))
}

func TestExportMissingHelpers(t *testing.T) {
	e := exported(t, albumOpts{}, "")
	// Retags need no encoder.
	t.Setenv("PATH", wrapHelpers(t, map[string]string{"lame": ""}))
	e.editor(t, recomposer)
	code, stdout, stderr := e.answer(t, "a\n", "edit", allAlbums)
	assert.Equal(t, exitOK, code, "stdout: %s\nstderr: %s", stdout, stderr)
	out := e.export(t, exitOK, "--apply")
	assert.Contains(t, out, "retag")

	// An encode does, and only its album is skipped.
	assert.NoError(t, os.Remove(filepath.Join(e.mp3, mp3One)))
	out = e.export(t, exitFailure, "--apply")
	assert.Contains(t, out, "blocked   lame is not on PATH; see turnip doctor")
}

func TestExportReplayGain(t *testing.T) {
	e := exported(t, albumOpts{}, "")
	analysis := e.outputAnalysis(t)
	gain := e.mp3Read(t, mp3One).Tags["REPLAYGAIN_TRACK_GAIN"]
	assert.NotEqual(t, 0, len(gain))

	// Disabling removes the gain tags and keeps the measurements.
	e.writeConfig(t, "[analysis]\nreplaygain = false\n")
	code, stdout, stderr := e.cmd(t, "reconcile", "--apply")
	assert.Equal(t, exitOK, code, "stdout: %s\nstderr: %s", stdout, stderr)
	out := e.export(t, exitOK, "--apply")
	assert.Contains(t, out, "-REPLAYGAIN_TRACK_GAIN")
	assert.NotContains(t, out, "encode")
	assert.Equal(t, 0, len(e.mp3Read(t, mp3One).Tags["REPLAYGAIN_TRACK_GAIN"]))
	assert.Equal(t, analysis, e.outputAnalysis(t))

	// Re-enabling rewrites them without measuring.
	e.writeConfig(t, "")
	code, stdout, stderr = e.cmd(t, "reconcile", "--apply")
	assert.Equal(t, exitOK, code, "stdout: %s\nstderr: %s", stdout, stderr)
	out = e.export(t, exitOK, "--apply")
	assert.Contains(t, out, "+REPLAYGAIN_TRACK_GAIN")
	assert.NotContains(t, out, "measure")
	assert.Equal(t, gain, e.mp3Read(t, mp3One).Tags["REPLAYGAIN_TRACK_GAIN"])
	assert.Equal(t, analysis, e.outputAnalysis(t))

	// Stale measurements are measured again.
	d := e.openDB(t)
	_, err := d.ExecContext(context.Background(), "UPDATE output_analysis SET settings_key = 'old'")
	assert.NoError(t, err)
	out = e.export(t, exitOK, "--apply")
	assert.Contains(t, out, "measure   ReplayGain on 2 output(s)")
	assert.NotContains(t, out, "encode")
}

func TestExportArt(t *testing.T) {
	e := exported(t, albumOpts{cover: 64}, "art_max = 32\n")
	cover, err := os.ReadFile(filepath.Join(e.mp3, mp3Cover))
	assert.NoError(t, err)
	info, err := art.Inspect(cover)
	assert.NoError(t, err)
	assert.Equal(t, 32, info.Width)
	assert.Equal(t, cover, e.mp3Read(t, mp3One).Front)
	frames := e.frames(t, mp3One)

	// An art setting change rewrites the cover and retags, never encodes.
	e.profileExtra = "art_max = 48\n"
	e.writeConfig(t, "")
	out := e.export(t, exitOK, "--apply")
	assert.Contains(t, out, "cover     cover.jpg: master cover or art settings changed")
	assert.Contains(t, out, "retag     01. Song 1.mp3: ~(front cover)")
	assert.NotContains(t, out, "encode")
	cover, err = os.ReadFile(filepath.Join(e.mp3, mp3Cover))
	assert.NoError(t, err)
	info, err = art.Inspect(cover)
	assert.NoError(t, err)
	assert.Equal(t, 48, info.Width)
	assert.Equal(t, cover, e.mp3Read(t, mp3One).Front)
	assert.Equal(t, frames, e.frames(t, mp3One))

	// A master cover changed outside Turnip waits for reconcile.
	e.writeJPEG(t, filepath.Join(e.master, "Artist/Album (2000)/cover.jpg"), 80)
	e.profileExtra = "art_max = 40\n"
	e.writeConfig(t, "")
	out = e.export(t, exitFailure, "--apply")
	assert.Contains(t, out, "changed outside Turnip; run: turnip reconcile")

	// An album without art gets neither cover.jpg nor embedded art.
	plain := exported(t, albumOpts{}, "")
	assert.Equal(t, []string{mp3One, mp3Two}, keys(plain.mp3Files(t)))
	assert.Equal(t, 0, len(plain.mp3Read(t, mp3One).Images))
}

func TestExportPrune(t *testing.T) {
	e := exportEnv(t, albumOpts{cover: 64}, "")
	e.album(t, "Other/Record (2001)", albumOpts{artist: "Other", title: "Record", date: "2001", tone: 900})
	code, stdout, stderr := e.answer(t, "i\n", "import", e.master)
	assert.Equal(t, exitOK, code, "stdout: %s\nstderr: %s", stdout, stderr)
	e.export(t, exitOK, "--apply")
	fixture := filepath.Join(e.mp3, "Artist", "notes.txt")
	assert.NoError(t, os.WriteFile(fixture, []byte("mine"), 0o644))

	code, stdout, stderr = e.cmd(t, "forget", "--apply", `album == "Album"`)
	assert.Equal(t, exitOK, code, "stdout: %s\nstderr: %s", stdout, stderr)
	rows := e.outputRows(t)
	assert.Equal(t, 5, len(rows), "forget keeps output ownership")
	_, status, _ := e.cmd(t, "status")
	assert.Contains(t, status, "profile mp3: 3 output(s) of forgotten albums to prune")

	// Unattended prunes need --prune.
	out := e.export(t, exitFailure, "--apply")
	assert.Contains(t, out, "prune     "+mp3One)
	assert.Contains(t, out, "skipped 3 prune(s): deleting needs --prune with --apply")
	assert.Contains(t, out, "unowned   Artist/notes.txt")
	assert.Equal(t, 6, len(e.mp3Files(t)))

	// The interactive approval covers shown prunes.
	code, stdout, stderr = e.answer(t, "y\n", "export", "mp3")
	assert.Equal(t, exitOK, code, "stdout: %s\nstderr: %s", stdout, stderr)
	assert.Contains(t, stderr, "Export 0 album(s) and prune 3 file(s)?")
	assert.Equal(t, []string{"Artist/notes.txt", "Other/Record (2001)/01. Song 1.mp3", "Other/Record (2001)/02. Song 2.mp3"}, keys(e.mp3Files(t)))
	_, err := os.Stat(filepath.Join(e.mp3, mp3Dir))
	assert.True(t, os.IsNotExist(err), "the emptied album directory is removed")
	assert.Equal(t, 2, len(e.outputRows(t)))
	_, err = os.Stat(fixture)
	assert.NoError(t, err, "unowned files are never deleted")
	assert.Contains(t, e.export(t, exitOK, "--apply", "--prune"), "no changes")
}

func TestExportForgetAndReimport(t *testing.T) {
	e := exported(t, albumOpts{cover: 64}, "")
	before := e.mp3Files(t)
	code, stdout, stderr := e.cmd(t, "forget", "--apply", allAlbums)
	assert.Equal(t, exitOK, code, "stdout: %s\nstderr: %s", stdout, stderr)
	code, stdout, stderr = e.answer(t, "i\n", "import", e.master)
	assert.Equal(t, exitOK, code, "stdout: %s\nstderr: %s", stdout, stderr)

	// The new local items claim the forgotten outputs' paths: nothing is
	// pruned or encoded again, even with --prune.
	_, status, _ := e.cmd(t, "status")
	assert.NotContains(t, status, "to prune")
	out := e.export(t, exitOK, "--apply", "--prune")
	assert.Contains(t, out, "claim     3 output(s) of a forgotten album at this album's paths")
	assert.NotContains(t, out, "prune ")
	assert.NotContains(t, out, "encode")
	assert.Equal(t, before, e.mp3Files(t))
	for _, o := range e.outputRows(t) {
		assert.True(t, o.TrackID.Valid || o.AlbumID.Valid, o.Path)
	}
	assert.Contains(t, e.export(t, exitOK, "--apply"), "no changes")
}

func TestExportForgottenInDestination(t *testing.T) {
	e := exported(t, albumOpts{}, "")
	code, stdout, stderr := e.cmd(t, "forget", "--apply", allAlbums)
	assert.Equal(t, exitOK, code, "stdout: %s\nstderr: %s", stdout, stderr)
	// Re-imported with new titles, the album claims none of the forgotten
	// outputs, which still fill its destination directory.
	for i, rel := range []string{"Artist/Album (2000)/01. Song 1.flac", "Artist/Album (2000)/02. Song 2.flac"} {
		e.metaflac(t, rel, "--remove-tag=TITLE", fmt.Sprintf("--set-tag=TITLE=Renamed %d", i+1))
	}
	code, stdout, stderr = e.answer(t, "i\n", "import", e.master)
	assert.Equal(t, exitOK, code, "stdout: %s\nstderr: %s", stdout, stderr)
	code, stdout, stderr = e.cmd(t, "reconcile", "--apply")
	assert.Equal(t, exitOK, code, "stdout: %s\nstderr: %s", stdout, stderr)

	// Without consent to prune, they block the album.
	out := e.export(t, exitFailure, "--apply")
	assert.Contains(t, out, "destination directory holds other files: "+mp3One)
	assert.Equal(t, []string{mp3One, mp3Two}, keys(e.mp3Files(t)))
	// With it, the prunes run first.
	out = e.export(t, exitOK, "--apply", "--prune")
	assert.Contains(t, out, "prune     "+mp3One)
	assert.Contains(t, out, "encode    01. Renamed 1.mp3: new")
	assert.Equal(t, []string{"Artist/Album (2000)/01. Renamed 1.mp3", "Artist/Album (2000)/02. Renamed 2.mp3"}, keys(e.mp3Files(t)))
}

func TestExportClaimConflict(t *testing.T) {
	e := exportEnv(t, albumOpts{}, "")
	e.album(t, "Other/Record (2001)", albumOpts{artist: "Other", title: "Record", date: "2001", tone: 900})
	code, stdout, stderr := e.answer(t, "i\n", "import", e.master)
	assert.Equal(t, exitOK, code, "stdout: %s\nstderr: %s", stdout, stderr)
	e.export(t, exitOK, "--apply")
	code, stdout, stderr = e.cmd(t, "forget", "--apply", `album == "Album"`)
	assert.Equal(t, exitOK, code, "stdout: %s\nstderr: %s", stdout, stderr)
	assert.NoError(t, os.RemoveAll(filepath.Join(e.master, "Artist")))

	// The other album, already exported, is edited to the forgotten
	// album's paths: the forgotten outputs are claimed, so not pruned, and
	// the album is blocked rather than taking them over.
	e.editor(t, editStep{Replace: [][2]string{
		{`albumartist = "Other"`, `albumartist = "Artist"`}, {`album = "Record"`, `album = "Album"`}, {`date = "2001"`, `date = "2000"`},
	}})
	code, stdout, stderr = e.answer(t, "a\n", "edit", allAlbums)
	assert.Equal(t, exitOK, code, "stdout: %s\nstderr: %s", stdout, stderr)
	out := e.export(t, exitFailure, "--apply", "--prune")
	assert.Contains(t, out, "holds an output of a forgotten album")
	assert.NotContains(t, out, "prune     "+mp3One)
	assert.Equal(t, 4, len(e.mp3Files(t)))
}

func TestExportDestinationSafety(t *testing.T) {
	e := exportEnv(t, albumOpts{}, "")
	// An unrelated file at a destination blocks the album.
	assert.NoError(t, os.MkdirAll(filepath.Join(e.mp3, mp3Dir), 0o755))
	assert.NoError(t, os.WriteFile(filepath.Join(e.mp3, mp3One), []byte("someone else's"), 0o644))
	out := e.export(t, exitFailure, "--apply")
	assert.Contains(t, out, "destination exists and is not this album's output: "+mp3One)
	assert.NoError(t, os.RemoveAll(filepath.Join(e.mp3, "Artist")))

	// A symlink in a destination path blocks it.
	elsewhere := t.TempDir()
	assert.NoError(t, os.Symlink(elsewhere, filepath.Join(e.mp3, "Artist")))
	out = e.export(t, exitFailure, "--apply")
	assert.Contains(t, out, "symlink")
	entries, _ := os.ReadDir(elsewhere)
	assert.Equal(t, 0, len(entries))
	assert.NoError(t, os.Remove(filepath.Join(e.mp3, "Artist")))

	// A symlinked staging directory is refused, not followed.
	assert.NoError(t, os.Symlink(elsewhere, filepath.Join(e.mp3, ".turnip", "staging")))
	code, _, stderr := e.cmd(t, "export", "--apply", "mp3")
	assert.Equal(t, exitFailure, code)
	assert.Contains(t, stderr, "symlink")
	assert.NoError(t, os.Remove(filepath.Join(e.mp3, ".turnip", "staging")))

	// A file that appears at a destination after the proposal is never
	// replaced.
	setHook(t, "output-encoded", func() {
		assert.NoError(t, os.MkdirAll(filepath.Join(e.mp3, mp3Dir), 0o755))
		assert.NoError(t, os.WriteFile(filepath.Join(e.mp3, mp3One), []byte("raced"), 0o644))
	})
	code, _, stderr = e.cmd(t, "export", "--apply", "mp3")
	assert.Equal(t, exitFailure, code)
	assert.Contains(t, stderr, "destination")
	data, err := os.ReadFile(filepath.Join(e.mp3, mp3One))
	assert.NoError(t, err)
	assert.Equal(t, "raced", string(data))
	assert.Equal(t, 0, len(e.mp3Staging(t)))
}

func TestExportScan(t *testing.T) {
	e := exported(t, albumOpts{tracks: 3}, "")
	assert.NoError(t, os.WriteFile(filepath.Join(e.mp3, "stray.mp3"), []byte("x"), 0o644))
	assert.NoError(t, os.Remove(filepath.Join(e.mp3, mp3One)))
	assert.NoError(t, os.WriteFile(filepath.Join(e.mp3, mp3Two), []byte("changed"), 0o644))
	// A changed stat over unchanged content is refreshed, not reported.
	three := filepath.Join(e.mp3, "Artist/Album (2000)/03. Song 3.mp3")
	assert.NoError(t, os.Chtimes(three, time0, time0))

	code, stdout, stderr := e.cmd(t, "doctor", "--scan")
	assert.Equal(t, exitOK, code, "stdout: %s\nstderr: %s", stdout, stderr)
	assert.Contains(t, stdout, "uncatalogued: mp3: stray.mp3 (not owned by Turnip)")
	assert.Contains(t, stdout, "missing: mp3: "+mp3One)
	assert.Contains(t, stdout, "changed: mp3: "+mp3Two+" (content)")
	assert.NotContains(t, stdout, "03. Song 3")
	_, status, _ := e.cmd(t, "status")
	assert.Contains(t, status, "1 file(s) in profile roots that Turnip does not own")
	assert.Contains(t, status, "2 owned output(s) missing or changed; run: turnip export PROFILE")
	assert.Contains(t, status, "missing: mp3: "+mp3One)

	// A scan of the profile alone replaces only its findings; an
	// incomplete one records nothing as missing.
	// Root reads anything, so CI containers running as root skip this part.
	if os.Geteuid() != 0 {
		locked := filepath.Join(e.mp3, "Locked")
		assert.NoError(t, os.Mkdir(locked, 0o000))
		t.Cleanup(func() { _ = os.Chmod(locked, 0o755) })
		code, stdout, _ = e.cmd(t, "doctor", "--scan", e.mp3)
		assert.Equal(t, exitFailure, code)
		assert.Contains(t, stdout, "incomplete")
		assert.NotContains(t, stdout, "missing: mp3")
		_, status, _ = e.cmd(t, "status")
		assert.NotContains(t, status, "missing: mp3")
	}

	out := e.export(t, exitOK, "--apply")
	assert.Contains(t, out, "missing; recreating")
}

// exportRecovers checks that a rerun after a hard kill records completed
// work and finishes the rest without blockers, unowned leftovers, or
// staging leftovers, and that the run after it has nothing to do.
func (e *env) exportRecovers(t *testing.T, want []string) string {
	t.Helper()
	out := e.export(t, exitOK, "--apply", "--prune")
	assert.NotContains(t, out, "blocked")
	assert.NotContains(t, out, "unowned")
	assert.Equal(t, 0, len(e.mp3Staging(t)))
	assert.Contains(t, e.export(t, exitOK, "--apply", "--prune"), "no changes")
	_, status, _ := e.cmd(t, "status")
	assert.Contains(t, status, "profile mp3: up to date")
	owned := map[string]bool{}
	for _, o := range e.outputRows(t) {
		assert.Equal(t, "applied", o.State, o.Path)
		owned[o.Path] = true
	}
	files := keys(e.mp3Files(t))
	for _, f := range files {
		assert.True(t, owned[f], "unowned leftover %s", f)
	}
	if want != nil {
		assert.Equal(t, want, files)
	}
	return out
}

func TestHardKillExport(t *testing.T) {
	first := []string{mp3One, mp3Two, mp3Cover}
	renamed := []string{"Artist/Album [2000]/01 - Song 1.mp3", "Artist/Album [2000]/02 - Song 2.mp3", "Artist/Album [2000]/cover.jpg"}
	tests := []struct {
		name  string
		setup func(t *testing.T, e *env)
		point string
		want  []string
		// rerun is in the recovering run's proposal.
		rerun string
	}{
		{name: "first export, after an encode", point: "output-encoded", want: first},
		{name: "first export, after measuring", point: "output-measured", want: first},
		{name: "first export, between publish and record", point: "output-published", want: first, rerun: "record    01. Song 1.mp3: already written"},
		{name: "first export, second track", point: "output-published:2", want: first, rerun: "record    02. Song 2.mp3: already written"},
		{name: "first export, cover", point: "output-published:3", want: first},
		{
			name: "retag", point: "output-published", want: first, rerun: "no changes",
			setup: func(t *testing.T, e *env) {
				e.export(t, exitOK, "--apply")
				e.editor(t, recomposer)
				code, stdout, stderr := e.answer(t, "a\n", "edit", allAlbums)
				assert.Equal(t, exitOK, code, "stdout: %s\nstderr: %s", stdout, stderr)
			},
		},
		{
			name: "re-encode in place", point: "output-published", want: first, rerun: "record    01. Song 1.mp3: already written",
			setup: func(t *testing.T, e *env) {
				e.export(t, exitOK, "--apply")
				e.profileExtra = "encoder_args = [\"-V2\"]\n"
				e.writeConfig(t, "")
			},
		},
		{name: "rename only", point: "output-moved", want: renamed, setup: renameSetup, rerun: "record    01 - Song 1.mp3: already written"},
		{name: "rename only, cover", point: "output-moved:3", want: renamed, setup: renameSetup},
		{
			name: "prune", point: "output-pruned", want: []string{},
			setup: func(t *testing.T, e *env) {
				e.export(t, exitOK, "--apply")
				code, stdout, stderr := e.cmd(t, "forget", "--apply", allAlbums)
				assert.Equal(t, exitOK, code, "stdout: %s\nstderr: %s", stdout, stderr)
			},
		},
		{
			name: "second prune", point: "output-pruned:2", want: []string{},
			setup: func(t *testing.T, e *env) {
				e.export(t, exitOK, "--apply")
				code, stdout, stderr := e.cmd(t, "forget", "--apply", allAlbums)
				assert.Equal(t, exitOK, code, "stdout: %s\nstderr: %s", stdout, stderr)
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			e := exportEnv(t, albumOpts{cover: 64}, "")
			if tt.setup != nil {
				tt.setup(t, e)
			}
			master := e.snapshot(t)
			e.crashAt(t, tt.point, "", "export", "--apply", "--prune", "mp3")
			out := e.exportRecovers(t, tt.want)
			assert.Contains(t, out, tt.rerun)
			assert.Equal(t, master, e.snapshot(t), "export never writes the master")
		})
	}
}

func renameSetup(t *testing.T, e *env) {
	t.Helper()
	e.export(t, exitOK, "--apply")
	e.writeConfig(t, renameConfig)
	code, stdout, stderr := e.cmd(t, "reconcile", "--apply")
	assert.Equal(t, exitOK, code, "stdout: %s\nstderr: %s", stdout, stderr)
}

func TestInterruptExport(t *testing.T) {
	e := exportEnv(t, albumOpts{cover: 64}, "")
	ctx, cancel := context.WithCancel(context.Background())
	setCancelHook(t, "output-encoded", cancel)
	code, stdout, stderr := runCtx(t, ctx, "--config", e.config, "export", "--apply", "mp3")
	assert.Equal(t, exitFailure, code, "stdout: %s\nstderr: %s", stdout, stderr)
	assert.Contains(t, stderr, "interrupted; the rest is out of date. Run turnip export mp3 to finish")
	assert.Equal(t, 0, len(e.mp3Staging(t)), "staging is discarded")
	assert.Equal(t, 0, len(e.mp3Files(t)))
	crash.SetHook(nil)

	// Interrupted after the first publish, completed work stays recorded.
	ctx, cancel = context.WithCancel(context.Background())
	setCancelHook(t, "output-published", cancel)
	code, _, stderr = runCtx(t, ctx, "--config", e.config, "export", "--apply", "mp3")
	assert.Equal(t, exitFailure, code)
	assert.Contains(t, stderr, "interrupted")
	assert.Equal(t, 1, len(e.mp3Files(t)))
	crash.SetHook(nil)
	_, status, _ := e.cmd(t, "status")
	assert.Contains(t, status, "out of date in 1 album(s), 0 pending; run: turnip export mp3")
	e.exportRecovers(t, []string{mp3One, mp3Two, mp3Cover})
}

func TestExportFoldedCollision(t *testing.T) {
	e := exportEnv(t, albumOpts{}, "")
	assert.NoError(t, os.MkdirAll(filepath.Join(e.mp3, "ARTIST"), 0o755))
	assert.NoError(t, os.WriteFile(filepath.Join(e.mp3, "ARTIST", "x.mp3"), []byte("x"), 0o644))
	out := e.export(t, exitFailure, "--apply")
	assert.True(t, strings.Contains(out, "collides with existing ARTIST") || strings.Contains(out, "destination directory holds other files"), out)
	assert.Equal(t, []string{"ARTIST/x.mp3"}, keys(e.mp3Files(t)))
}

func TestExportSourceChanged(t *testing.T) {
	e := exported(t, albumOpts{}, "")
	before := e.mp3Files(t)
	code, stdout, stderr := e.cmd(t, "forget", "--apply", allAlbums)
	assert.Equal(t, exitOK, code, "stdout: %s\nstderr: %s", stdout, stderr)
	// The same path now holds different audio, as a replaced rip would.
	assert.NoError(t, os.RemoveAll(filepath.Join(e.master, "Artist")))
	e.album(t, "Artist/Album (2000)", albumOpts{tone: 1700})
	code, stdout, stderr = e.answer(t, "i\n", "import", e.master)
	assert.Equal(t, exitOK, code, "stdout: %s\nstderr: %s", stdout, stderr)

	out := e.export(t, exitOK, "--apply")
	assert.Contains(t, out, "claim     2 output(s)")
	assert.Contains(t, out, "encode    01. Song 1.mp3: master audio changed")
	after := e.mp3Files(t)
	assert.Equal(t, keys(before), keys(after))
	assert.NotEqual(t, before[mp3One], after[mp3One])
}

func TestExportModifiedWithStaleKey(t *testing.T) {
	// A hand-edited output keeps its old frames, but the encoder arguments
	// changed since, so it is encoded again rather than retagged.
	e := exported(t, albumOpts{}, "")
	assert.NoError(t, tags.WriteOutput(filepath.Join(e.mp3, mp3Two), map[string][]string{"TITLE": {"Hand edit"}}, nil))
	e.profileExtra = "encoder_args = [\"-V2\"]\n"
	e.writeConfig(t, "")
	out := e.export(t, exitOK, "--apply")
	assert.Contains(t, out, "encode    02. Song 2.mp3: modified outside Turnip; replacing")
	assert.NotContains(t, out, "retag     02.")
}

func TestExportMasterCoverDrift(t *testing.T) {
	// Outputs otherwise current still notice a changed or missing master
	// cover.
	e := exported(t, albumOpts{cover: 64}, "")
	cover := filepath.Join(e.master, "Artist/Album (2000)/cover.jpg")
	e.writeJPEG(t, cover, 80)
	out := e.export(t, exitFailure, "--apply")
	assert.Contains(t, out, "master cover Artist/Album (2000)/cover.jpg changed outside Turnip; run: turnip reconcile")
	assert.NoError(t, os.Remove(cover))
	out = e.export(t, exitFailure, "--apply")
	assert.Contains(t, out, "missing master cover")
}

func TestStatusRunsNoHelper(t *testing.T) {
	e := exported(t, albumOpts{}, "")
	marker := filepath.Join(t.TempDir(), "ran")
	t.Setenv("PATH", wrapHelpers(t, map[string]string{
		"flac": "touch " + marker, "lame": "touch " + marker, "rsgain": "touch " + marker,
	}))
	code, status, _ := e.cmd(t, "status")
	assert.Equal(t, exitOK, code)
	assert.Contains(t, status, "profile mp3: up to date")
	_, err := os.Stat(marker)
	assert.True(t, os.IsNotExist(err), "status ran a helper")
}

func TestExportPruneRechecksPending(t *testing.T) {
	// A forgotten output left pending by a kill is pruned only while it
	// still holds what Turnip wrote; a file put there during the approval
	// stays.
	e := exportEnv(t, albumOpts{}, "")
	e.crashAt(t, "output-published", "", "export", "--apply", "mp3")
	code, stdout, stderr := e.cmd(t, "forget", "--apply", allAlbums)
	assert.Equal(t, exitOK, code, "stdout: %s\nstderr: %s", stdout, stderr)
	r := &sideEffectReader{lines: []string{"y"}, before: map[int]func(){0: func() {
		assert.NoError(t, os.WriteFile(filepath.Join(e.mp3, mp3One), []byte("someone else's"), 0o644))
	}}}
	code, stdout, stderr = e.answerWith(t, r, "export", "mp3")
	assert.Equal(t, exitOK, code, "stdout: %s\nstderr: %s", stdout, stderr)
	assert.Contains(t, stdout, "prune     "+mp3One)
	data, err := os.ReadFile(filepath.Join(e.mp3, mp3One))
	assert.NoError(t, err)
	assert.Equal(t, "someone else's", string(data))
	assert.Equal(t, 0, len(e.outputRows(t)), "the row is dropped; the file is unowned")
}

func TestExportScanRoots(t *testing.T) {
	e := exported(t, albumOpts{}, "")
	staging := filepath.Join(e.mp3, ".turnip", "staging", "op-x")
	assert.NoError(t, os.MkdirAll(staging, 0o755))
	assert.NoError(t, os.WriteFile(filepath.Join(staging, "a.mp3"), []byte("x"), 0o644))
	code, _, stderr := e.cmd(t, "doctor", "--scan", staging)
	assert.Equal(t, exitUsage, code)
	assert.Contains(t, stderr, "which scans skip")

	// An initialized profile root that fails its check makes the scan
	// incomplete.
	assert.NoError(t, os.Remove(filepath.Join(e.mp3, ".turnip", "root.toml")))
	code, stdout, stderr := e.cmd(t, "doctor", "--scan")
	assert.Equal(t, exitFailure, code, "stdout: %s\nstderr: %s", stdout, stderr)
	assert.Contains(t, stderr, "not scanning profile mp3")
	assert.Contains(t, stdout, "incomplete")
	_, status, _ := e.cmd(t, "status")
	assert.Contains(t, status, "incomplete, so nothing was recorded as missing")
}
