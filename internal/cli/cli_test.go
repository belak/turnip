package cli

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/alecthomas/assert/v2"

	"github.com/belak/turnip/internal/fixture"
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
	return e
}

func (e *env) writeConfig(t *testing.T, extra string) {
	t.Helper()
	doc := "schema = 1\n[library]\nmaster = \"" + e.master + "\"\n" + extra
	assert.NoError(t, os.WriteFile(e.config, []byte(doc), 0o644))
}

// track writes a FLAC under the master with the usual album tags.
func (e *env) track(t *testing.T, rel string, kv ...string) {
	t.Helper()
	fixture.FLAC{Tags: fixture.Tags(kv...)}.Write(t, filepath.Join(e.master, rel))
}

func run(t *testing.T, args ...string) (int, string, string) {
	t.Helper()
	var stdout, stderr bytes.Buffer
	code := Main(context.Background(), args, &stdout, &stderr)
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
		{name: "subcommand help", args: []string{"show", "--help"}, code: exitOK, stdout: "turnip show [--check] PATH..."},
		{name: "unknown flag", args: []string{"show", "--bogus", "x"}, code: exitUsage, stderr: "bogus"},
		{name: "show without path", args: []string{"--config", e.config, "show"}, code: exitUsage, stderr: "at least one PATH"},
		{name: "doctor with args", args: []string{"--config", e.config, "doctor", "x"}, code: exitUsage, stderr: "no arguments"},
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

func TestConfigGate(t *testing.T) {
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
			command: "show",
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
			name:    "bad path expression",
			setup:   func(t *testing.T, e *env) { e.writeConfig(t, "[paths]\nalbum = ['albumartits']\n") },
			command: "show",
			code:    exitUsage,
			output:  "paths.album[0]",
		},
		{
			name:    "missing master for show",
			setup:   func(t *testing.T, e *env) { assert.NoError(t, os.Remove(e.master)) },
			command: "show",
			code:    exitUsage,
			output:  "library.master",
		},
		{
			name:    "overlapping roots for show",
			setup:   func(t *testing.T, e *env) { e.writeConfig(t, "[profiles.mp3]\nroot = \""+e.master+"\"\n") },
			command: "show",
			code:    exitUsage,
			output:  "overlaps library.master",
		},
		{
			name: "doctor reports a missing root",
			setup: func(t *testing.T, e *env) {
				e.writeConfig(t, "[profiles.mp3]\nroot = \""+filepath.Join(e.dir, "mp3")+"\"\n")
			},
			command: "doctor",
			code:    exitFailure,
			output:  "FAIL  root      profiles.mp3.root",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			e := newEnv(t)
			tt.setup(t, e)
			args := []string{"--config", e.config, tt.command}
			if tt.command == "show" {
				args = append(args, e.dir)
			}
			code, stdout, stderr := run(t, args...)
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
		"info  database",
		"not created yet",
	} {
		assert.Contains(t, stdout, want)
	}

	t.Run("missing helpers", func(t *testing.T) {
		t.Setenv("PATH", t.TempDir())
		code, stdout, stderr := run(t, "--config", e.config, "doctor")
		assert.Equal(t, exitFailure, code)
		assert.Contains(t, stdout, "FAIL  helper    lame")
		assert.Contains(t, stdout, "not found on PATH")
		assert.Contains(t, stderr, "3 checks failed")
	})
}

// albumTags returns a track's tags. Extra pairs replace a default tag of
// the same name, or add a new one.
func albumTags(albumartist, album, date string, number int, title string, extra ...string) []string {
	kv := []string{
		"ALBUMARTIST", albumartist, "ALBUM", album, "DATE", date, "TITLE", title,
		"ARTIST", albumartist, "TRACKNUMBER", strconv.Itoa(number), "DISCNUMBER", "1",
	}
	for i := 0; i+1 < len(extra); i += 2 {
		if j := slices.Index(kv, extra[i]); j >= 0 && j%2 == 0 {
			kv[j+1] = extra[i+1]
			continue
		}
		kv = append(kv, extra[i], extra[i+1])
	}
	return kv
}

