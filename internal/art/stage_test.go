package art_test

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/alecthomas/assert/v2"

	"github.com/belak/turnip/internal/art"
	"github.com/belak/turnip/internal/cache"
	"github.com/belak/turnip/internal/config"
	"github.com/belak/turnip/internal/fixture"
	"github.com/belak/turnip/internal/inspect"
	"github.com/belak/turnip/internal/intent"
	"github.com/belak/turnip/internal/mb"
	"github.com/belak/turnip/internal/retag"
	"github.com/belak/turnip/internal/review"
	"github.com/belak/turnip/internal/tags"
	"github.com/belak/turnip/internal/testkit"
)

func policy() art.Policy { return art.FromConfig(config.Default().Art) }

func file(t *testing.T, name string, pics ...[]byte) inspect.File {
	f := inspect.File{Name: name}
	for i, data := range pics {
		info, err := art.Inspect(data)
		assert.NoError(t, err)
		typ := "Back Cover"
		if i == 0 {
			typ, f.Front = tags.FrontCoverType, data
		}
		f.Images = append(f.Images, tags.Image{Type: typ, MIME: art.MIME(info.Format), Width: info.Width, Height: info.Height})
	}
	return f
}

// applied returns the album after a plan's picture edits.
func applied(t *testing.T, a *inspect.Album, p *art.Plan) *inspect.Album {
	out := &inspect.Album{Dir: a.Dir}
	for _, f := range a.Files {
		for _, e := range p.Edits {
			if e.Name == f.Name && e.Change.Pictures {
				f.Images, f.Front = nil, nil
				if e.Change.Front != nil {
					f = file(t, f.Name, e.Change.Front.Data)
				}
			}
		}
		out.Files = append(out.Files, f)
	}
	return out
}

