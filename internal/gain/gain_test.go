package gain_test

import (
	"context"
	"flag"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/alecthomas/assert/v2"

	"github.com/belak/turnip/internal/cache"
	"github.com/belak/turnip/internal/fixture"
	"github.com/belak/turnip/internal/gain"
	"github.com/belak/turnip/internal/inspect"
	"github.com/belak/turnip/internal/intent"
	"github.com/belak/turnip/internal/meta"
	"github.com/belak/turnip/internal/retag"
	"github.com/belak/turnip/internal/review"
	"github.com/belak/turnip/internal/rsgain"
	"github.com/belak/turnip/internal/tags"
)

var update = flag.Bool("update", false, "rewrite golden files")

func file(name, id string, kv ...string) inspect.File {
	t := map[string][]string{}
	for i := 0; i+1 < len(kv); i += 2 {
		t[kv[i]] = append(t[kv[i]], kv[i+1])
	}
	return inspect.File{Name: name, AudioID: id, Tags: t, Values: meta.FromTags(t), Audio: tags.Audio{Length: 2 * time.Second}}
}

const (
	idA = "9f86d081884c7d659a2feaa0c55ad015"
	idB = "60303ae22b998861bce3b28f33eec1be"
)

func album() *inspect.Album {
	return &inspect.Album{Dir: "/music/A/B", Files: []inspect.File{
		file("01.flac", idA, "TITLE", "One", "TRACKNUMBER", "1", "ALBUM", "B", "ALBUMARTIST", "A"),
		file("02.flac", idB, "TITLE", "Two", "TRACKNUMBER", "2", "ALBUM", "B", "ALBUMARTIST", "A",
			"REPLAYGAIN_TRACK_GAIN", "-1.00 dB", "REPLAYGAIN_REFERENCE_LOUDNESS", "89 dB"),
	}}
}

func measured(album bool) map[string]gain.Measurement {
	a := gain.Value{Gain: -5.01, Peak: 0.24411}
	b := gain.Value{Gain: -5.04, Peak: 0.24411}
	if album {
		return map[string]gain.Measurement{gain.Key([]string{idB, idA}, true): {
			Settings: rsgain.Settings(true), Tracks: map[string]gain.Value{idA: a, idB: b}, Album: &gain.Value{Gain: -5.02, Peak: 0.24411},
		}}
	}
	return map[string]gain.Measurement{
		gain.Key([]string{idA}, false): {Tracks: map[string]gain.Value{idA: a}},
		gain.Key([]string{idB}, false): {Tracks: map[string]gain.Value{idB: b}},
	}
}

// applied returns the album with a plan's edits applied, as the executor
// writes them.
func applied(a *inspect.Album, p *gain.Plan) *inspect.Album {
	out := &inspect.Album{Dir: a.Dir}
	for _, f := range a.Files {
		for _, e := range p.Edits {
			if e.Name == f.Name {
				f.Tags = e.Change.Apply(f.Tags)
			}
		}
		out.Files = append(out.Files, f)
	}
	return out
}

