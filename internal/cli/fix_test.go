package cli

import (
	"path/filepath"
	"testing"

	"github.com/alecthomas/assert/v2"
)

func TestFixNeedsTerminal(t *testing.T) {
	e := newEnv(t)
	code, _, stderr := e.cmd(t, "fix")
	assert.Equal(t, exitUsage, code)
	assert.Contains(t, stderr, "not a terminal")
}

func TestFixDryRun(t *testing.T) {
	e := newEnv(t)
	e.local(t, "rips/a", 2, "COMMENT", "EAC")
	before := e.snapshot(t)
	code, stdout, stderr := e.cmd(t, "fix", "-n")
	assert.Equal(t, exitOK, code, "stdout: %s\nstderr: %s", stdout, stderr)
	assert.Contains(t, stdout, "rips/a/  →  Artist/Album (2000)/")
	assert.Contains(t, stdout, "COMMENT  EAC")
	assert.Contains(t, stdout, "0 albums unchanged")
	assert.Equal(t, before, e.snapshot(t))
}

func TestFixApply(t *testing.T) {
	e := newEnv(t)
	e.local(t, "rips/a", 2, "COMMENT", "EAC")
	e.local(t, "Other/Album (1999)", 1, "ALBUMARTIST", "Other", "DATE", "1999")

	code, stdout, stderr := e.answer(t, "v\na\n", "fix", filepath.Join(e.master, "rips/a/01 song1.flac"))
	assert.Equal(t, exitOK, code, "stdout: %s\nstderr: %s", stdout, stderr)
	assert.Contains(t, stderr, "[a] apply  [e] edit  [q] quit  [v] show all")
	assert.Contains(t, stdout, "ALBUM        Album   =  Album   override")
	assert.Contains(t, stdout, "1 album fixed, 0 albums unchanged")
	assert.True(t, e.exists("Artist/Album (2000)/01. Song 1.flac"))
	assert.False(t, e.exists("rips"))
	assert.True(t, e.exists("Other/Album (1999)/01 song1.flac"), "only the selected album is fixed")

	// Paths are relative to the working directory.
	t.Chdir(e.master)
	code, stdout, _ = e.answer(t, "", "fix", "Artist/Album (2000)")
	assert.Equal(t, exitOK, code)
	assert.Contains(t, stdout, "0 albums fixed, 1 album unchanged")
}

func TestFixQuit(t *testing.T) {
	e := newEnv(t)
	e.local(t, "rips/a", 1)
	e.local(t, "rips/b", 1, "ALBUM", "Other")
	before := e.snapshot(t)
	code, stdout, _ := e.answer(t, "q\n", "fix")
	assert.Equal(t, exitOK, code)
	assert.Contains(t, stdout, "0 albums fixed")
	assert.Equal(t, before, e.snapshot(t))
}

func TestFixSelection(t *testing.T) {
	e := newEnv(t)
	e.local(t, "rips/a", 1)
	code, _, stderr := e.answer(t, "", "fix", filepath.Join(e.master, "nope"))
	assert.Equal(t, exitUsage, code)
	assert.Contains(t, stderr, "is not an album in the library")
	code, _, stderr = e.answer(t, "", "fix", e.dir)
	assert.Equal(t, exitUsage, code)
	assert.Contains(t, stderr, "is not inside the master root")
}

func TestFixErrorsAndMissing(t *testing.T) {
	e := newEnv(t)
	e.local(t, "rips/a", 1)
	e.local(t, "gone", 1, "ALBUM", "Gone")
	e.local(t, "Artist/Album (2000)", 1, "ALBUM", "Album", "TITLE", "Song 1")
	assert.NoError(t, removeAll(filepath.Join(e.master, "gone")))

	code, stdout, stderr := e.answer(t, "a\na\n", "fix")
	assert.Equal(t, exitFailure, code, "stdout: %s\nstderr: %s", stdout, stderr)
	assert.Contains(t, stderr, "rips/a: Artist/Album (2000)/ is another album's path")
	assert.Contains(t, stdout, "MISSING  gone/")
	assert.Contains(t, stdout, "2 albums fixed")
	assert.Contains(t, stdout, "1 album with errors")

	// The missing album is gone from the library.
	code, stdout, _ = e.cmd(t, "fix", "-n", filepath.Join(e.master, "gone"))
	assert.Equal(t, exitUsage, code, stdout)
}