func TestMake(t *testing.T) {
	var golden strings.Builder
	record := func(name string, p *art.Plan) {
		var b strings.Builder
		review.Render(&b, &p.Screen, review.Options{})
		golden.WriteString("=== " + name + "\n" + b.String() + "\n")
	}
	big := fixture.JPEG(t, 1200, 1200)
	small := fixture.JPEG(t, 500, 500)
	back := fixture.PNG(t, 300, 300)
	cover := func(name string, data []byte) art.Image { return art.Image{Name: name, From: name, Data: data} }

	t.Run("embed the cover file", func(t *testing.T) {
		a := &inspect.Album{Dir: "/a", Files: []inspect.File{file(t, "01.flac", small, back), file(t, "02.flac")}}
		in := art.Input{Album: a, Policy: policy(), Covers: []art.Image{cover("cover.jpg", big)}, Release: "r"}
		assert.False(t, art.NeedsRemote(in))
		p := art.Make(in)
		record(t.Name(), p)
		assert.Zero(t, p.Cover)
		assert.Equal(t, 2, len(p.Edits))
		info, err := art.Inspect(p.Edits[0].Change.Front.Data)
		assert.NoError(t, err)
		assert.Equal(t, art.Info{Format: art.JPEG, Width: 1024, Height: 1024}, info)

		in.Album = applied(t, a, p)
		again := art.Make(in)
		assert.False(t, again.Changes())
		assert.Equal(t, []string{"source: cover.jpg, 1200x1200 JPEG", "target: cover.jpg (kept)", "embedded: already in every file"}, again.Lines)
	})

	t.Run("a small baseline cover is embedded as it is", func(t *testing.T) {
		a := &inspect.Album{Dir: "/a", Files: []inspect.File{file(t, "01.flac")}}
		p := art.Make(art.Input{Album: a, Policy: policy(), Covers: []art.Image{cover("cover.jpg", small)}})
		assert.Equal(t, small, p.Edits[0].Change.Front.Data)
	})

	t.Run("two cover files", func(t *testing.T) {
		a := &inspect.Album{Dir: "/a", Files: []inspect.File{file(t, "01.flac")}}
		p := art.Make(art.Input{Album: a, Policy: policy(), Covers: []art.Image{cover("cover.jpg", small), cover("cover.png", back)}})
		assert.Equal(t, []string{"cover.jpg and cover.png both exist; delete one"}, p.Errors)
		assert.False(t, p.Changes())
	})

	t.Run("no cover file takes the largest candidate", func(t *testing.T) {
		a := &inspect.Album{Dir: "/a", Files: []inspect.File{file(t, "01.flac", small), file(t, "02.flac", small)}}
		in := art.Input{Album: a, Policy: policy(), Named: []art.Image{cover("folder.jpg", fixture.JPEG(t, 800, 800))}, Release: "r"}
		assert.True(t, art.NeedsRemote(in))
		in.Remote = &art.Image{From: "the Cover Art Archive", Data: fixture.PNG(t, 1400, 1400)}
		p := art.Make(in)
		record(t.Name(), p)
		assert.Equal(t, "cover.png", p.Cover.Name)
		assert.Equal(t, in.Remote.Data, p.Cover.Data, "kept in its original format")
		assert.Equal(t, 2, len(p.Edits))

		in.Remote = nil
		p = art.Make(in)
		assert.Equal(t, "cover.jpg", p.Cover.Name)
		assert.Equal(t, "folder.jpg", p.Cover.From)

		in.RemoteErr = "connection refused"
		p = art.Make(in)
		assert.Equal(t, "folder.jpg", p.Cover.From)
		assert.Equal(t, []string{"Cover Art Archive: connection refused; choosing from the local images"}, p.Screen.Warnings)
	})

	t.Run("refresh replaces a smaller cover", func(t *testing.T) {
		a := &inspect.Album{Dir: "/a", Files: []inspect.File{file(t, "01.flac", small)}}
		in := art.Input{Album: a, Policy: policy(), Covers: []art.Image{cover("cover.png", back)}, Release: "r", Refresh: true}
		assert.True(t, art.NeedsRemote(in))
		in.Remote = &art.Image{From: "the Cover Art Archive", Data: big}
		p := art.Make(in)
		record(t.Name(), p)
		assert.Equal(t, "cover.jpg", p.Cover.Name)
		assert.Equal(t, "cover.png", p.Remove)

		in.Covers, in.Remote = []art.Image{cover("cover.jpg", big)}, &art.Image{From: "the Cover Art Archive", Data: small}
		p = art.Make(in)
		assert.Zero(t, p.Cover, "the cover is still the largest")
	})

	t.Run("track mode keeps each file's own front", func(t *testing.T) {
		a := &inspect.Album{Dir: "/a", Files: []inspect.File{file(t, "01.flac", big, back), file(t, "02.flac", small), {Name: "03.flac"}}}
		a.Files[2].Images = []tags.Image{{Type: "Back Cover", Width: 300, Height: 300}}
		in := art.Input{Album: a, Mode: intent.ModeTrack, Policy: policy(), Covers: []art.Image{cover("cover.jpg", small)}, Release: "r"}
		assert.False(t, art.NeedsRemote(in))
		p := art.Make(in)
		record(t.Name(), p)
		assert.Equal(t, []string{`cover.jpg is ignored with art = "track"`}, p.Warnings)
		assert.Equal(t, 2, len(p.Edits), "02.flac is already normal")
		assert.Zero(t, p.Edits[1].Change.Front, "a back cover alone is removed")

		in.Album = applied(t, a, p)
		assert.False(t, art.Make(in).Changes())
	})

	t.Run("no image anywhere", func(t *testing.T) {
		a := &inspect.Album{Dir: "/a", Files: []inspect.File{file(t, "01.flac")}}
		p := art.Make(art.Input{Album: a, Policy: policy()})
		assert.False(t, p.Changes())
		assert.Equal(t, []string{"source: none (no cover file or image to make one from)"}, p.Lines)
	})

	testkit.Golden(t, "plans.golden", golden.String())
}

type caa struct {
	images []mb.CoverImage
	data   map[string][]byte
	hits   int
}

func (c *caa) CoverArtIndex(context.Context, string) ([]mb.CoverImage, []byte, error) {
	c.hits++
	return c.images, []byte(`{"images":[{"id":7,"front":true,"approved":true,"image":"http://x/7.jpg"}]}`), nil
}

func (c *caa) CoverArtImage(_ context.Context, url string) ([]byte, error) {
	c.hits++
	return c.data[url], nil
}

func TestRemoteCaches(t *testing.T) {
	ctx := context.Background()
	src := &caa{images: []mb.CoverImage{{ID: "7", Front: true, Approved: true, Image: "http://x/7.jpg"}},
		data: map[string][]byte{"http://x/7.jpg": []byte("img")}}
	c := cache.Cache{Dir: t.TempDir()}
	r := art.Remote{Cache: c, Source: src}
	img, err := r.Front(ctx, "rel", false)
	assert.NoError(t, err)
	assert.Equal(t, "img", string(img.Data))
	assert.Equal(t, 2, src.hits)
	_, err = os.Stat(filepath.Join(c.Dir, "art", "rel", "7.jpg"))
	assert.NoError(t, err)

	_, err = r.Front(ctx, "rel", false)
	assert.NoError(t, err)
	assert.Equal(t, 2, src.hits, "both come from the cache")
	_, err = r.Front(ctx, "rel", true)
	assert.NoError(t, err)
	assert.Equal(t, 3, src.hits, "a refresh lists again; the image is cached by ID")
}

