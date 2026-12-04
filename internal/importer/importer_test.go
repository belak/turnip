package importer_test

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/alecthomas/assert/v2"

	"github.com/belak/turnip/internal/art"
	"github.com/belak/turnip/internal/cache"
	"github.com/belak/turnip/internal/config"
	"github.com/belak/turnip/internal/fix"
	"github.com/belak/turnip/internal/fixture"
	"github.com/belak/turnip/internal/flac"
	"github.com/belak/turnip/internal/fsafe"
	"github.com/belak/turnip/internal/gain"
	"github.com/belak/turnip/internal/importer"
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

func TestUnder(t *testing.T) {
	for path, want := range map[string]bool{
		"/music":          true,
		"/music/a/b":      true,
		"/musical":        false,
		"/music/../other": false,
		"/other":          false,
	} {
		assert.Equal(t, want, importer.Under("/music", path), path)
	}
}

func TestStaging(t *testing.T) {
	a := importer.Staging("/music", "/rips/one/album")
	b := importer.Staging("/music", "/rips/two/album")
	assert.NotEqual(t, a, b, "two sources with one name do not collide")
	assert.Equal(t, a, importer.Staging("/music", "/rips/one/album"))
	assert.True(t, importer.Under("/music/"+importer.StagingDir, a))
	assert.Equal(t, "album", filepath.Base(a)[:len("album")])
}

func TestSelect(t *testing.T) {
	a := testkit.Album("/rips/a", testkit.File("01.flac"), testkit.File("02.flac"))
	a.Other = []string{"turnip.toml", "cover.png", "folder.jpg", "rip.log", "list.m3u", "scans/back.jpg", "scans/list.m3u8"}
	copied, left := importer.Select(a, config.Default().Import, nil)
	assert.Equal(t, []string{"01.flac", "02.flac", "turnip.toml", "cover.png", "folder.jpg", "rip.log", "scans/back.jpg"}, copied)
	assert.Equal(t, []string{"list.m3u", "scans/list.m3u8"}, left)

	// turnip.toml travels whatever the filter says; the files art takes
	// the cover from are neither copied nor left.
	copied, left = importer.Select(a, config.Import{}, []string{"cover.png", "folder.jpg"})
	assert.Equal(t, []string{"01.flac", "02.flac", "turnip.toml"}, copied)
	assert.Equal(t, []string{"rip.log", "list.m3u", "scans/back.jpg", "scans/list.m3u8"}, left)
}

func TestImported(t *testing.T) {
	ids := func(names ...string) *inspect.Album {
		a := &inspect.Album{}
		for _, n := range names {
			a.Files = append(a.Files, inspect.File{Name: n + ".flac", AudioID: n})
		}
		return a
	}
	assert.True(t, importer.Imported(ids("a", "b"), ids("b", "a")), "file names and order do not matter")
	assert.True(t, importer.Imported(ids("a", "a"), ids("a", "a")))
	assert.False(t, importer.Imported(ids("a", "b"), ids("a")))
	assert.False(t, importer.Imported(ids("a", "a"), ids("a", "b")))
	assert.False(t, importer.Imported(ids("a", "a"), ids("a")), "as many of each")
}

func TestCopy(t *testing.T) {
	ctx := context.Background()
	src, dst := filepath.Join(t.TempDir(), "src"), filepath.Join(t.TempDir(), "staging")
	fixture.FLAC{Tags: fixture.Tags("TITLE", "One"), CoverWidth: 8}.Write(t, filepath.Join(src, "01.flac"))
	fixture.WriteFile(t, filepath.Join(src, "scans", "back.jpg"), []byte("jpg"))
	a, err := inspect.Read(ctx, src, inspect.Options{})
	assert.NoError(t, err)

	// A leftover from an earlier run is replaced.
	fixture.WriteFile(t, filepath.Join(dst, "stale"), []byte("x"))
	assert.NoError(t, importer.Copier{}.Copy(ctx, a, []string{"01.flac", "scans/back.jpg"}, dst))
	_, err = os.Stat(filepath.Join(dst, "stale"))
	assert.True(t, os.IsNotExist(err))
	for _, name := range []string{"01.flac", "scans/back.jpg"} {
		want, _, err := fsafe.Hash(filepath.Join(src, name))
		assert.NoError(t, err)
		got, _, err := fsafe.Hash(filepath.Join(dst, name))
		assert.NoError(t, err)
		assert.Equal(t, want, got, name)
	}
	copied, err := inspect.Read(ctx, dst, inspect.Options{})
	assert.NoError(t, err)
	assert.Equal(t, a.Files[0].AudioID, copied.Files[0].AudioID)

	// A source that cannot be read is an error, not a partial copy.
	assert.Error(t, importer.Copier{}.Copy(ctx, a, []string{"missing.flac"}, dst))
}

