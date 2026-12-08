package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"

	"github.com/alecthomas/assert/v2"

	"github.com/belak/turnip/internal/crash"
	"github.com/belak/turnip/internal/fixture"
	"github.com/belak/turnip/internal/fsafe"
	"github.com/belak/turnip/internal/marker"
	"github.com/belak/turnip/internal/tags"
)

// TestMain lets the test binary act as turnip in a subprocess, so tests
// can kill it with SIGKILL at a crash point, and as $EDITOR.
func TestMain(m *testing.M) {
	if len(os.Args) == 4 && os.Args[1] == "--turnip-test-editor" {
		os.Exit(testEditor(os.Args[2], os.Args[3]))
	}
	if os.Getenv("TURNIP_TEST_MAIN") == "1" {
		// As cmd/turnip does, so an interrupt cancels the run.
		ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
		defer stop()
		if point := os.Getenv("TURNIP_TEST_INTERRUPT"); point != "" {
			crash.SetHook(func(p string) {
				if p == point {
					_ = syscall.Kill(os.Getpid(), syscall.SIGINT)
					// Let the interrupt land before going on.
					<-ctx.Done()
				}
			})
		}
		if point := os.Getenv("TURNIP_TEST_CRASH"); point != "" {
			crash.SetHook(func(p string) {
				if p == point {
					_ = syscall.Kill(os.Getpid(), syscall.SIGKILL)
					// Kill can return before the signal lands; go no
					// further than the crash point.
					select {}
				}
			})
		}
		os.Exit(Run(ctx, os.Args[1:], IO{
			Stdin: os.Stdin, Stdout: os.Stdout, Stderr: os.Stderr,
			TTY: os.Getenv("TURNIP_TEST_TTY") == "1",
			MusicBrainz: &MusicBrainz{
				URL: os.Getenv("TURNIP_TEST_MB_URL"), CoverArtURL: os.Getenv("TURNIP_TEST_CAA_URL"),
			},
		}))
	}
	os.Exit(m.Run())
}

// mbService is the MusicBrainz service every test run talks to. By
// default nothing listens there, so no test reaches the real service;
// tests that need releases start a fake one with newMBServer.
var mbService = &MusicBrainz{URL: "http://127.0.0.1:1", CoverArtURL: "http://127.0.0.1:1"}

// env is a test's config, caches, and directories.
type env struct {
	dir    string
	config string
	root   string
}

// newEnv makes a config with a root, and points the XDG directories into
// the test's directory.
func newEnv(t *testing.T) *env {
	t.Helper()
	dir, err := filepath.EvalSymlinks(t.TempDir())
	assert.NoError(t, err)
	e := &env{dir: dir, config: filepath.Join(dir, "config.toml"), root: filepath.Join(dir, "music")}
	assert.NoError(t, os.MkdirAll(e.root, 0o755))
	_, err = marker.Write(e.root, marker.Library, marker.LibraryContent)
	assert.NoError(t, err)
	t.Setenv("XDG_CACHE_HOME", filepath.Join(dir, "cache"))
	t.Setenv("XDG_STATE_HOME", filepath.Join(dir, "state"))
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(dir, "xdg-config"))
	e.writeConfig(t, "")
	return e
}

// writeConfig writes the config: the root plus extra TOML.
func (e *env) writeConfig(t *testing.T, extra string) {
	t.Helper()
	text := fmt.Sprintf("[paths]\nroot = %q\n%s", e.root, extra)
	assert.NoError(t, os.WriteFile(e.config, []byte(text), 0o644))
}

// cmd runs turnip with the env's config, in process, without a terminal.
func (e *env) cmd(t *testing.T, args ...string) (int, string, string) {
	t.Helper()
	var stdout, stderr bytes.Buffer
	code := Run(context.Background(), append([]string{"--config", e.config}, args...),
		IO{Stdout: &stdout, Stderr: &stderr, MusicBrainz: mbService})
	return code, stdout.String(), stderr.String()
}

