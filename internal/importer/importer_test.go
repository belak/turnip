package importer_test

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/alecthomas/assert/v2"

	"github.com/belak/turnip/internal/art"
	"github.com/belak/turnip/internal/config"
	"github.com/belak/turnip/internal/fix"
	"github.com/belak/turnip/internal/fixture"
	"github.com/belak/turnip/internal/flac"
	"github.com/belak/turnip/internal/fsafe"
	"github.com/belak/turnip/internal/gain"
	"github.com/belak/turnip/internal/importer"
	"github.com/belak/turnip/internal/inspect"
	"github.com/belak/turnip/internal/rename"
	"github.com/belak/turnip/internal/retag"
	"github.com/belak/turnip/internal/review"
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
	a.Other = []string{"turnip.toml", "cover.png", "rip.log", "list.m3u", "scans/back.jpg", "scans/list.m3u8"}
	copied, left := importer.Select(a, config.Default().Sidecars)
	assert.Equal(t, []string{"01.flac", "02.flac", "turnip.toml", "cover.png", "rip.log", "scans/back.jpg"}, copied)
	assert.Equal(t, []string{"list.m3u", "scans/list.m3u8"}, left)

	// turnip.toml and the cover file travel whatever the filter says.
	copied, left = importer.Select(a, config.Sidecars{})
	assert.Equal(t, []string{"01.flac", "02.flac", "turnip.toml", "cover.png"}, copied)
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
	assert.NoError(t, importer.Copy(ctx, src, dst, []string{"01.flac", "scans/back.jpg"}, a, flac.Helper{}))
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
	assert.Error(t, importer.Copy(ctx, src, dst, []string{"missing.flac"}, a, flac.Helper{}))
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
		Gain:   &gain.Plan{Measure: []gain.Job{{Key: "k", Files: []string{"01.flac"}, Album: true}}},
		Art:    &art.Plan{Cover: &art.Image{Name: "cover.jpg", Data: []byte("jpg")}},
		Edits:  []retag.Edit{edit},
		Screen: review.Album{
			Header: "One", Lines: []string{"release  x  from tags, fetched from MusicBrainz"},
			From: "/src", To: "/music/A", Files: 1, Notes: []string{"art: cover", "ReplayGain: measure"},
			Tracks: []review.Track{{Pos: "1", From: "01.flac", To: "01. One.flac"}},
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
	assert.True(t, importer.Same(samePlan(), copied), "the directory, release line, and stat do not count")

	for name, change := range map[string]func(p *fix.Plan){
		"turnip.toml":  func(p *fix.Plan) { p.Tag.Intent = []byte("mb_release = \"x\"\n") },
		"target":       func(p *fix.Plan) { p.Screen.To = "/music/B" },
		"file name":    func(p *fix.Plan) { p.Screen.Tracks[0].To = "1.flac" },
		"moves":        func(p *fix.Plan) { p.Rename.Moves = nil },
		"measure":      func(p *fix.Plan) { p.Gain.Measure = nil },
		"note":         func(p *fix.Plan) { p.Screen.Notes[0] = "art: keep" },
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