func TestRemoveSource(t *testing.T) {
	src := filepath.Join(t.TempDir(), "src")
	for _, name := range []string{"01.flac", "scans/back.jpg", "scans/inner/x.jpg", "list.m3u"} {
		fixture.WriteFile(t, filepath.Join(src, name), []byte(name))
	}
	// Left behind: its directory stays, the rest of the tree goes.
	assert.NoError(t, importer.RemoveSource(src, []string{"01.flac", "scans/back.jpg", "scans/inner/x.jpg"}))
	entries, err := os.ReadDir(src)
	assert.NoError(t, err)
	assert.Equal(t, 1, len(entries))
	assert.Equal(t, "list.m3u", entries[0].Name())

	// With nothing left, the source goes too, and a file already gone is
	// fine.
	assert.NoError(t, os.Remove(filepath.Join(src, "list.m3u")))
	assert.NoError(t, importer.RemoveSource(src, []string{"gone.flac"}))
	_, err = os.Stat(src)
	assert.True(t, os.IsNotExist(err))
}

// samePlan is a fix plan with one of everything.
func samePlan() *fix.Plan {
	front := &tags.Picture{MIME: "image/jpeg", Data: []byte("jpg")}
	edit := retag.Edit{Name: "01.flac", AudioID: "id", Size: 10, ModTime: 1, Change: tags.Change{
		Text: map[string][]string{"TITLE": {"One"}}, Gain: map[string][]string{"REPLAYGAIN_TRACK_GAIN": {"-1 dB"}},
		Pictures: true, Front: front,
	}}
	return &fix.Plan{
		Tag:    &tag.Plan{Intent: []byte("mb_release = \"\"\n")},
		Rename: &rename.Plan{To: "/music/A", Moves: []rename.Move{{From: "01.flac", To: "01. One.flac"}}},
		Gain:   &gain.Plan{Measure: []gain.Job{{Key: "k", Files: []string{"01.flac"}, Mode: rsgain.Album}}},
		Art:    &art.Plan{Cover: &art.Image{Name: "cover.jpg", Data: []byte("jpg")}},
		Edits:  []retag.Edit{edit},
		Screen: review.Album{
			Header: "One", Lines: []string{"release  x  from tags, fetched from MusicBrainz"},
			From: "/src", To: "/music/A",
			Steps:  []review.Step{{Phase: "measure", Action: "replaygain for 1 track (album)"}, {Phase: "move", Action: "album to /music/A/"}},
			Tracks: []review.Track{{From: "01.flac", To: "01. One.flac"}},
		},
	}
}

// TestSame: plans made in two directories are the same when they apply the
// same changes and show the same screen, and differ in any one of them.
func TestSame(t *testing.T) {
	assert.True(t, importer.Same(samePlan(), samePlan()))
	copied := samePlan()
	copied.Screen.From = "/music/.turnip-staging/src"
	copied.Screen.Lines = []string{"release  x  from tags"}
	copied.Edits[0].Size, copied.Edits[0].ModTime = 11, 2
	copied.Screen.Steps[1] = review.Step{Phase: "move", Action: "album to /music/A/", Lines: []string{"prune: /music/.turnip-staging/ (if empty)"}}
	assert.True(t, importer.Same(samePlan(), copied), "the directory, the move step, the release line, and stat do not count")

	for name, change := range map[string]func(p *fix.Plan){
		"turnip.toml":  func(p *fix.Plan) { p.Tag.Intent = []byte("mb_release = \"x\"\n") },
		"target":       func(p *fix.Plan) { p.Screen.To = "/music/B" },
		"file name":    func(p *fix.Plan) { p.Screen.Tracks[0].To = "1.flac" },
		"moves":        func(p *fix.Plan) { p.Rename.Moves = nil },
		"measure":      func(p *fix.Plan) { p.Gain.Measure = nil },
		"step":         func(p *fix.Plan) { p.Screen.Steps[0].Action = "replaygain for 2 tracks (album)" },
		"warning":      func(p *fix.Plan) { p.Screen.Warnings = []string{"careful"} },
		"cover data":   func(p *fix.Plan) { p.Art.Cover.Data = []byte("png") },
		"no cover":     func(p *fix.Plan) { p.Art.Cover = nil },
		"remove":       func(p *fix.Plan) { p.Art.Remove = "cover.png" },
		"errors":       func(p *fix.Plan) { p.Screen.Errors = []string{"bad"} },
		"no edits":     func(p *fix.Plan) { p.Edits = nil },
		"edit text":    func(p *fix.Plan) { p.Edits[0].Change.Text["TITLE"] = []string{"Two"} },
		"edit gain":    func(p *fix.Plan) { p.Edits[0].Change.Gain = nil },
		"edit picture": func(p *fix.Plan) { p.Edits[0].Change.Front.Data = []byte("png") },
		"edit audio":   func(p *fix.Plan) { p.Edits[0].AudioID = "other" },
	} {
		p := samePlan()
		change(p)
		assert.False(t, importer.Same(samePlan(), p), name)
	}
}

