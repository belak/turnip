package cli

import (
	"context"
	"database/sql"
	"net/url"
	"os"
	"path/filepath"
	"testing"

	"github.com/alecthomas/assert/v2"

	"github.com/belak/turnip/internal/fsafe"
	"github.com/belak/turnip/internal/lock"
)

// dbFile is the env's database path.
func (e *env) dbFile() string {
	return filepath.Join(e.dir, "data", "turnip", "turnip.db")
}

// state hashes every file in the env: the database, both roots with their
// staging directories, and the rips. Left out are the lock file, which
// every command but doctor may create, and SQLite's -wal and -shm files,
// which even a read-only connection to a WAL database creates.
func (e *env) state(t *testing.T) map[string]string {
	t.Helper()
	out := hashTree(t, e.dir)
	for _, name := range []string{lock.FileName, "turnip.db-wal", "turnip.db-shm"} {
		delete(out, filepath.Join("data", "turnip", name))
	}
	return out
}

// stage puts a sentinel file in root's staging directory.
func stage(t *testing.T, root string) {
	t.Helper()
	dir := fsafe.Root{Path: root}.StagingDir()
	assert.NoError(t, os.MkdirAll(dir, 0o755))
	assert.NoError(t, os.WriteFile(filepath.Join(dir, "sentinel"), []byte("x"), 0o644))
}

func TestDryRunNoDatabase(t *testing.T) {
	e := newEnv(t)
	e.rip(t, "a", 2)
	before := e.state(t)
	code, stdout, stderr := e.cmd(t, "import", "--local", "-n", filepath.Join(e.dir, "rips", "a"))
	assert.Equal(t, exitOK, code, "stdout: %s\nstderr: %s", stdout, stderr)
	assert.Contains(t, stdout, "1 album skipped")
	assert.Equal(t, before, e.state(t))
	_, err := os.Stat(e.dbFile())
	assert.True(t, os.IsNotExist(err), "%v", err)
}

func TestReadOnlyCommandsKeepState(t *testing.T) {
	tests := []struct {
		name string
		args []string
	}{
		{name: "fix", args: []string{"fix", "-n"}},
		{name: "import", args: []string{"import", "--local", "-n"}},
		{name: "mirror", args: []string{"mirror", "-n", "flac"}},
		{name: "mirror list", args: []string{"mirror"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			e := newEnv(t)
			root := e.withMirror(t, "flac", "format = \"flac\"\n")
			e.local(t, "rips/a", 2, "COMMENT", "EAC")
			rip := e.rip(t, "b", 2)
			stage(t, e.master)
			stage(t, root)
			before := e.state(t)
			args := tt.args
			if args[0] == "import" {
				args = append(args, rip)
			}
			code, stdout, stderr := e.cmd(t, args...)
			assert.Equal(t, exitOK, code, "stdout: %s\nstderr: %s", stdout, stderr)
			assert.Equal(t, before, e.state(t))
		})
	}
}

func TestDryRunPendingMigration(t *testing.T) {
	e := newEnv(t)
	e.local(t, "rips/a", 2)
	dsn := (&url.URL{Scheme: "file", Path: e.dbFile()}).String()
	sqlDB, err := sql.Open("sqlite3", dsn)
	assert.NoError(t, err)
	_, err = sqlDB.ExecContext(context.Background(),
		"DELETE FROM schema_migrations WHERE version = 'turnip/20261030_mirrors'")
	assert.NoError(t, err)
	assert.NoError(t, sqlDB.Close())

	before := e.state(t)
	code, stdout, stderr := e.cmd(t, "fix", "-n")
	assert.Equal(t, exitFailure, code, "stdout: %s\nstderr: %s", stdout, stderr)
	assert.Contains(t, stderr, "run a writing command first")
	assert.Equal(t, before, e.state(t))
}

func TestDoctorLeavesNoLock(t *testing.T) {
	e := newEnv(t)
	code, stdout, stderr := e.cmd(t, "doctor")
	assert.Equal(t, exitOK, code, "stdout: %s\nstderr: %s", stdout, stderr)
	assert.Contains(t, stdout, "free")
	_, err := os.Stat(filepath.Join(e.dir, "data", "turnip", lock.FileName))
	assert.True(t, os.IsNotExist(err), "%v", err)
}