// TestApply writes a chosen cover and embeds it in real files.
func TestApply(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	fixture.FLAC{CoverWidth: 64}.Write(t, filepath.Join(dir, "01.flac"))
	fixture.WriteJPEG(t, filepath.Join(dir, "folder.jpg"), 2000, 1000)

	plan := func() *art.Plan {
		a, err := inspect.Read(ctx, dir, inspect.Options{})
		assert.NoError(t, err)
		covers, named, err := art.ReadLocal(a, policy())
		assert.NoError(t, err)
		return art.Make(art.Input{Album: a, Policy: policy(), Covers: covers, Named: named})
	}
	p := plan()
	assert.Equal(t, "cover.jpg", p.Cover.Name)
	_, err := (&art.Executor{Writer: &retag.Writer{}}).Apply(ctx, p)
	assert.NoError(t, err)

	got, err := tags.Read(filepath.Join(dir, "01.flac"))
	assert.NoError(t, err)
	assert.Equal(t, 1, len(got.Images))
	assert.Equal(t, 1024, got.Images[0].Width)
	assert.Equal(t, 512, got.Images[0].Height)
	data, err := os.ReadFile(filepath.Join(dir, "cover.jpg"))
	assert.NoError(t, err)
	info, err := art.Inspect(data)
	assert.NoError(t, err)
	assert.Equal(t, 2000, info.Width, "the cover file keeps the original")

	assert.False(t, plan().Changes())
}

// TestImport checks an import's plan: the cover file is written into the
// target from the chosen image, the files art takes it from are listed so
// the copy leaves them out, and the copy's plan reuses the choice.
func TestImport(t *testing.T) {
	big, small := fixture.JPEG(t, 1200, 1200), fixture.JPEG(t, 500, 500)
	a := &inspect.Album{Dir: "/rips/a", Files: []inspect.File{file(t, "01.flac", small)}}

	p := art.Make(art.Input{Album: a, Policy: policy(), Import: true,
		Covers: []art.Image{{Name: "cover.jpg", From: "cover.jpg", Data: big}}})
	assert.Equal(t, []string{"source: cover.jpg, 1200x1200 JPEG", "target: cover.jpg"}, p.Lines[:2])
	assert.Equal(t, []string{"cover.jpg"}, p.Uses)
	assert.Equal(t, big, p.Cover.Data)

	folder := art.Image{Name: "folder.jpg", From: "folder.jpg", Data: big}
	onRip := art.Make(art.Input{Album: a, Policy: policy(), Import: true, Named: []art.Image{folder}})
	assert.Equal(t, []string{"source: folder.jpg, 1200x1200 JPEG", "target: cover.jpg"}, onRip.Lines[:2])
	assert.Equal(t, []string{"folder.jpg"}, onRip.Uses)

	onCopy := art.Make(art.Input{Album: a, Policy: policy(), Import: true, RipChoice: onRip.Chosen})
	assert.Equal(t, onRip.Lines, onCopy.Lines, "the copy has no folder.jpg; the choice carries over")
	assert.Equal(t, onRip.Cover, onCopy.Cover)
	assert.False(t, art.NeedsRemote(art.Input{Album: a, Release: "r", RipChoice: onRip.Chosen}))

	// The rip's cover file is a candidate, not the cover: a larger Cover
	// Art Archive front wins, and the rip's file is still left out.
	small1 := art.Image{Name: "cover.jpg", From: "cover.jpg", Data: small}
	remote := &art.Image{From: "the Cover Art Archive", Data: big}
	assert.True(t, art.NeedsRemote(art.Input{Album: a, Release: "r", Import: true, Covers: []art.Image{small1}}))
	upgraded := art.Make(art.Input{Album: a, Policy: policy(), Import: true, Covers: []art.Image{small1}, Remote: remote})
	assert.Equal(t, []string{"source: the Cover Art Archive, 1200x1200 JPEG", "target: cover.jpg, replacing the rip's cover.jpg (500x500 JPEG)"},
		upgraded.Lines[:2])
	assert.Equal(t, big, upgraded.Cover.Data)
	assert.Equal(t, []string{"cover.jpg"}, upgraded.Uses)
	upgradedCopy := art.Make(art.Input{Album: a, Policy: policy(), Import: true, RipChoice: upgraded.Chosen})
	assert.Equal(t, upgraded.Lines, upgradedCopy.Lines, "the copy, without the rip's cover, says the same")

	embedded := art.Make(art.Input{Album: a, Policy: policy(), Import: true})
	assert.Equal(t, "source: the front cover in 01.flac, 500x500 JPEG", embedded.Lines[0])
	assert.Zero(t, embedded.Uses, "no file to leave out")
}
