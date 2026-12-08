package rename_test

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/alecthomas/assert/v2"

	"github.com/belak/turnip/internal/config"
	"github.com/belak/turnip/internal/fixture"
	"github.com/belak/turnip/internal/inspect"
	"github.com/belak/turnip/internal/meta"
	"github.com/belak/turnip/internal/paths"
	"github.com/belak/turnip/internal/rename"
	"github.com/belak/turnip/internal/review"
	"github.com/belak/turnip/internal/testkit"
)

const (
	root = "/music"
	rip  = "/rips/kind-of-blue"
)

func renderer(t *testing.T) *paths.Renderer {
	t.Helper()
	r, err := paths.New(config.Default().Paths)
	assert.NoError(t, err)
	return r
}

// track is a file named name whose tags say number and title.
func track(name string, number int, title string) inspect.File {
	tags := map[string][]string{
		"ALBUM": {"Kind of Blue"}, "ALBUMARTIST": {"Miles Davis"}, "DATE": {"1959"},
		"TITLE": {title}, "TRACKNUMBER": {fmt.Sprint(number)},
	}
	return inspect.File{Name: name, Tags: tags, Values: meta.FromTags(tags)}
}

// facts says what exists: the album directory and root on device 1, plus
// the given paths. Files get distinct inodes.
func facts(a *inspect.Album, exist ...string) rename.Facts {
	f := rename.Facts{Stat: map[string]rename.Stat{}, Dirs: map[string][]string{}}
	f.Stat[a.Dir] = rename.Stat{Exists: true, Dir: true, Dev: 1, Ino: 1}
	f.Stat[root] = rename.Stat{Exists: true, Dir: true, Dev: 1, Ino: 2}
	for i, file := range a.Files {
		f.Stat[a.Path(file)] = rename.Stat{Exists: true, Dev: 1, Ino: uint64(100 + i)}
	}
	for i, p := range exist {
		f.Stat[p] = rename.Stat{Exists: true, Dir: true, Dev: 1, Ino: uint64(200 + i)}
		parent := filepath.Dir(p)
		f.Dirs[parent] = append(f.Dirs[parent], filepath.Base(p))
	}
	return f
}

func input(t *testing.T, a *inspect.Album, f rename.Facts) rename.Input {
	return rename.Input{Album: a, Values: rename.FromTags(a), Root: root, Paths: renderer(t), Facts: f}
}

