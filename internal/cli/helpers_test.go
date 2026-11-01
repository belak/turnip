package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"

	"github.com/alecthomas/assert/v2"

	"github.com/belak/turnip/internal/catalog"
	"github.com/belak/turnip/internal/crash"
	"github.com/belak/turnip/internal/db"
	"github.com/belak/turnip/internal/fixture"
	"github.com/belak/turnip/internal/flac"
	"github.com/belak/turnip/internal/fsafe"
	"github.com/belak/turnip/internal/meta"
	"github.com/belak/turnip/internal/tags"
)

// TestMain lets the test binary act as turnip in a subprocess, so tests
// can kill it with SIGKILL at a crash point.
func TestMain(m *testing.M) {
	if len(os.Args) == 4 && os.Args[1] == "--turnip-test-editor" {
		os.Exit(testEditor(os.Args[2], os.Args[3]))
	}
	if os.Getenv("TURNIP_TEST_MAIN") == "1" {
		if point := os.Getenv("TURNIP_TEST_CRASH"); point != "" {
			// point@n kills at the nth time the point is reached.
			point, nth, _ := strings.Cut(point, "@")
			left, _ := strconv.Atoi(nth)
			crash.SetHook(func(p string) {
				if p != point {
					return
				}
				if left--; left <= 0 {
					_ = syscall.Kill(os.Getpid(), syscall.SIGKILL)
				}
			})
		}
		os.Exit(Run(context.Background(), os.Args[1:], IO{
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

// crashAt runs turnip in a subprocess that is killed with SIGKILL at a
// crash point, and checks that it died there. A point of "name@n" kills
// at the nth time name is reached.
func (e *env) crashAt(t *testing.T, point, input string, args ...string) string {
	t.Helper()
	cmd := exec.Command(os.Args[0], append([]string{"--config", e.config}, args...)...)
	cmd.Env = append(os.Environ(), "TURNIP_TEST_MAIN=1", "TURNIP_TEST_CRASH="+point, "TURNIP_TEST_TTY=1",
		"XDG_DATA_HOME="+filepath.Join(e.dir, "data"),
		"TURNIP_TEST_MB_URL="+mbService.URL, "TURNIP_TEST_CAA_URL="+mbService.CoverArtURL)
	cmd.Stdin = strings.NewReader(input)
	out, err := cmd.CombinedOutput()
	exit, ok := err.(*exec.ExitError)
	assert.True(t, ok, "turnip was not killed: %v\n%s", err, out)
	status, _ := exit.Sys().(syscall.WaitStatus)
	assert.True(t, status.Signaled() && status.Signal() == syscall.SIGKILL, "turnip did not die at %s: %v\n%s", point, err, out)
	return string(out)
}

// rip writes an album of n tracks outside the master, under dir/rips/rel,
// and returns its directory. extra tags replace or add to the defaults on
// every track.
func (e *env) rip(t *testing.T, rel string, n int, extra ...string) string {
	t.Helper()
	dir := filepath.Join(e.dir, "rips", rel)
	writeAlbum(t, dir, n, extra...)
	real, err := filepath.EvalSymlinks(dir)
	assert.NoError(t, err)
	return real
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
			if k := slices.Index(kv, extra[j]); k >= 0 && k%2 == 0 {
				kv[k+1] = extra[j+1]
			} else {
				kv = append(kv, extra[j], extra[j+1])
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

// cmd runs turnip with the env's config, in process, without a terminal.
func (e *env) cmd(t *testing.T, args ...string) (int, string, string) {
	t.Helper()
	return run(t, append([]string{"--config", e.config}, args...)...)
}

// answer runs turnip in process as if on a terminal, feeding input.
func (e *env) answer(t *testing.T, input string, args ...string) (int, string, string) {
	t.Helper()
	var stdout, stderr bytes.Buffer
	code := Run(context.Background(), append([]string{"--config", e.config}, args...),
		IO{Stdin: strings.NewReader(input), Stdout: &stdout, Stderr: &stderr, TTY: true, MusicBrainz: mbService})
	return code, stdout.String(), stderr.String()
}

// cancelAt runs turnip in process as if on a terminal whose input never
// arrives, and cancels its context once stderr shows prompt, as Ctrl-C at
// that prompt would.
func (e *env) cancelAt(t *testing.T, prompt string, args ...string) (int, string, string) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	stdin, input := io.Pipe()
	t.Cleanup(func() { _ = input.Close() })
	var stdout bytes.Buffer
	stderr := &cancelWriter{at: prompt, cancel: cancel}
	code := Run(ctx, append([]string{"--config", e.config}, args...),
		IO{Stdin: stdin, Stdout: &stdout, Stderr: stderr, TTY: true, MusicBrainz: mbService})
	assert.Contains(t, stderr.buf.String(), prompt, "the prompt was never shown")
	return code, stdout.String(), stderr.buf.String()
}

// cancelWriter collects output and calls cancel once it contains at.
type cancelWriter struct {
	buf    bytes.Buffer
	at     string
	cancel func()
}

func (w *cancelWriter) Write(p []byte) (int, error) {
	w.buf.Write(p)
	if strings.Contains(w.buf.String(), w.at) {
		w.cancel()
	}
	return len(p), nil
}

// local writes an album of n tracks under the master at rel, named and
// tagged as a rip might be, and records it as a local album.
func (e *env) local(t *testing.T, rel string, n int, extra ...string) {
	t.Helper()
	e.record(t, rel, writeAlbum(t, filepath.Join(e.master, rel), n, extra...))
}

// record records the named files under the master at rel as a local
// album, with the values their tags give.
func (e *env) record(t *testing.T, rel string, names []string) {
	t.Helper()
	ctx := context.Background()
	d, err := db.Open(ctx, filepath.Join(e.dir, "data", "turnip", "turnip.db"))
	assert.NoError(t, err)
	defer d.Close()
	na := catalog.NewAlbum{Path: rel}
	for _, name := range names {
		abs := filepath.Join(e.master, rel, name)
		f, err := tags.Read(abs)
		assert.NoError(t, err)
		id, err := flac.AudioIdentity(ctx, abs)
		assert.NoError(t, err)
		na.Tracks = append(na.Tracks, catalog.NewTrack{
			File: name, AudioID: id, Length: f.Audio.Length,
			SampleRate: f.Audio.SampleRate, BitDepth: f.Audio.BitDepth, Channels: f.Audio.Channels,
			Fields: catalog.Classify(meta.Values{}, meta.FromTags(f.Tags)),
		})
	}
	_, err = catalog.AddAlbum(ctx, d.Q, na)
	assert.NoError(t, err)
}

// snapshot hashes every file under the master except .turnip.
func (e *env) snapshot(t *testing.T) map[string]string {
	t.Helper()
	out := map[string]string{}
	err := filepath.Walk(e.master, func(path string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		if info.IsDir() && info.Name() == fsafe.StateDir {
			return filepath.SkipDir
		}
		if info.Mode().IsRegular() {
			rel, _ := filepath.Rel(e.master, path)
			out[rel], _, err = fsafe.Hash(path)
		}
		return err
	})
	assert.NoError(t, err)
	return out
}

func (e *env) exists(rel string) bool {
	_, err := os.Lstat(filepath.Join(e.master, rel))
	return err == nil
}

func removeAll(path string) error { return os.RemoveAll(path) }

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