func TestMake(t *testing.T) {
	var golden strings.Builder
	record := func(name string, p *gain.Plan) {
		var b strings.Builder
		review.Render(&b, &p.Screen, review.Options{})
		golden.WriteString("=== " + name + "\n" + b.String() + "\n")
	}

	t.Run("nothing cached measures the album", func(t *testing.T) {
		in := gain.Input{Album: album()}
		assert.Equal(t, []string{gain.Key([]string{idA, idB}, true)}, gain.Needs(in))
		p := gain.Make(in)
		record(t.Name(), p)
		assert.Equal(t, []gain.Job{{Key: gain.Key([]string{idA, idB}, true), Files: []string{"01.flac", "02.flac"}, Album: true}}, p.Measure)
		assert.Equal(t, 0, len(p.Edits))
		assert.Equal(t, "ReplayGain: will measure 2 tracks (album gain)", p.Summary)
	})

	for _, mode := range []intent.Mode{"", intent.ModeTrack} {
		name := map[intent.Mode]string{"": "album", intent.ModeTrack: "track"}[mode]
		t.Run("cached, "+name+" mode", func(t *testing.T) {
			in := gain.Input{Album: album(), Mode: mode, Measured: measured(mode == "")}
			p := gain.Make(in)
			record(t.Name(), p)
			assert.Equal(t, 0, len(p.Measure))
			assert.Equal(t, 2, len(p.Edits))
			for _, e := range p.Edits {
				assert.Zero(t, e.Change.Text, "gain leaves the text tags alone")
				_, hasAlbum := e.Change.Gain["REPLAYGAIN_ALBUM_GAIN"]
				assert.Equal(t, mode == "", hasAlbum)
			}
			in.Album = applied(in.Album, p)
			again := gain.Make(in)
			assert.False(t, again.Changes(), "idempotent")
			assert.Equal(t, "ReplayGain: up to date ("+map[intent.Mode]string{"": "album gain", intent.ModeTrack: "track gain"}[mode]+")", again.Summary)
		})
	}

	t.Run("track mode measures only the files it lacks", func(t *testing.T) {
		m := measured(false)
		delete(m, gain.Key([]string{idB}, false))
		p := gain.Make(gain.Input{Album: album(), Mode: intent.ModeTrack, Measured: m})
		assert.Equal(t, []gain.Job{{Files: []string{"02.flac"}}}, p.Measure)
	})

	t.Run("the key follows the audio, not the names", func(t *testing.T) {
		a := album()
		a.Files[0].Name, a.Files[1].Name = "x.flac", "y.flac"
		assert.Equal(t, gain.Needs(gain.Input{Album: album()}), gain.Needs(gain.Input{Album: a}))
		a.Files[0].AudioID = idB
		assert.NotEqual(t, gain.Needs(gain.Input{Album: album()}), gain.Needs(gain.Input{Album: a}))
	})

	path := filepath.Join("testdata", "plans.golden")
	if *update {
		assert.NoError(t, os.MkdirAll("testdata", 0o755))
		assert.NoError(t, os.WriteFile(path, []byte(golden.String()), 0o644))
	}
	want, err := os.ReadFile(path)
	assert.NoError(t, err)
	assert.Equal(t, string(want), golden.String())
}

// TestApply measures real files with rsgain, writes the tags, and plans
// again from the cache: nothing to do, and nothing measured.
func TestApply(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	fixture.FLAC{Tags: fixture.Tags("TITLE", "One"), Tone: 440}.Write(t, filepath.Join(dir, "01.flac"))
	fixture.FLAC{Tags: fixture.Tags("TITLE", "Two"), Tone: 660}.Write(t, filepath.Join(dir, "02.flac"))
	c := cache.Cache{Dir: t.TempDir()}

	for _, mode := range []intent.Mode{"", intent.ModeTrack, ""} {
		a, err := inspect.Read(ctx, dir, inspect.Options{})
		assert.NoError(t, err)
		in := gain.Input{Album: a, Mode: mode}
		in.Measured, err = gain.Load(c, gain.Needs(in))
		assert.NoError(t, err)
		p := gain.Make(in)
		ex := &gain.Executor{Cache: c, RSGain: rsgain.Helper{}, Writer: &retag.Writer{}}
		_, err = ex.Apply(ctx, in, p)
		assert.NoError(t, err)

		got, err := tags.Read(filepath.Join(dir, "01.flac"))
		assert.NoError(t, err)
		assert.Equal(t, []string{"One"}, got.Tags["TITLE"])
		assert.NotZero(t, got.Tags["REPLAYGAIN_TRACK_GAIN"])
		_, hasAlbum := got.Tags["REPLAYGAIN_ALBUM_GAIN"]
		assert.Equal(t, mode == "", hasAlbum, "mode %q", mode)

		a, err = inspect.Read(ctx, dir, inspect.Options{})
		assert.NoError(t, err)
		in = gain.Input{Album: a, Mode: mode}
		in.Measured, err = gain.Load(c, gain.Needs(in))
		assert.NoError(t, err)
		assert.False(t, gain.Make(in).Changes(), "mode %q", mode)
	}
}
