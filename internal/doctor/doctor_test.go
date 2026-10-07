package doctor

import (
	"context"
	"database/sql"
	"os"
	"path/filepath"
	"testing"

	"github.com/alecthomas/assert/v2"

	"github.com/belak/turnip/internal/config"
)

func fakeHelper(t *testing.T, dir, name, output string) {
	t.Helper()
	script := "#!/bin/sh\nprintf '%b' '" + output + "'\n"
	assert.NoError(t, os.WriteFile(filepath.Join(dir, name), []byte(script), 0o755))
}

func TestHelper(t *testing.T) {
	dir := t.TempDir()
	fakeHelper(t, dir, "rsgain", `\033[1;32mrsgain\033[0m 3.8 - using:\n  libebur128 1.2.6\n`)
	fakeHelper(t, dir, "lame", `LAME 64bits version 3.100 (https://lame.sourceforge.io)\n`)
	fakeHelper(t, dir, "quiet", `no digits here\n`)
	assert.NoError(t, os.WriteFile(filepath.Join(dir, "flac"), []byte("#!/bin/sh\nexit 3\n"), 0o755))
	t.Setenv("PATH", dir)

	tests := []struct {
		name   string
		helper string
		status Status
		detail string
	}{
		{"ansi version", "rsgain", OK, "3.8 " + filepath.Join(dir, "rsgain")},
		{"version in prose", "lame", OK, "3.100 " + filepath.Join(dir, "lame")},
		{"no version", "quiet", OK, "unknown version " + filepath.Join(dir, "quiet")},
		{"failing", "flac", Fail, "exit status 3"},
		{"missing", "sox", Fail, "not found on PATH"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c := Helper(context.Background(), tt.helper)
			assert.Equal(t, tt.status, c.Status)
			assert.Contains(t, c.Detail, tt.detail)
		})
	}
}

func TestRoots(t *testing.T) {
	dir := t.TempDir()
	master := filepath.Join(dir, "master")
	assert.NoError(t, os.Mkdir(master, 0o755))

	checks := Roots([]config.Root{
		{Key: "library.master", Path: master},
		{Key: "profiles.mp3.root", Path: filepath.Join(dir, "unmounted")},
		{Key: "profiles.inner.root", Path: master},
	})

	tests := []struct {
		key    string
		status Status
		detail string
	}{
		{"library.master", OK, master + " (not a mount point)"},
		{"profiles.mp3.root", Fail, "no such file"},
		{"profiles.inner.root", Fail, "overlaps library.master"},
	}
	assert.Equal(t, len(tests), len(checks))
	for i, tt := range tests {
		t.Run(tt.key, func(t *testing.T) {
			assert.Equal(t, tt.key, checks[i].Name)
			assert.Equal(t, tt.status, checks[i].Status)
			assert.Contains(t, checks[i].Detail, tt.detail)
		})
	}
}

func TestDatabase(t *testing.T) {
	dir := t.TempDir()

	good := filepath.Join(dir, "with space", "good.db")
	assert.NoError(t, os.MkdirAll(filepath.Dir(good), 0o755))
	db, err := sql.Open("sqlite3", "file:"+good)
	assert.NoError(t, err)
	_, err = db.Exec("CREATE TABLE t (x)")
	assert.NoError(t, err)
	assert.NoError(t, db.Close())

	bad := filepath.Join(dir, "bad.db")
	assert.NoError(t, os.WriteFile(bad, []byte("not a database at all, just some bytes"), 0o644))

	tests := []struct {
		name   string
		path   string
		status Status
		detail string
	}{
		{"missing", filepath.Join(dir, "turnip.db"), Info, "not created yet"},
		{"healthy", good, OK, "integrity ok"},
		{"corrupt", bad, Fail, ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c := Database(context.Background(), tt.path)
			assert.Equal(t, tt.status, c.Status, c.Detail)
			assert.Contains(t, c.Detail, tt.detail)
		})
	}
}
