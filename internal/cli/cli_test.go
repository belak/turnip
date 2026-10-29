package cli

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/alecthomas/assert/v2"
)

type env struct {
	dir    string
	master string
	config string
}

// newEnv makes a master root and a config pointing at it, with the
// database under the test's temporary directory.
func newEnv(t *testing.T) *env {
	t.Helper()
	dir := t.TempDir()
	e := &env{dir: dir, master: filepath.Join(dir, "master"), config: filepath.Join(dir, "config.toml")}
	assert.NoError(t, os.Mkdir(e.master, 0o755))
	e.writeConfig(t, "")
	t.Setenv("XDG_DATA_HOME", filepath.Join(dir, "data"))
	t.Setenv("TURNIP_CONFIG", "")
	t.Setenv("TURNIP_DB", "")
	return e
}

func (e *env) writeConfig(t *testing.T, extra string) {
	t.Helper()
	doc := "schema = 1\n[library]\nmaster = \"" + e.master + "\"\n" + extra
	assert.NoError(t, os.WriteFile(e.config, []byte(doc), 0o644))
}

func run(t *testing.T, args ...string) (int, string, string) {
	t.Helper()
	var stdout, stderr bytes.Buffer
	code := Run(context.Background(), args, IO{Stdout: &stdout, Stderr: &stderr, MusicBrainz: mbService})
	return code, stdout.String(), stderr.String()
}

func TestUsage(t *testing.T) {
	e := newEnv(t)
	tests := []struct {
		name   string
		args   []string
		code   int
		stdout string
		stderr string
	}{
		{name: "no subcommand", args: nil, code: exitUsage, stderr: "SUBCOMMANDS"},
		{name: "unknown subcommand", args: []string{"frobnicate"}, code: exitUsage, stderr: "SUBCOMMANDS"},
		{name: "help", args: []string{"--help"}, code: exitOK, stdout: "SUBCOMMANDS"},
		{name: "doctor with args", args: []string{"--config", e.config, "doctor", "x"}, code: exitUsage, stderr: "no arguments"},
		{name: "subcommand help", args: []string{"doctor", "--help"}, code: exitOK, stdout: "turnip doctor"},
		{name: "unknown flag", args: []string{"doctor", "--bogus"}, code: exitUsage, stderr: "bogus"},
		{name: "version", args: []string{"version"}, code: exitOK, stdout: "turnip "},
		{name: "version with args", args: []string{"version", "x"}, code: exitUsage, stderr: "no arguments"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			code, stdout, stderr := run(t, tt.args...)
			assert.Equal(t, tt.code, code, "stdout: %s\nstderr: %s", stdout, stderr)
			assert.Contains(t, stdout, tt.stdout)
			assert.Contains(t, stderr, tt.stderr)
		})
	}
}

func TestConfigLoad(t *testing.T) {
	tests := []struct {
		name    string
		setup   func(t *testing.T, e *env)
		command string
		code    int
		output  string
	}{
		{
			name:    "missing config",
			setup:   func(t *testing.T, e *env) { assert.NoError(t, os.Remove(e.config)) },
			command: "doctor",
			code:    exitUsage,
			output:  "config not found",
		},
		{
			name: "invalid toml",
			setup: func(t *testing.T, e *env) {
				assert.NoError(t, os.WriteFile(e.config, []byte("schema = 1\n[library\n"), 0o644))
			},
			command: "doctor",
			code:    exitUsage,
			output:  "line 2",
		},
		{
			name: "doctor reports a missing root",
			setup: func(t *testing.T, e *env) {
				e.writeConfig(t, "[mirrors.mp3]\nroot = \""+filepath.Join(e.dir, "mp3")+"\"\n")
			},
			command: "doctor",
			code:    exitFailure,
			output:  "FAIL  root      mirrors.mp3.root",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			e := newEnv(t)
			tt.setup(t, e)
			code, stdout, stderr := run(t, "--config", e.config, tt.command)
			assert.Equal(t, tt.code, code, "stdout: %s\nstderr: %s", stdout, stderr)
			assert.Contains(t, stdout+stderr, tt.output)
		})
	}
}

func TestConfigFromEnv(t *testing.T) {
	e := newEnv(t)
	t.Setenv("TURNIP_CONFIG", e.config)
	code, stdout, _ := run(t, "doctor")
	assert.Contains(t, stdout, "ok    config    "+e.config)
	// Helpers come from the dev shell, so doctor passes.
	assert.Equal(t, exitOK, code, stdout)
}

func TestDoctor(t *testing.T) {
	e := newEnv(t)
	code, stdout, stderr := run(t, "--config", e.config, "doctor")
	assert.Equal(t, exitOK, code, "stdout: %s\nstderr: %s", stdout, stderr)
	for _, want := range []string{
		"ok    root      library.master",
		"ok    helper    flac",
		"ok    helper    lame",
		"ok    helper    rsgain",
		"info  database  " + filepath.Join(e.dir, "data", "turnip", "turnip.db"),
		"not created yet",
		"ok    lock",
	} {
		assert.Contains(t, stdout, want)
	}

	t.Run("database path", func(t *testing.T) {
		flag := filepath.Join(e.dir, "flag.db")
		_, stdout, _ := run(t, "--config", e.config, "--db", flag, "doctor")
		assert.Contains(t, stdout, "database  "+flag)

		env := filepath.Join(e.dir, "env.db")
		t.Setenv("TURNIP_DB", env)
		_, stdout, _ = run(t, "--config", e.config, "doctor")
		assert.Contains(t, stdout, "database  "+env)
		_, stdout, _ = run(t, "--config", e.config, "--db", flag, "doctor")
		assert.Contains(t, stdout, "database  "+flag)
	})

	t.Run("missing helpers", func(t *testing.T) {
		t.Setenv("PATH", t.TempDir())
		code, stdout, stderr := run(t, "--config", e.config, "doctor")
		assert.Equal(t, exitFailure, code)
		assert.Contains(t, stdout, "FAIL  helper    lame")
		assert.Contains(t, stdout, "not found on PATH")
		assert.Contains(t, stderr, "3 checks failed")
	})
}

func TestVersionStamp(t *testing.T) {
	old := Version
	t.Cleanup(func() { Version = old })
	Version = "v1.2.3"

	code, stdout, _ := run(t, "version")
	assert.Equal(t, exitOK, code)
	assert.True(t, strings.HasPrefix(stdout, "turnip v1.2.3 (go"), stdout)
}