func TestShow(t *testing.T) {
	tests := []struct {
		name    string
		setup   func(t *testing.T, e *env) string
		code    int
		want    []string
		notWant []string
		stderr  string
	}{
		{
			name: "matching album",
			setup: func(t *testing.T, e *env) string {
				e.track(t, "Miles Davis/Kind of Blue (1959)/01. So What.flac",
					albumTags("Miles Davis", "Kind of Blue", "1959", 1, "So What", "ENCODER", "x")...)
				e.track(t, "Miles Davis/Kind of Blue (1959)/02. Freddie Freeloader.flac",
					albumTags("Miles Davis", "Kind of Blue", "1959", 2, "Freddie Freeloader")...)
				return e.master
			},
			code: exitOK,
			want: []string{
				"Kind of Blue (1959)  Miles Davis  no mb id  not catalogued",
				" path (1)", "Miles Davis/Kind of Blue (1959)/01. So What.flac",
				" stripped (1)", "ENCODER",
				"path: matches",
				"1 albums: 1 paths match, 0 differ",
			},
			notWant: []string{"*path"},
		},
		{
			name: "aliased artist differs",
			setup: func(t *testing.T, e *env) string {
				e.track(t, "The Glenn Crytzer Orchestra/Shout (2015)/01. Song.flac",
					albumTags("The Glenn Crytzer Orchestra", "Shout", "2015", 1, "Song")...)
				return e.master
			},
			code: exitOK,
			want: []string{
				"*path (1)", "Glenn Crytzer/Shout (2015)/01. Song.flac",
				"path: differs; would move to Glenn Crytzer/Shout (2015)",
				"0 paths match, 1 differ",
			},
		},
		{
			name: "existing aunique suffix kept",
			setup: func(t *testing.T, e *env) string {
				e.track(t, "Artist/Same (2014) [2014]/01. Song.flac", albumTags("Artist", "Same", "2014", 1, "Song")...)
				return e.master
			},
			code: exitOK,
			want: []string{`edition suffix from directory: " [2014]"`, "path: matches"},
		},
		{
			name: "derived and tag differences marked",
			setup: func(t *testing.T, e *env) string {
				e.track(t, "Various Artists/Mix (2001)/01. Song (Someone).flac",
					albumTags("Various Artists", "Mix", "2001", 1, "Song", "ARTIST", "Someone", "TRACKTOTAL", "9")...)
				return e.master
			},
			code: exitOK,
			want: []string{"*disc_tracks (1)", "*compilation", "*discs", "path: matches"},
		},
		{
			name: "mixed album values",
			setup: func(t *testing.T, e *env) string {
				e.track(t, "A/X (2000)/01. One.flac", albumTags("A", "X", "2000", 1, "One")...)
				e.track(t, "A/X (2000)/02. Two.flac", albumTags("A", "X", "2001", 2, "Two")...)
				return e.master
			},
			code: exitOK,
			want: []string{"*date", "mixed: 2000 (1), 2001 (1)"},
		},
		{
			name: "multi-disc rip outside the master",
			setup: func(t *testing.T, e *env) string {
				rip := filepath.Join(e.dir, "rips", "Big Set")
				fixture.FLAC{Tags: fixture.Tags(albumTags("Band", "Big Set", "1999", 1, "A")...)}.Write(t, filepath.Join(rip, "CD1", "01 A.flac"))
				fixture.FLAC{Tags: fixture.Tags(albumTags("Band", "Big Set", "1999", 1, "B")...)}.Write(t, filepath.Join(rip, "CD2", "01 B.flac"))
				return filepath.Join(e.dir, "rips")
			},
			code: exitOK,
			want: []string{
				"Band/Big Set (1999)/1.01. A.flac", "Band/Big Set (1999)/2.01. B.flac",
				"path (1.01)", "path (2.01)",
				"outside the master root; would be placed at Band/Big Set (1999)",
				"1 outside master",
			},
		},
		{
			name: "albums collide",
			setup: func(t *testing.T, e *env) string {
				e.track(t, "One/01. Song.flac", albumTags("Artist", "Album", "2000", 1, "Song")...)
				e.track(t, "Two/01. Song.flac", albumTags("artist", "album", "2000", 1, "Other")...)
				return e.master
			},
			code: exitFailure,
			want: []string{"collision: 2 albums render to Artist/Album (2000)"},
		},
		{
			name: "unreadable file",
			setup: func(t *testing.T, e *env) string {
				e.track(t, "A/X (2000)/01. One.flac", albumTags("A", "X", "2000", 1, "One")...)
				fixture.WriteJPEG(t, filepath.Join(e.master, "A/X (2000)/02. Bad.flac"), 2, 2)
				return e.master
			},
			code:   exitFailure,
			want:   []string{"path: matches", "1 with errors"},
			stderr: "02. Bad.flac",
		},
		{
			name: "nested audio reported",
			setup: func(t *testing.T, e *env) string {
				e.track(t, "A/X (2000)/01. One.flac", albumTags("A", "X", "2000", 1, "One")...)
				e.track(t, "A/X (2000)/Bonus/01. Extra.flac", albumTags("A", "X", "2000", 1, "Extra")...)
				return e.master
			},
			code:   exitOK,
			want:   []string{"1 albums: 1 paths match"},
			stderr: "audio below an album directory, not shown",
		},
		{
			name: "path render error",
			setup: func(t *testing.T, e *env) string {
				e.track(t, "x/01.flac", "TITLE", "Song", "TRACKNUMBER", "1")
				return e.master
			},
			code: exitFailure,
			want: []string{"error: component 1 is empty", "path: error"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			e := newEnv(t)
			path := tt.setup(t, e)
			code, stdout, stderr := run(t, "--config", e.config, "show", path)
			assert.Equal(t, tt.code, code, "stdout: %s\nstderr: %s", stdout, stderr)
			for _, want := range tt.want {
				assert.Contains(t, stdout, want)
			}
			for _, notWant := range tt.notWant {
				assert.NotContains(t, stdout, notWant)
			}
			assert.Contains(t, stderr, tt.stderr)
		})
	}
}

func TestVersionStamp(t *testing.T) {
	old := Version
	t.Cleanup(func() { Version = old })
	Version = "v1.2.3"

	code, stdout, _ := run(t, "version")
	assert.Equal(t, exitOK, code)
	assert.True(t, strings.HasPrefix(stdout, "turnip v1.2.3 (go"), stdout)
}

func TestShowMissingPath(t *testing.T) {
	e := newEnv(t)
	code, _, stderr := run(t, "--config", e.config, "show", filepath.Join(e.dir, "nope"))
	assert.Equal(t, exitFailure, code)
	assert.True(t, strings.Contains(stderr, "nope"), stderr)
}