func TestMake(t *testing.T) {
	var golden strings.Builder
	record := func(name string, p *rename.Plan) {
		var b strings.Builder
		review.Render(&b, &p.Screen, review.Options{})
		golden.WriteString("=== " + name + "\n" + b.String() + "\n")
	}
	target := root + "/Miles Davis/Kind of Blue (1959)"

	t.Run("move in from outside the root", func(t *testing.T) {
		a := &inspect.Album{Dir: rip, Files: []inspect.File{track("01 so what.flac", 1, "So What"), track("02. Freddie Freeloader.flac", 2, "Freddie Freeloader")}}
		p := rename.Make(input(t, a, facts(a, root+"/Miles Davis")))
		record(t.Name(), p)
		assert.Equal(t, 0, len(p.Errors))
		assert.Equal(t, target, p.To)
		assert.Equal(t, []rename.Move{{From: "01 so what.flac", To: "01. So What.flac"}}, p.Moves)
		assert.Equal(t, 0, len(p.Prune), "the rip's parents are outside the root")
	})

	t.Run("path overrides", func(t *testing.T) {
		a := &inspect.Album{Dir: rip, Files: []inspect.File{track("01.flac", 1, "So What"), track("02.flac", 2, "Freddie Freeloader")}}
		in := input(t, a, facts(a))
		in.Overrides = []meta.Layer{{"album": {"Blue"}}, {"album": {"Blue"}, "title": {"Freddie"}}}
		p := rename.Make(in)
		assert.Equal(t, 0, len(p.Errors), "%q", p.Errors)
		assert.Equal(t, root+"/Miles Davis/Blue (1959)", p.To)
		assert.Equal(t, []string{"01. So What.flac", "02. Freddie.flac"}, p.Names)
	})

	t.Run("already in place", func(t *testing.T) {
		a := &inspect.Album{Dir: target, Files: []inspect.File{track("01. So What.flac", 1, "So What")}}
		f := facts(a, root+"/Miles Davis", target)
		f.Stat[target] = f.Stat[a.Dir]
		p := rename.Make(input(t, a, f))
		assert.False(t, p.Changes())
	})

	t.Run("a swap goes through an aside name", func(t *testing.T) {
		a := &inspect.Album{Dir: target, Files: []inspect.File{
			track("01. All Blues.flac", 1, "So What"),
			track("01. So What.flac", 1, "All Blues"),
		}}
		a.Files[1].Tags["TRACKNUMBER"] = []string{"2"}
		a.Files[1].Values = meta.FromTags(a.Files[1].Tags)
		a.Files[0].Name, a.Files[1].Name = "02. All Blues.flac", "01. So What.flac"
		a.Files[0].Tags["TITLE"], a.Files[1].Tags["TITLE"] = []string{"So What"}, []string{"All Blues"}
		a.Files[0].Tags["TRACKNUMBER"], a.Files[1].Tags["TRACKNUMBER"] = []string{"1"}, []string{"2"}
		for i := range a.Files {
			a.Files[i].Values = meta.FromTags(a.Files[i].Tags)
		}
		f := facts(a, root+"/Miles Davis", target)
		f.Stat[target] = f.Stat[a.Dir]
		p := rename.Make(input(t, a, f))
		record(t.Name(), p)
		assert.Equal(t, 0, len(p.Errors))
		aside := rename.Aside("02. All Blues.flac")
		assert.Equal(t, []rename.Move{
			{From: "01. So What.flac", To: aside},
			{From: "02. All Blues.flac", To: "01. So What.flac"},
			{From: aside, To: "02. All Blues.flac"},
		}, p.Moves)
	})

	t.Run("a chain renames from the end", func(t *testing.T) {
		a := &inspect.Album{Dir: target, Files: []inspect.File{
			track("a.flac", 1, "So What"), // to 01. So What.flac
			track("01. So What.flac", 2, "Freddie Freeloader"),
		}}
		f := facts(a, root+"/Miles Davis", target)
		f.Stat[target] = f.Stat[a.Dir]
		p := rename.Make(input(t, a, f))
		assert.Equal(t, []rename.Move{
			{From: "01. So What.flac", To: "02. Freddie Freeloader.flac"},
			{From: "a.flac", To: "01. So What.flac"},
		}, p.Moves)
	})

	t.Run("a case-only rename is not a conflict", func(t *testing.T) {
		a := &inspect.Album{Dir: target, Files: []inspect.File{track("01. so what.flac", 1, "So What")}}
		f := facts(a, root+"/Miles Davis", target)
		f.Stat[target] = f.Stat[a.Dir]
		p := rename.Make(input(t, a, f))
		assert.Equal(t, []rename.Move{{From: "01. so what.flac", To: "01. So What.flac", Same: true}}, p.Moves)
	})

	t.Run("an interrupted swap is finished", func(t *testing.T) {
		a := &inspect.Album{Dir: target, Files: []inspect.File{track(rename.Aside("01. So What.flac"), 1, "So What")}}
		f := facts(a, root+"/Miles Davis", target)
		f.Stat[target] = f.Stat[a.Dir]
		p := rename.Make(input(t, a, f))
		assert.Equal(t, []rename.Move{{From: rename.Aside("01. So What.flac"), To: "01. So What.flac"}}, p.Moves)

		a.Files[0].Name = rename.Aside("something else")
		p = rename.Make(input(t, a, f))
		assert.Equal(t, []string{a.Files[0].Name + " is left from an interrupted rename but matches no planned name; rename it by hand"}, p.Errors)
	})

	t.Run("prunes the old artist directory under the root", func(t *testing.T) {
		a := &inspect.Album{Dir: root + "/Miles Davis Sextet/Kind of Blue", Files: []inspect.File{track("01. So What.flac", 1, "So What")}}
		p := rename.Make(input(t, a, facts(a)))
		assert.Equal(t, []string{root + "/Miles Davis Sextet"}, p.Prune)
	})

	conflicts := []struct {
		name  string
		album *inspect.Album
		facts func(a *inspect.Album) rename.Facts
		want  string
	}{
		{
			name:  "two files with one target",
			album: &inspect.Album{Dir: rip, Files: []inspect.File{track("a.flac", 1, "So What"), track("b.flac", 1, "SO WHAT")}},
			facts: func(a *inspect.Album) rename.Facts { return facts(a) },
			want:  "collides with Miles Davis/Kind of Blue (1959)/01. So What.flac",
		},
		{
			name:  "the target album directory exists",
			album: &inspect.Album{Dir: rip, Files: []inspect.File{track("a.flac", 1, "So What")}},
			facts: func(a *inspect.Album) rename.Facts { return facts(a, root+"/Miles Davis", target) },
			want:  target + "/ already exists",
		},
		{
			name:  "a target that differs only in case",
			album: &inspect.Album{Dir: rip, Files: []inspect.File{track("a.flac", 1, "So What")}},
			facts: func(a *inspect.Album) rename.Facts { return facts(a, root+"/miles davis") },
			want:  root + "/Miles Davis collides with " + root + "/miles davis, which differs only in case or Unicode form",
		},
		{
			name:  "a symlink along the target",
			album: &inspect.Album{Dir: rip, Files: []inspect.File{track("a.flac", 1, "So What")}},
			facts: func(a *inspect.Album) rename.Facts {
				f := facts(a)
				f.Stat[root+"/Miles Davis"] = rename.Stat{Exists: true, Symlink: true}
				return f
			},
			want: root + "/Miles Davis is a symlink; turnip does not follow symlinks",
		},
		{
			name:  "another filesystem",
			album: &inspect.Album{Dir: rip, Files: []inspect.File{track("a.flac", 1, "So What")}},
			facts: func(a *inspect.Album) rename.Facts {
				f := facts(a)
				f.Stat[rip] = rename.Stat{Exists: true, Dir: true, Dev: 9}
				return f
			},
			want: rip + "/ is on another filesystem from the root " + root,
		},
		{
			name:  "inside its own directory",
			album: &inspect.Album{Dir: root, Files: []inspect.File{track("a.flac", 1, "So What")}},
			facts: func(a *inspect.Album) rename.Facts { return facts(a) },
			want:  target + "/ is inside the album directory " + root + "/",
		},
	}
	for _, c := range conflicts {
		t.Run(c.name, func(t *testing.T) {
			p := rename.Make(input(t, c.album, c.facts(c.album)))
			assert.Equal(t, 1, len(p.Errors), "%q", p.Errors)
			assert.Contains(t, p.Errors[0], c.want)
			assert.False(t, p.Changes())
		})
	}

	t.Run("a local album whose dates differ", func(t *testing.T) {
		a := &inspect.Album{Dir: rip, Files: []inspect.File{track("a.flac", 1, "So What"), track("b.flac", 2, "Blue")}}
		a.Files[1].Tags["DATE"] = []string{"1960"}
		a.Files[1].Values = meta.FromTags(a.Files[1].Tags)
		p := rename.Make(input(t, a, facts(a)))
		record(t.Name(), p)
		assert.Equal(t, 1, len(p.Errors))
		assert.Contains(t, p.Errors[0], "track is outside the album directory Miles Davis/Kind of Blue (1959)")
	})

	testkit.Golden(t, "plans.golden", golden.String())
}

