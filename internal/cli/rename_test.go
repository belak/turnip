package cli

import (
	"os"
	"path/filepath"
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
	assert.Contains(t, out, dir+"/\n")
	assert.Contains(t, out, "move      album to "+target+"/\n")
	assert.Contains(t, squash(out), "01 song1.flac -> 01. Song 1.flac")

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

// TestRenamePathOverride renames by turnip.toml's path values, leaving the
// tags alone.
func TestRenamePathOverride(t *testing.T) {
	e := newEnv(t)
	dir := e.rip(t, "a", 1)
	fixture.WriteFile(t, filepath.Join(dir, "turnip.toml"), []byte("mb_release = \"\"\n[album]\npath.album = \"Renamed\"\n"))
	target := filepath.Join(e.root, "Artist", "Renamed (2000)")

	code, out, stderr := e.answer(t, "a\n", "rename", dir)
	assert.Equal(t, exitOK, code, stderr)
	assert.Contains(t, out, dir+"/ moved to "+target+"/")
	assert.Equal(t, []string{"Album"}, readTags(t, filepath.Join(target, "01. Song 1.flac"))["ALBUM"])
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
	code, _, stderr = e.cmd(t, "rename", "-n", "--root", other, dir)
	assert.Equal(t, exitFailure, code)
	assert.Contains(t, stderr, "no .turnip-library in "+other+"; is it mounted? (turnip init --library marks a new library)")

	code, out, stderr := e.cmd(t, "init", "--root", other)
	assert.Equal(t, exitOK, code, stderr)
	assert.Equal(t, other+": marked as the library\n", out)
	code, out, _ = e.cmd(t, "init", "--root", other)
	assert.Equal(t, exitOK, code)
	assert.Equal(t, other+": already marked as the library\n", out)

	code, out, _ = e.cmd(t, "rename", "-n", "--root", other, dir)
	assert.Equal(t, exitPending, code)
	assert.Contains(t, out, filepath.Join(other, "Artist", "Album (2000)"))

	t.Setenv("TURNIP_ROOT", other)
	code, out, _ = e.cmd(t, "rename", "-n", dir)
	assert.Equal(t, exitPending, code)
	assert.Contains(t, out, filepath.Join(other, "Artist", "Album (2000)"))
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

// TestRenameLeavesIntent renames files that share audio: turnip.toml is
// left as it is, and its entries still match, since they are keyed by
// audio alone.
func TestRenameLeavesIntent(t *testing.T) {
	e := newEnv(t)
	dir := filepath.Join(e.root, "Artist", "Album (2000)")
	for _, f := range []struct{ name, title, n string }{{"a.flac", "Intro", "1"}, {"b.flac", "Intro (reprise)", "9"}} {
		fixture.FLAC{Tags: fixture.Tags("ALBUM", "Album", "ALBUMARTIST", "Artist", "DATE", "2000", "TITLE", f.title, "TRACKNUMBER", f.n)}.Write(t, filepath.Join(dir, f.name))
	}
	code, _, stderr := e.answer(t, "a\n", "tag", "--local", dir)
	assert.Equal(t, exitOK, code, stderr)
	toml := filepath.Join(dir, "turnip.toml")
	before := readFile(t, toml)

	code, _, stderr = e.answer(t, "a\n", "rename", dir)
	assert.Equal(t, exitOK, code, stderr)
	assert.Equal(t, before, readFile(t, toml))
	for _, tool := range []string{"tag", "rename"} {
		code, out, _ := e.cmd(t, tool, dir)
		assert.Equal(t, exitOK, code, tool)
		assert.Equal(t, dir+": up to date\n", out, tool)
	}
}
