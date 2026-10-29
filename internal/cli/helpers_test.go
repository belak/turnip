package cli

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/alecthomas/assert/v2"

	"github.com/belak/turnip/internal/catalog"
	"github.com/belak/turnip/internal/db"
	"github.com/belak/turnip/internal/fixture"
	"github.com/belak/turnip/internal/flac"
	"github.com/belak/turnip/internal/fsafe"
	"github.com/belak/turnip/internal/meta"
	"github.com/belak/turnip/internal/tags"
)

// mbService is the MusicBrainz service every test run talks to. Nothing
// listens there, so no test reaches the real service.
var mbService = &MusicBrainz{URL: "http://127.0.0.1:1"}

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

// local writes an album of n tracks under the master at rel, named and
// tagged as a rip might be, and records it as a local album.
func (e *env) local(t *testing.T, rel string, n int, extra ...string) {
	t.Helper()
	ctx := context.Background()
	d, err := db.Open(ctx, filepath.Join(e.dir, "data", "turnip", "turnip.db"))
	assert.NoError(t, err)
	defer d.Close()
	na := catalog.NewAlbum{Path: rel}
	for i := 1; i <= n; i++ {
		name := fmt.Sprintf("%02d song%d.flac", i, i)
		abs := filepath.Join(e.master, rel, name)
		kv := []string{"ALBUMARTIST", "Artist", "ALBUM", "Album", "DATE", "2000",
			"TITLE", fmt.Sprintf("Song %d", i), "ARTIST", "Artist", "TRACKNUMBER", fmt.Sprint(i)}
		for j := 0; j+1 < len(extra); j += 2 {
			if k := slices.Index(kv, extra[j]); k >= 0 && k%2 == 0 {
				kv[k+1] = extra[j+1]
			} else {
				kv = append(kv, extra[j], extra[j+1])
			}
		}
		fixture.FLAC{Tags: fixture.Tags(kv...), Tone: 300 + 37*i}.Write(t, abs)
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