func TestExisting(t *testing.T) {
	ctx := context.Background()
	base := t.TempDir()
	rip := func(dir string, tones ...int) *inspect.Album {
		for i, tone := range tones {
			fixture.FLAC{Tone: tone}.Write(t, filepath.Join(dir, fmt.Sprintf("0%d.flac", i+1)))
		}
		a, err := inspect.Read(ctx, dir, inspect.Options{})
		assert.NoError(t, err)
		return a
	}
	src := rip(filepath.Join(base, "src"), 440, 660)

	already, err := importer.Existing(ctx, filepath.Join(base, "missing"), src, flac.Helper{})
	assert.NoError(t, err)
	assert.False(t, already, "nothing at the target")
	already, err = importer.Existing(ctx, src.Dir, src, flac.Helper{})
	assert.NoError(t, err)
	assert.False(t, already, "the source is its own target")

	rip(filepath.Join(base, "same"), 440, 660)
	already, err = importer.Existing(ctx, filepath.Join(base, "same"), src, flac.Helper{})
	assert.NoError(t, err)
	assert.True(t, already)

	rip(filepath.Join(base, "other"), 440, 880)
	_, err = importer.Existing(ctx, filepath.Join(base, "other"), src, flac.Helper{})
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "holds other audio")
}

// TestPlanCopy plans a staged copy as the source was planned: the same
// plan, the cover from an image the copy leaves out, and an edited
// turnip.toml carried over as typed.
func TestPlanCopy(t *testing.T) {
	ctx := context.Background()
	base, err := filepath.EvalSymlinks(t.TempDir())
	assert.NoError(t, err)
	root := filepath.Join(base, "music")
	src := filepath.Join(base, "rips", "album")
	for i := 1; i <= 2; i++ {
		fixture.FLAC{Tags: fixture.Tags("TITLE", fmt.Sprintf("song %d", i), "TRACKNUMBER", strconv.Itoa(i)), Tone: 300 + 100*i}.
			Write(t, filepath.Join(src, fmt.Sprintf("0%d.flac", i)))
	}
	fixture.WriteJPEG(t, filepath.Join(src, "folder.jpg"), 300, 300)
	assert.NoError(t, os.MkdirAll(root, 0o755))
	r, err := paths.New(config.Default().Paths)
	assert.NoError(t, err)
	env := fix.Env{Cache: cache.Cache{Dir: filepath.Join(base, "cache")}, CoverArt: testkit.NoCoverArt{},
		Paths: r, Policy: art.FromConfig(config.Default().Art), Root: root, Phase: fix.ImportCopy}

	a, err := inspect.Read(ctx, src, inspect.Options{})
	assert.NoError(t, err)
	in := tag.Input{Album: a, Fields: meta.TagFields(), Target: tag.Target{Release: testkit.MBID(1)},
		From: tag.FromFlag, Release: testkit.Release(1, testkit.ReleaseOpts{})}
	plan := func(in tag.Input) *fix.Plan {
		t.Helper()
		tp, err := tag.Make(in)
		assert.NoError(t, err)
		srcEnv := env
		srcEnv.Phase = fix.ImportRip
		inputs, err := fix.Load(ctx, srcEnv, in.Album, tp)
		assert.NoError(t, err)
		return fix.Make(tp, inputs)
	}
	// stage copies the rip as import does, and returns the copy and the
	// env to plan it with.
	stage := func(before *fix.Plan) (*inspect.Album, fix.Env) {
		t.Helper()
		staging := importer.Staging(root, src)
		copied, _ := importer.Select(a, config.Default().Import, before.Art.Uses)
		assert.NoError(t, importer.Copier{}.Copy(ctx, a, copied, staging))
		c, err := inspect.Read(ctx, staging, inspect.Options{})
		assert.NoError(t, err)
		copyEnv := env
		copyEnv.Rip = before.Art.Rip()
		return c, copyEnv
	}

	t.Run("as planned", func(t *testing.T) {
		before := plan(in)
		assert.Equal(t, []string{"folder.jpg"}, before.Art.Uses)
		c, copyEnv := stage(before)
		assert.False(t, slices.Contains(c.Other, "folder.jpg"), "art's image is not copied")
		got, after, err := importer.PlanCopy(ctx, copyEnv, c, nil, in)
		assert.NoError(t, err)
		assert.Equal(t, c, got.Album)
		assert.Equal(t, c.Dir, after.Rename.From)
		assert.Equal(t, []string{"source: folder.jpg, 300x300 JPEG", "target: cover.jpg"}, after.Art.Lines[:2])
		assert.True(t, importer.Same(before, after), "copy:\n%v\nsource:\n%v", after.Screen, before.Screen)
	})

	t.Run("the Cover Art Archive failed on the rip", func(t *testing.T) {
		saved := env
		env.CoverArt, env.Cache = failingCoverArt{}, cache.Cache{Dir: t.TempDir()}
		defer func() { env = saved }()
		before := plan(in)
		assert.Equal(t, []string{"Cover Art Archive: down; choosing from the local images"}, before.Screen.Warnings)
		c, copyEnv := stage(before)
		copyEnv.CoverArt = panicCoverArt{t}
		_, after, err := importer.PlanCopy(ctx, copyEnv, c, nil, in)
		assert.NoError(t, err)
		assert.True(t, importer.Same(before, after), "copy:\n%v\nsource:\n%v", after.Screen, before.Screen)
	})

	t.Run("an edited turnip.toml", func(t *testing.T) {
		edited := []byte(strings.Replace(string(plan(in).Tag.Proposed), "\n[album]\n", "\n[album]\ngenre = \"Jazz\"\n", 1))
		cur, err := intent.Parse(edited, intent.Files(a), in.Fields)
		assert.NoError(t, err)
		ein := in
		ein.Cur = cur
		before := plan(ein)
		assert.Equal(t, string(edited), string(before.Tag.Intent))

		c, copyEnv := stage(before)
		_, after, err := importer.PlanCopy(ctx, copyEnv, c, nil, ein)
		assert.NoError(t, err)
		assert.Equal(t, string(edited), string(after.Tag.Intent), "written as typed")
		assert.True(t, importer.Same(before, after))
	})
}

