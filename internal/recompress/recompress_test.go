package recompress_test

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/alecthomas/assert/v2"

	"github.com/belak/turnip/internal/cache"
	"github.com/belak/turnip/internal/fixture"
	"github.com/belak/turnip/internal/flac"
	"github.com/belak/turnip/internal/inspect"
	"github.com/belak/turnip/internal/recompress"
	"github.com/belak/turnip/internal/review"
	"github.com/belak/turnip/internal/tags"
	"github.com/belak/turnip/internal/testkit"
)

const (
	idA = "9f86d081884c7d659a2feaa0c55ad015"
	idB = "60303ae22b998861bce3b28f33eec1be"
)

var args = []string{"-8"}

func album() *inspect.Album {
	return testkit.Album("/music/A/B",
		testkit.FileWithID("01.flac", idA, "TITLE", "One", "TRACKNUMBER", "1", "ALBUM", "B", "ALBUMARTIST", "A"),
		testkit.FileWithID("02.flac", idB, "TITLE", "Two", "TRACKNUMBER", "2", "ALBUM", "B", "ALBUMARTIST", "A"),
	)
}

func TestMake(t *testing.T) {
	var golden strings.Builder
	record := func(name string, p *recompress.Plan) {
		var b strings.Builder
		review.Render(&b, &p.Screen, review.Options{})
		golden.WriteString("=== " + name + "\n" + b.String() + "\n")
	}
	sizes := map[string]int64{"01.flac": 20_000_000, "02.flac": 30_000_000}

	t.Run("unchecked files are encoded", func(t *testing.T) {
		p := recompress.Make(recompress.Input{Album: album(), Args: args, AudioSizes: sizes})
		record(t.Name(), p)
		assert.Equal(t, 2, len(p.Jobs))
		assert.Equal(t, "not checked with flac -8", p.Jobs[0].Reason)
		assert.Equal(t, int64(20_000_000), p.Jobs[0].AudioSize)
	})

	t.Run("a file at its settled size is left alone", func(t *testing.T) {
		checked := map[string]recompress.Entry{
			recompress.Key(idA, args): {Settings: "flac -8", AudioSize: 20_000_000},
			recompress.Key(idB, args): {Settings: "flac -8", AudioSize: 29_000_000},
		}
		p := recompress.Make(recompress.Input{Album: album(), Args: args, AudioSizes: sizes, Checked: checked})
		record(t.Name(), p)
		assert.Equal(t, 1, len(p.Jobs))
		assert.Equal(t, "02.flac", p.Jobs[0].Name)
		assert.Equal(t, "audio changed since it was checked", p.Jobs[0].Reason)
		assert.Equal(t, 1, p.Settled)
	})

	t.Run("the key follows the audio and the settings", func(t *testing.T) {
		assert.Equal(t, recompress.Key(idA, args), recompress.Key(idA, []string{"-8"}))
		assert.NotEqual(t, recompress.Key(idA, args), recompress.Key(idB, args))
		assert.NotEqual(t, recompress.Key(idA, args), recompress.Key(idA, []string{"-8", "-e"}))
	})

	testkit.Golden(t, "plans.golden", golden.String())
}

func TestBytes(t *testing.T) {
	assert.Equal(t, "999 B", recompress.Bytes(999))
	assert.Equal(t, "1.0 kB", recompress.Bytes(1000))
	assert.Equal(t, "34.5 MB", recompress.Bytes(34_500_000))
	assert.Equal(t, "1.2 TB", recompress.Bytes(1_200_000_000_000))
}

// TestApply encodes real files: a -0 file is replaced, a -8 one only
// checked, and planning again, after a retag or not, has nothing to do.
func TestApply(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	c := cache.Cache{Dir: t.TempDir()}
	src := filepath.Join(t.TempDir(), "src.flac")
	fixture.FLAC{Tags: fixture.Tags("TITLE", "One"), CoverWidth: 32, Frames: 441000}.Write(t, src)
	assert.NoError(t, flac.Helper{}.Encode(ctx, src, filepath.Join(dir, "01.flac"), []string{"-0"}))
	fixture.FLAC{Tags: fixture.Tags("TITLE", "Two"), Tone: 600, Frames: 441000}.Write(t, src+"2")
	assert.NoError(t, flac.Helper{}.Encode(ctx, src+"2", filepath.Join(dir, "02.flac"), args))

	plan := func() *recompress.Plan {
		t.Helper()
		a, err := inspect.Read(ctx, dir, inspect.Options{})
		assert.NoError(t, err)
		in, err := recompress.Load(c, recompress.Input{Album: a, Args: args})
		assert.NoError(t, err)
		return recompress.Make(in)
	}
	before, err := tags.Read(filepath.Join(dir, "01.flac"))
	assert.NoError(t, err)

	p := plan()
	assert.Equal(t, 2, len(p.Jobs))
	res, err := (&recompress.Executor{Cache: c}).Apply(ctx, p)
	assert.NoError(t, err)
	assert.Equal(t, 2, res.Checked)
	assert.Equal(t, 1, res.Replaced, "only the -0 file")
	assert.True(t, res.Saved > 0)

	after, err := tags.Read(filepath.Join(dir, "01.flac"))
	assert.NoError(t, err)
	assert.Equal(t, before.Tags, after.Tags)
	assert.Equal(t, before.Images, after.Images)
	entries, err := os.ReadDir(dir)
	assert.NoError(t, err)
	assert.Equal(t, 2, len(entries), "no staging left")

	assert.False(t, plan().Changes(), "idempotent")
	assert.NoError(t, tags.Update(filepath.Join(dir, "02.flac"), tags.Change{Text: map[string][]string{"TITLE": {"Dos"}}}))
	assert.False(t, plan().Changes(), "a retag leaves the audio as it was")

	c.Dir = t.TempDir()
	p = plan()
	assert.Equal(t, 2, len(p.Jobs), "a lost cache checks again")
	res, err = (&recompress.Executor{Cache: c, Jobs: 1}).Apply(ctx, p)
	assert.NoError(t, err)
	assert.Equal(t, recompress.Result{Checked: 2}, res)
}

func TestApplyRefusesChangedFile(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	fixture.FLAC{Tags: fixture.Tags("TITLE", "One")}.Write(t, filepath.Join(dir, "01.flac"))
	a, err := inspect.Read(ctx, dir, inspect.Options{})
	assert.NoError(t, err)
	c := cache.Cache{Dir: t.TempDir()}
	in, err := recompress.Load(c, recompress.Input{Album: a, Args: args})
	assert.NoError(t, err)
	p := recompress.Make(in)
	assert.NoError(t, tags.Update(filepath.Join(dir, "01.flac"), tags.Change{Text: map[string][]string{"TITLE": {"Uno"}}}))
	_, err = (&recompress.Executor{Cache: c}).Apply(ctx, p)
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "changed since it was read")
}
