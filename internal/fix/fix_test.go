package fix_test

import (
	"context"
	"fmt"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/alecthomas/assert/v2"

	"github.com/belak/turnip/internal/art"
	"github.com/belak/turnip/internal/cache"
	"github.com/belak/turnip/internal/compress"
	"github.com/belak/turnip/internal/config"
	"github.com/belak/turnip/internal/fix"
	"github.com/belak/turnip/internal/fixture"
	"github.com/belak/turnip/internal/gain"
	"github.com/belak/turnip/internal/inspect"
	"github.com/belak/turnip/internal/intent"
	"github.com/belak/turnip/internal/mb"
	"github.com/belak/turnip/internal/meta"
	"github.com/belak/turnip/internal/paths"
	"github.com/belak/turnip/internal/rename"
	"github.com/belak/turnip/internal/retag"
	"github.com/belak/turnip/internal/review"
	"github.com/belak/turnip/internal/rsgain"
	"github.com/belak/turnip/internal/tag"
	"github.com/belak/turnip/internal/tags"
	"github.com/belak/turnip/internal/testkit"
)

var releaseID = testkit.MBID(1)

func release() *mb.Release {
	return testkit.Release(1, testkit.ReleaseOpts{
		Title: "Kind of Blue", Artist: "Miles Davis", Date: "1959", Titles: []string{"So What", "Blue in Green"},
	})
}

type world struct {
	root  string
	cache cache.Cache
}

// rip writes an album as a rip: the release ID in the tags, wrong titles,
// file names that are not the template's, an embedded front cover.
func rip(t *testing.T, dir string) {
	t.Helper()
	for i := 1; i <= 2; i++ {
		fixture.FLAC{
			Tags: fixture.Tags("ALBUM", "kind of blue", "ALBUMARTIST", "Miles Davis", "TITLE", fmt.Sprintf("track %d", i),
				"TRACKNUMBER", strconv.Itoa(i), "MUSICBRAINZ_ALBUMID", releaseID, "ENCODEDBY", "rip"),
			Tone: 300 + 100*i, CoverWidth: 200,
		}.Write(t, filepath.Join(dir, fmt.Sprintf("0%d x.flac", i)))
	}
}

// plan makes fix's plan for dir, as the CLI does.
func (w world) plan(t *testing.T, dir string) *fix.Plan {
	t.Helper()
	ctx := context.Background()
	a, err := inspect.Read(ctx, dir, inspect.Options{})
	assert.NoError(t, err)
	cur := readIntent(t, a)
	in := tag.Input{Album: a, Disk: cur, Cur: cur, Fields: meta.TagFields(), Release: release(),
		Target: tag.Target{Release: releaseID}, From: tag.FromTags}
	tp, err := tag.Make(in)
	assert.NoError(t, err)

	env := fix.Env{Cache: w.cache, CoverArt: testkit.NoCoverArt{}, Paths: renderer(t), Policy: art.FromConfig(config.Default().Art), Root: w.root,
		Compress: []string{"-8"}}
	inputs, err := fix.Load(ctx, env, a, tp)
	assert.NoError(t, err)
	return fix.Make(tp, inputs)
}

// readIntent reads and parses the album's turnip.toml, nil when it has
// none.
func readIntent(t *testing.T, a *inspect.Album) *intent.Intent {
	t.Helper()
	text, err := intent.Read(a.Dir)
	assert.NoError(t, err)
	if text == nil {
		return nil
	}
	cur, err := intent.Parse(text, intent.Files(a), meta.TagFields())
	assert.NoError(t, err)
	return cur
}

func renderer(t *testing.T) *paths.Renderer {
	t.Helper()
	r, err := paths.New(config.Default().Paths)
	assert.NoError(t, err)
	return r
}

func newWorld(t *testing.T) (world, string) {
	base, err := filepath.EvalSymlinks(t.TempDir())
	assert.NoError(t, err)
	w := world{root: filepath.Join(base, "music"), cache: cache.Cache{Dir: filepath.Join(base, "cache")}}
	dir := filepath.Join(w.root, "incoming", "kob")
	rip(t, dir)
	return w, dir
}

func (w world) executor() *fix.Executor {
	return &fix.Executor{Writer: &retag.Writer{}, Cache: w.cache, RSGain: rsgain.Helper{}}
}

