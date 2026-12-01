package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/alecthomas/assert/v2"

	"github.com/belak/turnip/internal/crash"
	"github.com/belak/turnip/internal/fixture"
)

func TestRename(t *testing.T) {
	e := newEnv(t)
	dir := e.rip(t, "a", 2, "COMMENT", "kept")
	fixture.WriteFile(t, filepath.Join(dir, "rip.log"), []byte("log"))
	target := filepath.Join(e.root, "Artist", "Album (2000)")

	code, out, stderr := e.cmd(t, "rename", "-n", dir)
	assert.Equal(t, exitPending, code, stderr)
	assert.Contains(t, out, dir+"/  →  "+target+"/")
	assert.Contains(t, squash(out), "01 song1.flac → 01. Song 1.flac")

	code, out, stderr = e.answer(t, "a\n", "rename", dir)
	assert.Equal(t, exitOK, code, stderr)
	assert.Contains(t, out, dir+"/ moved to "+target+"/")
	assert.Contains(t, out, "2 files renamed")
	assert.Equal(t, "log", readFile(t, filepath.Join(target, "rip.log")))
	assert.Equal(t, []string{"kept"}, readTags(t, filepath.Join(target, "02. Song 2.flac"))["COMMENT"], "rename leaves the tags alone")
	_, err := os.Stat(dir)
	assert.True(t, os.IsNotExist(err))

	code, out, _ = e.cmd(t, "rename", target)
	assert.Equal(t, exitOK, code)
	assert.Equal(t, target+": up to date\n", out)
}

func TestRenameRoot(t *testing.T) {
	e := newEnv(t)
	e.writeConfig(t, "")
	assert.NoError(t, os.WriteFile(e.config, []byte(""), 0o644))
	dir := e.rip(t, "a", 1)

	code, _, stderr := e.cmd(t, "rename", "-n", dir)
	assert.Equal(t, exitUsage, code)
	assert.Contains(t, stderr, "no root: pass --root or set paths.root")

	other := filepath.Join(e.dir, "other")
	assert.NoError(t, os.Mkdir(other, 0o755))
	code, out, _ := e.cmd(t, "rename", "-n", "--root", other, dir)
	assert.Equal(t, exitPending, code)
	assert.Contains(t, out, filepath.Join(other, "Artist", "Album (2000)"))

	t.Setenv("TURNIP_ROOT", other)
	code, out, _ = e.cmd(t, "rename", "-n", dir)
	assert.Equal(t, exitPending, code)
	assert.Contains(t, out, filepath.Join(other, "Artist", "Album (2000)"))
}

func TestRenameConflict(t *testing.T) {
	e := newEnv(t)
	dir := e.rip(t, "a", 1)
	assert.NoError(t, os.MkdirAll(filepath.Join(e.root, "Artist", "Album (2000)"), 0o755))
	before := hashTree(t, e.dir)
	code, out, _ := e.cmd(t, "rename", "-n", dir)
	assert.Equal(t, exitFailure, code)
	assert.Contains(t, out, "error: "+filepath.Join(e.root, "Artist", "Album (2000)")+"/ already exists")
	assert.Equal(t, before, hashTree(t, e.dir))
}

// TestRenameSwapCrash kills rename after the first step of a swap, with
// one file aside. The next run finishes the swap.
func TestRenameSwapCrash(t *testing.T) {
	e := newEnv(t)
	dir := filepath.Join(e.root, "Artist", "Album (2000)")
	// Each file carries the other's name.
	fixture.FLAC{Tags: fixture.Tags("ALBUM", "Album", "ALBUMARTIST", "Artist", "DATE", "2000", "TITLE", "Two", "TRACKNUMBER", "2")}.Write(t, filepath.Join(dir, "01. One.flac"))
	fixture.FLAC{Tags: fixture.Tags("ALBUM", "Album", "ALBUMARTIST", "Artist", "DATE", "2000", "TITLE", "One", "TRACKNUMBER", "1"), Tone: 500}.Write(t, filepath.Join(dir, "02. Two.flac"))

	e.crashAt(t, crash.PathRenamed, "a\n", "rename", dir)
	entries, err := os.ReadDir(dir)
	assert.NoError(t, err)
	assert.Equal(t, 2, len(entries))
	assert.Equal(t, ".turnip-swap-", entries[0].Name()[:len(".turnip-swap-")])

	code, out, stderr := e.answer(t, "a\n", "rename", dir)
	assert.Equal(t, exitOK, code, stderr)
	assert.Contains(t, out, "2 files renamed")
	assert.Equal(t, []string{"One"}, readTags(t, filepath.Join(dir, "01. One.flac"))["TITLE"])
	assert.Equal(t, []string{"Two"}, readTags(t, filepath.Join(dir, "02. Two.flac"))["TITLE"])
}

// TestRenameQualifiedKeys renames two files with the same audio, whose
// tables are keyed by audio and file name: rename moves the keys with the
// files, and a rename by hand is an error.
func TestRenameQualifiedKeys(t *testing.T) {
	e := newEnv(t)
	dir := filepath.Join(e.root, "Artist", "Album (2000)")
	for _, f := range []struct{ name, title, n string }{{"a.flac", "Intro", "1"}, {"b.flac", "Intro (reprise)", "9"}} {
		fixture.FLAC{Tags: fixture.Tags("ALBUM", "Album", "ALBUMARTIST", "Artist", "DATE", "2000", "TITLE", f.title, "TRACKNUMBER", f.n)}.Write(t, filepath.Join(dir, f.name))
	}
	code, _, stderr := e.answer(t, "a\n", "tag", "--local", dir)
	assert.Equal(t, exitOK, code, stderr)
	toml := filepath.Join(dir, "turnip.toml")
	assert.Contains(t, readFile(t, toml), `:b.flac"]   # b.flac`)

	code, out, stderr := e.answer(t, "a\n", "rename", dir)
	assert.Equal(t, exitOK, code, stderr)
	assert.Contains(t, out, "turnip.toml: its table headings follow the new names")
	text := readFile(t, toml)
	assert.Contains(t, text, `:09. Intro (reprise).flac"]   # 09. Intro (reprise).flac`)
	assert.False(t, strings.Contains(text, "b.flac"))
	code, out, _ = e.cmd(t, "tag", dir)
	assert.Equal(t, exitOK, code, out)
	assert.Equal(t, dir+": up to date\n", out)

	assert.NoError(t, os.Rename(filepath.Join(dir, "01. Intro.flac"), filepath.Join(dir, "x.flac")))
	code, _, stderr = e.cmd(t, "tag", "-n", dir)
	assert.Equal(t, exitFailure, code)
	assert.Contains(t, stderr, ":01. Intro.flac (01. Intro.flac) matches no file; if the file was renamed, change its key")
}