// TestApply runs a plan against real files and plans again: the second
// plan changes nothing.
func TestApply(t *testing.T) {
	ctx := context.Background()
	base, err := filepath.EvalSymlinks(t.TempDir())
	assert.NoError(t, err)
	musicRoot := filepath.Join(base, "music")
	src := filepath.Join(musicRoot, "Old Artist", "kob")
	// The titles were swapped by hand; the names follow.
	fixture.FLAC{Tags: fixture.Tags("ALBUM", "Kind of Blue", "ALBUMARTIST", "Miles Davis", "DATE", "1959", "TITLE", "Intro", "TRACKNUMBER", "2")}.Write(t, filepath.Join(src, "01. So What.flac"))
	fixture.FLAC{Tags: fixture.Tags("ALBUM", "Kind of Blue", "ALBUMARTIST", "Miles Davis", "DATE", "1959", "TITLE", "So What", "TRACKNUMBER", "1"), Tone: 500}.Write(t, filepath.Join(src, "02. Intro.flac"))
	fixture.WriteFile(t, filepath.Join(src, "scans", "back.jpg"), []byte("x"))

	plan := func() *rename.Plan {
		a, err := inspect.Read(ctx, src, inspect.Options{})
		if err != nil {
			a, err = inspect.Read(ctx, filepath.Join(musicRoot, "Miles Davis", "Kind of Blue (1959)"), inspect.Options{})
		}
		assert.NoError(t, err)
		in := rename.Input{Album: a, Values: rename.FromTags(a), Root: musicRoot, Paths: renderer(t)}
		in, err = rename.Load(in)
		assert.NoError(t, err)
		return rename.Make(in)
	}
	p := plan()
	assert.Equal(t, 0, len(p.Errors), "%q", p.Errors)
	assert.Equal(t, 3, len(p.Moves), "a swap: aside, then two")
	assert.NoError(t, rename.Executor{}.Apply(ctx, p))

	dst := filepath.Join(musicRoot, "Miles Davis", "Kind of Blue (1959)")
	for _, name := range []string{"01. So What.flac", "02. Intro.flac", "scans/back.jpg"} {
		_, err := os.Stat(filepath.Join(dst, name))
		assert.NoError(t, err, name)
	}
	_, err = os.Stat(filepath.Join(musicRoot, "Old Artist"))
	assert.True(t, os.IsNotExist(err), "the emptied artist directory is removed")

	again := plan()
	assert.False(t, again.Changes(), "%+v", again)
}