// answer runs turnip in process as if on a terminal, feeding input.
func (e *env) answer(t *testing.T, input string, args ...string) (int, string, string) {
	t.Helper()
	var stdout, stderr bytes.Buffer
	code := Run(context.Background(), append([]string{"--config", e.config}, args...),
		IO{Stdin: strings.NewReader(input), Stdout: &stdout, Stderr: &stderr, TTY: true, MusicBrainz: mbService})
	return code, stdout.String(), stderr.String()
}

// crashAt runs turnip in a subprocess on a terminal that is killed with
// SIGKILL at a crash point, and checks that it died there.
func (e *env) crashAt(t *testing.T, point, input string, args ...string) string {
	t.Helper()
	cmd := exec.Command(os.Args[0], append([]string{"--config", e.config}, args...)...)
	cmd.Env = append(os.Environ(), "TURNIP_TEST_MAIN=1", "TURNIP_TEST_CRASH="+point, "TURNIP_TEST_TTY=1",
		"TURNIP_TEST_MB_URL="+mbService.URL, "TURNIP_TEST_CAA_URL="+mbService.CoverArtURL)
	cmd.Stdin = strings.NewReader(input)
	out, err := cmd.CombinedOutput()
	exit, ok := err.(*exec.ExitError)
	assert.True(t, ok, "turnip was not killed: %v\n%s", err, out)
	status, _ := exit.Sys().(syscall.WaitStatus)
	assert.True(t, status.Signaled() && status.Signal() == syscall.SIGKILL, "turnip did not die at %s: %v\n%s", point, err, out)
	return string(out)
}

// interruptAt runs turnip in a subprocess on a terminal that gets SIGINT,
// as from ^C, at a point, and returns its exit code and output.
func (e *env) interruptAt(t *testing.T, point, input string, args ...string) (int, string) {
	t.Helper()
	cmd := exec.Command(os.Args[0], append([]string{"--config", e.config}, args...)...)
	cmd.Env = append(os.Environ(), "TURNIP_TEST_MAIN=1", "TURNIP_TEST_INTERRUPT="+point, "TURNIP_TEST_TTY=1",
		"TURNIP_TEST_MB_URL="+mbService.URL, "TURNIP_TEST_CAA_URL="+mbService.CoverArtURL)
	cmd.Stdin = strings.NewReader(input)
	out, err := cmd.CombinedOutput()
	code := 0
	if exit, ok := err.(*exec.ExitError); ok {
		code = exit.ExitCode()
	} else {
		assert.NoError(t, err)
	}
	return code, string(out)
}

// rip writes an album of n tracks under dir/rips/rel and returns its
// directory. extra tags replace or add to the defaults on every track; an
// empty value drops the tag.
func (e *env) rip(t *testing.T, rel string, n int, extra ...string) string {
	t.Helper()
	dir := filepath.Join(e.dir, "rips", rel)
	writeAlbum(t, dir, n, extra...)
	return dir
}

// libraryAlbum writes an album into the library as writeAlbum does, with
// a turnip.toml for a local album, which makes the directory an album.
func libraryAlbum(t *testing.T, dir string, n int, extra ...string) {
	t.Helper()
	writeAlbum(t, dir, n, extra...)
	fixture.WriteFile(t, filepath.Join(dir, "turnip.toml"), []byte("mb_release = \"\"\n"))
}

// writeAlbum writes n generated tracks into dir, named and tagged as a rip
// might be.
func writeAlbum(t *testing.T, dir string, n int, extra ...string) []string {
	t.Helper()
	var names []string
	for i := 1; i <= n; i++ {
		name := fmt.Sprintf("%02d song%d.flac", i, i)
		kv := []string{"ALBUMARTIST", "Artist", "ALBUM", "Album", "DATE", "2000",
			"TITLE", fmt.Sprintf("Song %d", i), "ARTIST", "Artist", "TRACKNUMBER", fmt.Sprint(i)}
		for j := 0; j+1 < len(extra); j += 2 {
			value := strings.ReplaceAll(extra[j+1], "{n}", strconv.Itoa(i))
			if k := slices.Index(kv, extra[j]); k >= 0 && k%2 == 0 {
				kv[k+1] = value
			} else {
				kv = append(kv, extra[j], value)
			}
		}
		var kept []string
		for j := 0; j+1 < len(kv); j += 2 {
			if kv[j+1] != "" {
				kept = append(kept, kv[j], kv[j+1])
			}
		}
		fixture.FLAC{Tags: fixture.Tags(kept...), Tone: 300 + 37*i}.Write(t, filepath.Join(dir, name))
		names = append(names, name)
	}
	return names
}

