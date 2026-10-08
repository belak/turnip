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

	"github.com/belak/turnip/internal/crash"
	"github.com/belak/turnip/internal/fixture"
	"github.com/belak/turnip/internal/fsafe"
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
			name, nth := point, 1
			if n, c, ok := strings.Cut(point, ":"); ok {
				name = n
				nth, _ = strconv.Atoi(c)
			}
			seen := 0
			crash.SetHook(func(p string) {
				if p != name {
					return
				}
				if seen++; seen == nth {
					_ = syscall.Kill(os.Getpid(), syscall.SIGKILL)
				}
			})
		}
		os.Exit(Run(context.Background(), os.Args[1:], IO{
			Stdin: os.Stdin, Stdout: os.Stdout, Stderr: os.Stderr,
			TTY:         os.Getenv("TURNIP_TEST_TTY") == "1",
			MusicBrainz: &MusicBrainz{URL: os.Getenv("TURNIP_TEST_MB_URL")},
		}))
	}
	os.Exit(m.Run())
}

// mbService is the MusicBrainz service every test run talks to. By
// default nothing listens there, so no test reaches the real service;
// tests that need releases start a fake one with newMBServer.
var mbService = &MusicBrainz{URL: "http://127.0.0.1:1"}

// cmd runs turnip with the env's config, in process.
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

// crashAt runs turnip in a subprocess that is killed with SIGKILL at a
// crash point, and checks that it died there.
func (e *env) crashAt(t *testing.T, point, input string, args ...string) string {
	t.Helper()
	cmd := exec.Command(os.Args[0], append([]string{"--config", e.config}, args...)...)
	cmd.Env = append(os.Environ(), "TURNIP_TEST_MAIN=1", "TURNIP_TEST_CRASH="+point, "TURNIP_TEST_TTY=1",
		"XDG_DATA_HOME="+filepath.Join(e.dir, "data"), "TURNIP_TEST_MB_URL="+mbService.URL)
	cmd.Stdin = strings.NewReader(input)
	out, err := cmd.CombinedOutput()
	exit, ok := err.(*exec.ExitError)
	assert.True(t, ok, "turnip was not killed: %v\n%s", err, out)
	status, _ := exit.Sys().(syscall.WaitStatus)
	assert.True(t, status.Signaled() && status.Signal() == syscall.SIGKILL, "turnip did not die at %s: %v\n%s", point, err, out)
	return string(out)
}

func (e *env) initRoot(t *testing.T) {
	t.Helper()
	code, stdout, stderr := e.cmd(t, "doctor", "--init-root", e.master)
	assert.Equal(t, exitOK, code, "stdout: %s\nstderr: %s", stdout, stderr)
}

// albumOpts customizes a generated album.
type albumOpts struct {
	artist, title, date string
	tracks              int
	// extra tags on every track, as key/value pairs; a key already set is
	// replaced.
	extra []string
	// beets adds the duplicate tag names beets' mediafile wrote.
	beets bool
	// discs puts tracks in CD1/CD2 subdirectories, split evenly.
	discs int
	cover int
	tone  int
	// sidecars adds rip.log and an .lrc paired with the first track.
	sidecars bool
	// names replaces the file names; drop lists tags to leave out.
	names []string
	drop  []string
	// trackExtra adds tags to track i (from 1), after extra.
	trackExtra func(i int) []string
	// format sets track i's sample rate and bit depth, default 44.1 kHz
	// and 16-bit.
	format func(i int) (rate, depth int)
}

// album writes a generated album under the master at rel and returns the
// track paths, relative to the master.
func (e *env) album(t *testing.T, rel string, o albumOpts) []string {
	t.Helper()
	return e.albumAt(t, e.master, rel, o)
}

// albumAt writes a generated album under base at rel and returns the
// track paths, relative to base.
func (e *env) albumAt(t *testing.T, base, rel string, o albumOpts) []string {
	t.Helper()
	if o.artist == "" {
		o.artist = "Artist"
	}
	if o.title == "" {
		o.title = "Album"
	}
	if o.date == "" {
		o.date = "2000"
	}
	if o.tracks == 0 {
		o.tracks = 2
	}
	if o.tone == 0 {
		o.tone = 300
	}
	var out []string
	for i := 1; i <= o.tracks; i++ {
		disc, number, dir := 1, i, rel
		if o.discs > 1 {
			per := o.tracks / o.discs
			disc, number = (i-1)/per+1, (i-1)%per+1
			dir = filepath.Join(rel, fmt.Sprintf("CD%d", disc))
		}
		title := fmt.Sprintf("Song %d", i)
		kv := []string{
			"ALBUMARTIST", o.artist, "ALBUM", o.title, "DATE", o.date, "TITLE", title,
			"ARTIST", o.artist, "TRACKNUMBER", strconv.Itoa(number), "DISCNUMBER", strconv.Itoa(disc),
		}
		if o.beets {
			kv = append(kv, "ALBUM ARTIST", o.artist, "DISC", strconv.Itoa(disc), "TRACK", strconv.Itoa(number),
				"YEAR", o.date, "REPLAYGAIN_TRACK_GAIN", "-7.00 dB")
		}
		extra := o.extra
		if o.trackExtra != nil {
			extra = append(slices.Clone(extra), o.trackExtra(i)...)
		}
		for j := 0; j+1 < len(extra); j += 2 {
			if k := slices.Index(kv, extra[j]); k >= 0 && k%2 == 0 {
				kv[k+1] = extra[j+1]
				continue
			}
			kv = append(kv, extra[j], extra[j+1])
		}
		var kept []string
		for j := 0; j+1 < len(kv); j += 2 {
			if !slices.Contains(o.drop, kv[j]) {
				kept = append(kept, kv[j], kv[j+1])
			}
		}
		kv = kept
		name := fmt.Sprintf("%02d. %s.flac", number, title)
		if o.discs > 1 {
			name = fmt.Sprintf("%02d %s.flac", number, title)
		}
		path := filepath.Join(dir, name)
		if o.names != nil {
			path = filepath.Join(dir, o.names[i-1])
		}
		f := fixture.FLAC{Tags: fixture.Tags(kv...), CoverWidth: o.cover, Tone: o.tone + 37*i}
		if o.format != nil {
			f.SampleRate, f.BitDepth = o.format(i)
		}
		f.Write(t, filepath.Join(base, path))
		out = append(out, path)
	}
	if o.sidecars {
		fixture.WriteFile(t, filepath.Join(base, rel, "rip.log"), []byte("log"))
		lrc := strings.TrimSuffix(out[0], ".flac") + ".lrc"
		fixture.WriteFile(t, filepath.Join(base, lrc), []byte("[00:00]la"))
	}
	return out
}

