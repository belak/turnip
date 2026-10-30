package cli

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/alecthomas/assert/v2"
)

func TestIsTerminal(t *testing.T) {
	devNull, err := os.Open(os.DevNull)
	assert.NoError(t, err)
	t.Cleanup(func() { _ = devNull.Close() })
	assert.False(t, isTerminal(devNull), "a character device is not a terminal")

	file, err := os.Create(filepath.Join(t.TempDir(), "file"))
	assert.NoError(t, err)
	t.Cleanup(func() { _ = file.Close() })
	assert.False(t, isTerminal(file))

	r, w, err := os.Pipe()
	assert.NoError(t, err)
	t.Cleanup(func() {
		_ = r.Close()
		_ = w.Close()
	})
	assert.False(t, isTerminal(r))
}

func TestWritingNeedsTerminal(t *testing.T) {
	e := newEnv(t)
	mbs := newMBServer(t)
	mbs.add(release(1, relOpts{}))
	e.withMirror(t, "mp3", "")
	e.local(t, "rips/a", 1, "ALBUM", "Local")
	src := e.rip(t, "b", 2, "MUSICBRAINZ_ALBUMID", mbid(1))
	before := e.snapshot(t)

	tests := []struct {
		name string
		args []string
	}{
		{"fix", []string{"fix"}},
		{"edit", []string{"edit", filepath.Join(e.master, "rips/a")}},
		{"mirror", []string{"mirror", "mp3"}},
		{"import", []string{"import", src}},
		{"import --release", []string{"import", "--release", mbid(1), src}},
		{"import --local", []string{"import", "--local", src}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			code, stdout, stderr := e.cmd(t, tt.args...)
			assert.Equal(t, exitUsage, code, "stdout: %s\nstderr: %s", stdout, stderr)
			assert.Contains(t, stderr, "not a terminal")
			assert.Equal(t, before, e.snapshot(t))
			assert.Equal(t, 1, len(e.albums(t)))
		})
	}

	// -n previews without a terminal.
	for _, args := range [][]string{
		{"fix", "-n"},
		{"mirror", "-n", "mp3"},
		{"import", "-n", src},
		{"import", "-n", "--local", src},
	} {
		code, stdout, stderr := e.cmd(t, args...)
		assert.Equal(t, exitOK, code, "%v\nstdout: %s\nstderr: %s", args, stdout, stderr)
		assert.Equal(t, before, e.snapshot(t))
		assert.Equal(t, 1, len(e.albums(t)))
	}
}

func TestCancelAtPrompt(t *testing.T) {
	t.Run("fix", func(t *testing.T) {
		e := newEnv(t)
		e.local(t, "rips/a", 1)
		before := e.snapshot(t)
		code, _, _ := e.cancelAt(t, "[a] apply", "fix")
		assert.NotEqual(t, exitOK, code)
		assert.Equal(t, before, e.snapshot(t))
	})
	t.Run("mirror", func(t *testing.T) {
		e := newEnv(t)
		root := e.withMirror(t, "mp3", "")
		e.local(t, "Artist/Album (2000)", 1)
		code, _, _ := e.cancelAt(t, "[a] apply", "mirror", "mp3")
		assert.NotEqual(t, exitOK, code)
		assert.False(t, fileExists(root, mp3Path))
	})
	t.Run("import", func(t *testing.T) {
		e := newEnv(t)
		mbs := newMBServer(t)
		mbs.add(release(1, relOpts{}))
		src := e.rip(t, "a", 2, "MUSICBRAINZ_ALBUMID", mbid(1))
		code, _, _ := e.cancelAt(t, "[a] apply", "import", src)
		assert.NotEqual(t, exitOK, code)
		assert.Equal(t, 0, len(e.albums(t)))
		assert.False(t, e.exists(imported))
	})
	t.Run("import release prompt", func(t *testing.T) {
		e := newEnv(t)
		src := e.rip(t, "a", 1)
		code, _, _ := e.cancelAt(t, "Release ID or URL", "import", src)
		assert.NotEqual(t, exitOK, code)
		assert.Equal(t, 0, len(e.albums(t)))
	})
	t.Run("edit", func(t *testing.T) {
		e := newEnv(t)
		mbs := newMBServer(t)
		e.importOne(t, mbs)
		before := e.snapshot(t)
		editor(t, replace(`"Album"`, `"Better"`))
		code, _, _ := e.cancelAt(t, "[a] apply", "edit", e.master+"/"+imported)
		assert.NotEqual(t, exitOK, code)
		assert.Equal(t, before, e.snapshot(t))
		assert.False(t, e.albums(t)[0].Tracks[0].Fields["album"].Override)
	})
}
