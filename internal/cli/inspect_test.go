package cli

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/alecthomas/assert/v2"

	"github.com/belak/turnip/internal/fixture"
)

func TestInspect(t *testing.T) {
	e := newEnv(t)
	dir := e.rip(t, "singles", 2, "DATE", "200{n}")
	before := hashTree(t, dir)

	// Shared tags are listed once, and the shared album fields form
	// [album], which the track tables then leave out.
	code, out, stderr := e.cmd(t, "inspect", dir)
	assert.Equal(t, exitOK, code, stderr)
	assert.Contains(t, out, "# album: "+dir+"\n# tags on every file:\n"+
		"#   ALBUM = Album\n#   ALBUMARTIST = Artist\n#   ARTIST = Artist\n"+
		"[album]\nalbum       = \"Album\"\nalbumartist = \"Artist\"\n")
	assert.Contains(t, out, "# file: 01 song1.flac\n# format: FLAC, ")
	assert.Contains(t, out, "# tags:\n#   DATE = 2001\n#   TITLE = Song 1\n#   TRACKNUMBER = 1\n")
	assert.Contains(t, out, "]   # 01 song1.flac\ndate   = \"2001\"\ntitle  = \"Song 1\"\nartist = \"Artist\"\nnumber = 1\n")
	assert.Contains(t, out, "# file: 02 song2.flac\n")
	assert.Equal(t, before, hashTree(t, dir))

	// One file prints its every tag. On a local album, turnip.toml's
	// [album] values are left out, and a file without a table is told
	// apart from one with.
	code, _, stderr = e.answer(t, "a\n", "tag", "--local", dir)
	assert.Equal(t, exitOK, code, stderr)
	fixture.FLAC{Tags: fixture.Tags("ALBUM", "Album", "TITLE", "New", "DATE", "2010"), Tone: 900}.
		Write(t, filepath.Join(dir, "03 new.flac"))
	code, out, stderr = e.cmd(t, "inspect", filepath.Join(dir, "03 new.flac"))
	assert.Equal(t, exitOK, code, stderr)
	assert.NotContains(t, out, "01 song1.flac")
	assert.NotContains(t, out, "# album:")
	assert.NotContains(t, out, "turnip.toml has this table")
	assert.Contains(t, out, "# tags:\n#   ALBUM = Album\n")
	assert.Contains(t, out, "]   # 03 new.flac\ndate  = \"2010\"\ntitle = \"New\"\n")

	code, out, _ = e.cmd(t, "inspect", filepath.Join(dir, "01 song1.flac"))
	assert.Equal(t, exitOK, code)
	assert.Contains(t, out, "# turnip.toml has this table\n")

	assert.NoError(t, os.WriteFile(filepath.Join(dir, "notes.txt"), nil, 0o644))
	code, _, _ = e.cmd(t, "inspect", filepath.Join(dir, "notes.txt"))
	assert.Equal(t, exitUsage, code)
	code, _, _ = e.cmd(t, "inspect")
	assert.Equal(t, exitUsage, code)
}