// hashTree hashes every file under dir, by relative path.
func hashTree(t *testing.T, dir string) map[string]string {
	t.Helper()
	out := map[string]string{}
	err := filepath.Walk(dir, func(path string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		if info.Mode().IsRegular() {
			rel, _ := filepath.Rel(dir, path)
			out[rel], _, err = fsafe.Hash(path)
		}
		return err
	})
	assert.NoError(t, err)
	return out
}

// dirNames lists a directory's entries by name.
func dirNames(t *testing.T, dir string) []string {
	t.Helper()
	entries, err := os.ReadDir(dir)
	assert.NoError(t, err)
	var out []string
	for _, e := range entries {
		out = append(out, e.Name())
	}
	return out
}

// readTags reads one file's tags.
func readTags(t *testing.T, path string) map[string][]string {
	t.Helper()
	f, err := tags.Read(path)
	assert.NoError(t, err)
	return f.Tags
}

func readFile(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	assert.NoError(t, err)
	return string(data)
}

// editStep is what the test editor does on one invocation: apply each
// replacement once, failing when its text is not in the document.
type editStep struct {
	Replace [][2]string `json:"replace"`
}

// editor makes $EDITOR the test binary, which applies one step per
// invocation and keeps a copy of each document it was given. It returns
// a function for the document seen at invocation n (from 0), or "" if the
// editor did not run that often.
func editor(t *testing.T, steps ...editStep) func(n int) string {
	t.Helper()
	dir := t.TempDir()
	file := filepath.Join(dir, "steps.json")
	data, err := json.Marshal(steps)
	assert.NoError(t, err)
	assert.NoError(t, os.WriteFile(file, data, 0o644))
	t.Setenv("EDITOR", fmt.Sprintf("'%s' --turnip-test-editor '%s'", os.Args[0], file))
	return func(n int) string {
		data, err := os.ReadFile(fmt.Sprintf("%s.seen.%d", file, n))
		if err != nil {
			return ""
		}
		return string(data)
	}
}

// replace is one editStep.
func replace(pairs ...string) editStep {
	var s editStep
	for i := 0; i+1 < len(pairs); i += 2 {
		s.Replace = append(s.Replace, [2]string{pairs[i], pairs[i+1]})
	}
	return s
}

// testEditor is the test binary acting as $EDITOR on doc.
func testEditor(stepsFile, doc string) int {
	var steps []editStep
	data, err := os.ReadFile(stepsFile)
	if err == nil {
		err = json.Unmarshal(data, &steps)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 3
	}
	n := 0
	if data, err := os.ReadFile(stepsFile + ".n"); err == nil {
		n, _ = strconv.Atoi(string(data))
	}
	if err := os.WriteFile(stepsFile+".n", []byte(strconv.Itoa(n+1)), 0o644); err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 3
	}
	text, err := os.ReadFile(doc)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 3
	}
	if err := os.WriteFile(fmt.Sprintf("%s.seen.%d", stepsFile, n), text, 0o644); err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 3
	}
	if n >= len(steps) {
		return 0
	}
	out := string(text)
	for _, r := range steps[n].Replace {
		if !strings.Contains(out, r[0]) {
			fmt.Fprintf(os.Stderr, "test editor: document lacks %q\n", r[0])
			return 3
		}
		out = strings.Replace(out, r[0], r[1], 1)
	}
	if err := os.WriteFile(doc, []byte(out), 0o600); err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 3
	}
	return 0
}

// squash collapses runs of spaces, for checking aligned screen lines.
func squash(s string) string {
	return strings.Join(strings.FieldsFunc(s, func(r rune) bool { return r == ' ' }), " ")
}