func TestApplyDiscFolders(t *testing.T) {
	ctx := context.Background()
	base, err := filepath.EvalSymlinks(t.TempDir())
	assert.NoError(t, err)
	dir := filepath.Join(base, "music", "Artist", "Album (2000)")
	tags := func(disc, title string) [][2]string {
		return fixture.Tags("ALBUM", "Album", "ALBUMARTIST", "Artist", "DATE", "2000",
			"DISCNUMBER", disc, "DISCTOTAL", "2", "TITLE", title, "TRACKNUMBER", "1")
	}
	fixture.FLAC{Tags: tags("1", "One")}.Write(t, filepath.Join(dir, "CD1", "01.flac"))
	fixture.FLAC{Tags: tags("2", "Two"), Tone: 500}.Write(t, filepath.Join(dir, "CD2", "01.flac"))
	fixture.WriteFile(t, filepath.Join(dir, "CD1", "rip.log"), []byte("log"))

	plan := func() *rename.Plan {
		a, err := inspect.Read(ctx, dir, inspect.Options{AnyDiscFolder: true})
		assert.NoError(t, err)
		in := rename.Input{Album: a, Values: rename.FromTags(a), Root: filepath.Join(base, "music"), Paths: renderer(t)}
		in, err = rename.Load(in)
		assert.NoError(t, err)
		return rename.Make(in)
	}
	p := plan()
	assert.Equal(t, 0, len(p.Errors), "%q", p.Errors)
	assert.NoError(t, rename.Executor{}.Apply(ctx, p))

	for _, name := range []string{"1.01. One.flac", "2.01. Two.flac", "CD1/rip.log"} {
		_, err := os.Stat(filepath.Join(dir, name))
		assert.NoError(t, err, name)
	}
	_, err = os.Stat(filepath.Join(dir, "CD2"))
	assert.True(t, os.IsNotExist(err), "the emptied disc folder is removed")

	again := plan()
	assert.False(t, again.Changes(), "%+v", again)
}