// TestIdempotent applies fix's plan and plans again: nothing to do.
func TestIdempotent(t *testing.T) {
	w, dir := newWorld(t)
	p := w.plan(t, dir)
	assert.Equal(t, 0, len(p.Errors), "%q", p.Errors)
	assert.True(t, p.Changes())
	assert.Equal(t, 1, len(p.Gain.Measure))
	assert.Equal(t, 2, len(p.Edits), "one write per file")
	assert.Equal(t, 2, len(p.Compress.Jobs))
	var b strings.Builder
	review.Render(&b, &p.Screen, review.Options{})
	testkit.Golden(t, "screen.golden", strings.ReplaceAll(b.String(), filepath.Dir(w.root), "/tmp"))

	ex := w.executor()
	n, err := ex.Apply(context.Background(), p)
	assert.NoError(t, err)
	assert.Equal(t, 2, n, "each file written once")

	target := filepath.Join(w.root, "Miles Davis", "Kind of Blue (1959)")
	got, err := tags.Read(filepath.Join(target, "02. Blue in Green.flac"))
	assert.NoError(t, err)
	assert.Equal(t, []string{"Blue in Green"}, got.Tags["TITLE"])
	assert.NotZero(t, got.Tags["REPLAYGAIN_ALBUM_GAIN"])
	assert.Equal(t, 1, len(got.Images))

	again := w.plan(t, target)
	assert.False(t, again.Changes(), "tag %v rename %v gain %v art %v compress %v",
		again.Tag.Changes(), again.Rename.Changes(), again.Gain.Changes(), again.Art.Changes(), again.Compress.Changes())
}

// TestStandaloneLaw checks that fix's plan is what the standalone tools
// then do: tag, then rename, gain, and art, each planned alone from the
// files as tag left them.
func TestStandaloneLaw(t *testing.T) {
	ctx := context.Background()
	w, dir := newWorld(t)
	p := w.plan(t, dir)

	te := &tag.Executor{Writer: &retag.Writer{}}
	_, err := te.Apply(ctx, p.Tag)
	assert.NoError(t, err)

	a, err := inspect.Read(ctx, dir, inspect.Options{})
	assert.NoError(t, err)
	assert.Zero(t, readIntent(t, a), "no overrides, no turnip.toml")

	rin, err := rename.Load(rename.Input{Album: a, Values: rename.FromTags(a), Root: w.root, Paths: renderer(t)})
	assert.NoError(t, err)
	alone := rename.Make(rin)
	assert.Equal(t, p.Rename.To, alone.To)
	assert.Equal(t, p.Rename.Moves, alone.Moves)
	assert.Equal(t, p.Rename.Names, alone.Names)

	gin, err := gain.Load(w.cache, gain.Input{Album: a})
	assert.NoError(t, err)
	assert.Equal(t, p.Gain.Measure, gain.Make(gin).Measure)

	ain := art.Input{Album: a, Policy: art.FromConfig(config.Default().Art), Release: tag.ReleaseInTags(a)}
	ain, err = art.Load(ctx, w.cache, testkit.NoCoverArt{}, ain)
	assert.NoError(t, err)
	artAlone := art.Make(ain)
	assert.Equal(t, p.Art.Lines, artAlone.Lines)
	assert.Equal(t, changes(p.Art.Edits), changes(artAlone.Edits))

	cin, err := compress.Load(w.cache, compress.Input{Album: a, Args: []string{"-8"}})
	assert.NoError(t, err)
	var names, aloneNames []string
	for _, j := range p.Compress.Jobs {
		names = append(names, j.Name)
	}
	for _, j := range compress.Make(cin).Jobs {
		aloneNames = append(aloneNames, j.Name)
	}
	assert.Equal(t, names, aloneNames)
}

func changes(edits []retag.Edit) map[string]tags.Change {
	out := map[string]tags.Change{}
	for _, e := range edits {
		out[e.Name] = e.Change
	}
	return out
}

// TestComposeErrors checks that rename's errors are left out while tag
// has some: an unmapped file's empty path only repeats tag's error.
func TestComposeErrors(t *testing.T) {
	tp := &tag.Plan{Errors: []string{"02.flac maps to no track on the release"}}
	rp := &rename.Plan{Errors: []string{"02.flac: component 3 is empty"}}
	ap := &art.Plan{Errors: []string{"art error"}}
	p := fix.Compose(tp, rp, &gain.Plan{}, ap, &compress.Plan{})
	assert.Equal(t, []string{"02.flac maps to no track on the release", "art error"}, p.Errors)

	p = fix.Compose(&tag.Plan{}, rp, &gain.Plan{}, ap, &compress.Plan{})
	assert.Equal(t, []string{"02.flac: component 3 is empty", "art error"}, p.Errors)
}