// readTags reads a master file's tags.
func (e *env) readTags(t *testing.T, rel string) map[string][]string {
	t.Helper()
	f, err := tags.Read(filepath.Join(e.master, rel))
	assert.NoError(t, err)
	return f.Tags
}

// snapshot hashes every file under the master except .turnip.
func (e *env) snapshot(t *testing.T) map[string]string {
	t.Helper()
	out := map[string]string{}
	err := filepath.Walk(e.master, func(path string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		if info.IsDir() && info.Name() == ".turnip" {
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

// staging lists entries left in the master's staging directory.
func (e *env) staging(t *testing.T) []string {
	t.Helper()
	entries, err := os.ReadDir(filepath.Join(e.master, ".turnip", "staging"))
	if os.IsNotExist(err) {
		return nil
	}
	assert.NoError(t, err)
	var out []string
	for _, en := range entries {
		out = append(out, en.Name())
	}
	return out
}

func keys(m map[string]string) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	slices.Sort(out)
	return out
}

// runCtx runs turnip in process with a context, as if not on a terminal.
func runCtx(t *testing.T, ctx context.Context, args ...string) (int, string, string) {
	t.Helper()
	var stdout, stderr bytes.Buffer
	code := Run(ctx, args, IO{Stdout: &stdout, Stderr: &stderr, MusicBrainz: mbService})
	return code, stdout.String(), stderr.String()
}

// setCancelHook cancels at the first crash point named point, as Ctrl-C
// would.
func setCancelHook(t *testing.T, point string, cancel func()) {
	t.Helper()
	crash.SetHook(func(p string) {
		if p == point {
			cancel()
		}
	})
	t.Cleanup(func() { crash.SetHook(nil) })
}

// answerCtx runs turnip in process on a terminal with a context.
func answerCtx(t *testing.T, ctx context.Context, e *env, input string, args ...string) (int, string, string) {
	t.Helper()
	var stdout, stderr bytes.Buffer
	code := Run(ctx, append([]string{"--config", e.config}, args...),
		IO{Stdin: strings.NewReader(input), Stdout: &stdout, Stderr: &stderr, TTY: true, MusicBrainz: mbService})
	return code, stdout.String(), stderr.String()
}

// sideEffectReader answers prompts from lines, running before (if set)
// just before handing out the line at that index, as an outside change
// made while the user reads the proposal.
type sideEffectReader struct {
	lines  []string
	before map[int]func()
	n      int
	buf    []byte
}

func (r *sideEffectReader) Read(p []byte) (int, error) {
	if len(r.buf) == 0 {
		if r.n >= len(r.lines) {
			return 0, io.EOF
		}
		if f := r.before[r.n]; f != nil {
			f()
		}
		r.buf = []byte(r.lines[r.n] + "\n")
		r.n++
	}
	n := copy(p, r.buf)
	r.buf = r.buf[n:]
	return n, nil
}

// answerWith runs turnip on a terminal reading from r.
func (e *env) answerWith(t *testing.T, r io.Reader, args ...string) (int, string, string) {
	t.Helper()
	var stdout, stderr bytes.Buffer
	code := Run(context.Background(), append([]string{"--config", e.config}, args...),
		IO{Stdin: r, Stdout: &stdout, Stderr: &stderr, TTY: true, MusicBrainz: mbService})
	return code, stdout.String(), stderr.String()
}

// setHook runs f at the first crash point named point, in process.
func setHook(t *testing.T, point string, f func()) {
	t.Helper()
	done := false
	crash.SetHook(func(p string) {
		if p == point && !done {
			done = true
			f()
		}
	})
	t.Cleanup(func() { crash.SetHook(nil) })
}

// sameSizeEdit changes a track's title to another of the same length and
// puts its mtime back, so only a reread can see it.
func (e *env) sameSizeEdit(t *testing.T, rel, title string) {
	t.Helper()
	sameSizeEditAt(t, filepath.Join(e.master, rel), title)
}

// sameSizeEditAt is sameSizeEdit on any path.
func sameSizeEditAt(t *testing.T, path, title string) {
	t.Helper()
	info, err := os.Stat(path)
	assert.NoError(t, err)
	out, err := exec.Command("metaflac", "--remove-tag=TITLE", "--set-tag=TITLE="+title, path).CombinedOutput()
	assert.NoError(t, err, string(out))
	assert.NoError(t, os.Chtimes(path, info.ModTime(), info.ModTime()))
	after, err := os.Stat(path)
	assert.NoError(t, err)
	assert.Equal(t, info.Size(), after.Size())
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
func (e *env) editor(t *testing.T, steps ...editStep) func(n int) string {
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