// TestScreen checks the screen an import shows: the copy step with what
// goes along, a warning for what the sidecar globs skip, and the cleanup
// step for --move.
func TestScreen(t *testing.T) {
	a := testkit.Album("/rips/a", testkit.File("01.flac"))
	planned := review.Album{From: "/music/.turnip-staging/a-1", To: "/music/A/B", Steps: []review.Step{
		{Phase: "write", Action: "1 file: tags"},
		{Phase: "move", Action: "album to /music/A/B/"},
	}}
	got := importer.Screen(planned, "/rips/a", a, []string{"01.flac", "rip.log"}, []string{"list.m3u"}, nil)
	assert.Equal(t, "/rips/a", got.From)
	assert.Equal(t, []string{"skipped by import.*_sidecars: list.m3u"}, got.Warnings)
	assert.Equal(t, []review.Step{
		{Phase: "copy", Action: "1 track from the rip"},
		{Phase: "copy", Action: "rip.log"},
		{Phase: "write", Action: "1 file: tags"},
		{Phase: "move", Action: "album to /music/A/B/"},
	}, got.Steps)
	assert.Equal(t, 2, len(planned.Steps), "the plan's screen is left alone")

	got = importer.Screen(planned, "/rips/a", a, []string{"01.flac"}, nil, []string{"01.flac"})
	assert.Equal(t, review.Step{Phase: "cleanup", Action: "1 file from the rip"}, got.Steps[len(got.Steps)-1])
	assert.Zero(t, got.Warnings)
}

// failingCoverArt is a Cover Art Archive that cannot be reached.
type failingCoverArt struct{}

func (failingCoverArt) CoverArtIndex(context.Context, string) ([]mb.CoverImage, []byte, error) {
	return nil, nil, errors.New("down")
}

func (failingCoverArt) CoverArtImage(context.Context, string) ([]byte, error) {
	return nil, errors.New("down")
}

// panicCoverArt fails the test if the Cover Art Archive is asked at all.
type panicCoverArt struct{ t *testing.T }

func (c panicCoverArt) CoverArtIndex(context.Context, string) ([]mb.CoverImage, []byte, error) {
	c.t.Error("the copy's plan asked the Cover Art Archive")
	return nil, nil, errors.New("asked")
}

func (c panicCoverArt) CoverArtImage(context.Context, string) ([]byte, error) {
	c.t.Error("the copy's plan asked the Cover Art Archive")
	return nil, errors.New("asked")
}
