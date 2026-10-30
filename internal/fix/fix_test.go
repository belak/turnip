package fix

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/alecthomas/assert/v2"

	"github.com/belak/turnip/internal/art"
	"github.com/belak/turnip/internal/catalog"
	"github.com/belak/turnip/internal/config"
	"github.com/belak/turnip/internal/db"
	"github.com/belak/turnip/internal/fixture"
	"github.com/belak/turnip/internal/flac"
	"github.com/belak/turnip/internal/fsafe"
	"github.com/belak/turnip/internal/meta"
	"github.com/belak/turnip/internal/paths"
	"github.com/belak/turnip/internal/review"
	"github.com/belak/turnip/internal/tags"
)

type env struct {
	root fsafe.Root
	db   *db.DB
	pl   *Planner
}

func newEnv(t *testing.T, replayGain bool) *env {
	t.Helper()
	dir := t.TempDir()
	master := filepath.Join(dir, "master")
	assert.NoError(t, os.Mkdir(master, 0o755))
	root, err := fsafe.NewRoot(master)
	assert.NoError(t, err)
	d, err := db.Open(context.Background(), filepath.Join(dir, "turnip.db"))
	assert.NoError(t, err)
	t.Cleanup(func() { d.Close() })
	cfg := config.Default()
	r, err := paths.New(cfg.Paths)
	assert.NoError(t, err)
	return &env{root: root, db: d, pl: &Planner{Root: root, Renderer: r, Art: art.FromConfig(cfg.Art), ReplayGain: replayGain}}
}

// trackOpts describes one generated track.
type trackOpts struct {
	name  string
	tags  []string
	cover int
	tone  int
}

// local writes an album under the master at dir and records it as a local
// album whose fields come from the files' tags.
func (e *env) local(t *testing.T, dir string, tracks ...trackOpts) int64 {
	t.Helper()
	ctx := context.Background()
	na := catalog.NewAlbum{Path: dir}
	for i, tr := range tracks {
		abs := filepath.Join(e.root.Path, dir, tr.name)
		tone := tr.tone
		if tone == 0 {
			tone = 300 + 37*i
		}
		fixture.FLAC{Tags: fixture.Tags(tr.tags...), CoverWidth: tr.cover, Tone: tone}.Write(t, abs)
		f, err := tags.Read(abs)
		assert.NoError(t, err)
		id, err := flac.AudioIdentity(ctx, abs)
		assert.NoError(t, err)
		na.Tracks = append(na.Tracks, catalog.NewTrack{
			File: tr.name, AudioID: id, Length: f.Audio.Length,
			SampleRate: f.Audio.SampleRate, BitDepth: f.Audio.BitDepth, Channels: f.Audio.Channels,
			Fields: catalog.Classify(meta.Values{}, meta.FromTags(f.Tags)),
		})
	}
	id, err := catalog.AddAlbum(ctx, e.db.Q, na)
	assert.NoError(t, err)
	return id
}

func song(n int, extra ...string) trackOpts {
	kv := []string{"ALBUMARTIST", "Artist", "ALBUM", "Album", "DATE", "2000",
		"TITLE", fmt.Sprintf("Song %d", n), "ARTIST", "Artist", "TRACKNUMBER", fmt.Sprint(n)}
	return trackOpts{name: fmt.Sprintf("%02d %s.flac", n, fmt.Sprintf("song%d", n)), tags: append(kv, extra...)}
}

func (e *env) plan(t *testing.T, id int64) *Plan {
	t.Helper()
	a, err := catalog.LoadAlbum(context.Background(), e.db.Q, id)
	assert.NoError(t, err)
	return e.pl.Plan(context.Background(), a)
}

func (e *env) apply(t *testing.T, p *Plan) {
	t.Helper()
	ex := &Executor{Root: e.root, DB: e.db}
	assert.NoError(t, ex.Apply(context.Background(), p))
}

func (e *env) read(t *testing.T, rel string) *tags.File {
	t.Helper()
	f, err := tags.Read(filepath.Join(e.root.Path, rel))
	assert.NoError(t, err)
	return f
}

func (e *env) exists(rel string) bool {
	_, err := os.Lstat(filepath.Join(e.root.Path, rel))
	return err == nil
}

func screen(p *Plan) string {
	var b strings.Builder
	review.Render(&b, p.Review(), review.Options{})
	return b.String()
}

func TestFixRenamesRetagsAndMoves(t *testing.T) {
	e := newEnv(t, false)
	id := e.local(t, "rips/album", song(1, "COMMENT", "EAC"), song(2, "COMMENT", "EAC", "YEAR", "2000"))
	fixture.WriteFile(t, filepath.Join(e.root.Path, "rips/album/rip.log"), []byte("log"))

	p := e.plan(t, id)
	assert.Equal(t, 0, len(p.Errs), "%v", p.Errs)
	assert.Equal(t, "Artist/Album (2000)", p.Dir)
	assert.True(t, p.HasWork())
	out := screen(p)
	for _, want := range []string{
		"rips/album/  →  Artist/Album (2000)/",
		"01 song1.flac  →  01. Song 1.flac",
		"REMOVED (every track)",
		"COMMENT  EAC",
		"not in library",
		"TRACKTOTAL    +  2  derived",
	} {
		assert.Contains(t, out, want)
	}

	e.apply(t, p)
	assert.False(t, e.exists("rips"), "emptied directories are removed")
	assert.True(t, e.exists("Artist/Album (2000)/rip.log"), "other files move with the album")
	f := e.read(t, "Artist/Album (2000)/02. Song 2.flac")
	assert.Equal(t, map[string][]string{
		"ALBUMARTIST": {"Artist"}, "ALBUM": {"Album"}, "DATE": {"2000"}, "TITLE": {"Song 2"},
		"ARTIST": {"Artist"}, "TRACKNUMBER": {"2"}, "TRACKTOTAL": {"2"},
	}, f.Tags)

	a, err := catalog.LoadAlbum(context.Background(), e.db.Q, id)
	assert.NoError(t, err)
	assert.Equal(t, "Artist/Album (2000)", a.Path)
	assert.Equal(t, "01. Song 1.flac", a.Tracks[0].File)

	again := e.plan(t, id)
	assert.Equal(t, 0, len(again.Errs), "%v", again.Errs)
	assert.False(t, again.HasWork(), "%s", screen(again))
}

func TestFixOutsideEditIsOverwritten(t *testing.T) {
	e := newEnv(t, false)
	id := e.local(t, "Artist/Album (2000)", song(1))
	e.apply(t, e.plan(t, id))
	rel := "Artist/Album (2000)/01. Song 1.flac"
	f := e.read(t, rel)
	f.Tags["TITLE"] = []string{"Edited"}
	f.Tags["GENRE"] = []string{"Jazz"}
	assert.NoError(t, tags.Write(filepath.Join(e.root.Path, rel), f.Tags, nil))

	p := e.plan(t, id)
	out := screen(p)
	assert.Contains(t, out, "TITLE  Edited  →  Song 1  override")
	assert.Contains(t, out, "GENRE  Jazz  "+review.LostFlag)
	e.apply(t, p)
	assert.Equal(t, []string{"Song 1"}, e.read(t, rel).Tags["TITLE"])
	assert.Equal(t, 0, len(e.read(t, rel).Tags["GENRE"]))
}

func TestFixCover(t *testing.T) {
	t.Run("cover file is embedded at most 1024", func(t *testing.T) {
		e := newEnv(t, false)
		id := e.local(t, "Artist/Album (2000)", song(1))
		fixture.WriteJPEG(t, filepath.Join(e.root.Path, "Artist/Album (2000)/cover.jpg"), 1500, 1500)
		p := e.plan(t, id)
		assert.Contains(t, screen(p), "+  1024×1024 JPEG")
		e.apply(t, p)
		f := e.read(t, "Artist/Album (2000)/01. Song 1.flac")
		info, err := art.Inspect(f.Front)
		assert.NoError(t, err)
		assert.Equal(t, 1024, info.Width)
		assert.False(t, e.plan(t, id).HasWork())
	})

	t.Run("embedded cover becomes the cover file", func(t *testing.T) {
		e := newEnv(t, false)
		tr := song(1)
		tr.cover = 600
		tr.name = "01. Song 1.flac"
		id := e.local(t, "Artist/Album (2000)", tr)
		p := e.plan(t, id)
		assert.NotZero(t, p.Cover)
		assert.Contains(t, screen(p), "cover.jpg: written from the embedded front cover (600×600 JPEG")
		e.apply(t, p)
		assert.True(t, e.exists("Artist/Album (2000)/cover.jpg"))
		assert.False(t, e.plan(t, id).HasWork())
	})

	t.Run("other pictures are removed", func(t *testing.T) {
		e := newEnv(t, false)
		abs := filepath.Join(e.root.Path, "Artist/Album (2000)", song(1).name)
		id := e.local(t, "Artist/Album (2000)", song(1))
		fixture.FLAC{Tags: fixture.Tags(song(1).tags...), Tone: 300,
			Pictures: []fixture.Picture{{Type: 4, MIME: "image/jpeg", Data: fixture.JPEG(t, 50, 50)}}}.Write(t, abs)
		p := e.plan(t, id)
		assert.Contains(t, screen(p), PicturesTag+"  Back Cover")
		e.apply(t, p)
		assert.Equal(t, 0, len(e.read(t, "Artist/Album (2000)/01. Song 1.flac").Images))
	})
}

func TestFixCollisions(t *testing.T) {
	e := newEnv(t, false)
	id := e.local(t, "rips/a", song(1))
	assert.NoError(t, os.MkdirAll(filepath.Join(e.root.Path, "Artist/Album (2000)"), 0o755))
	p := e.plan(t, id)
	assert.Equal(t, []string{"Artist/Album (2000)/ already exists"}, p.Errs)

	e2 := newEnv(t, false)
	a := e2.local(t, "rips/a", song(1))
	b := e2.local(t, "Artist/Album (2000)", song(1))
	e2.pl.Others = map[string]int64{paths.Fold("Artist/Album (2000)"): b, paths.Fold("rips/a"): a}
	assert.Equal(t, []string{"Artist/Album (2000)/ is another album's path"}, e2.plan(t, a).Errs)

	e3 := newEnv(t, false)
	c := e3.local(t, "Artist/Album (2000)", song(1))
	fixture.WriteFile(t, filepath.Join(e3.root.Path, "Artist/Album (2000)/01. Song 1.flac"), []byte("not a track"))
	errs := e3.plan(t, c).Errs
	assert.Equal(t, 1, len(errs))
	assert.Contains(t, errs[0], "already taken by a file that is not a track")
}

func TestFixMissing(t *testing.T) {
	e := newEnv(t, false)
	id := e.local(t, "Artist/Album (2000)", song(1), song(2))
	assert.NoError(t, os.RemoveAll(filepath.Join(e.root.Path, "Artist")))
	p := e.plan(t, id)
	assert.True(t, p.Missing)
	assert.Contains(t, screen(p), "MISSING")
	e.apply(t, p)
	_, err := e.db.Q.GetAlbum(context.Background(), id)
	assert.IsError(t, err, sql.ErrNoRows)

	t.Run("one track gone is an error", func(t *testing.T) {
		e := newEnv(t, false)
		id := e.local(t, "Artist/Album (2000)", song(1), song(2))
		assert.NoError(t, os.Remove(filepath.Join(e.root.Path, "Artist/Album (2000)", song(2).name)))
		p := e.plan(t, id)
		assert.False(t, p.Missing)
		assert.Equal(t, 1, len(p.Errs))
		assert.Contains(t, p.Errs[0], "missing; restore it")
	})
}

// TestFixUnsafeAlbumPath checks that only an absent album directory is
// missing; anything else at its path is an error that keeps the album.
func TestFixUnsafeAlbumPath(t *testing.T) {
	const dir = "Artist/Album (2000)"
	for _, tc := range []struct {
		name  string
		setup func(t *testing.T, master string)
		want  string
	}{
		{"symlink", func(t *testing.T, master string) {
			moved := filepath.Join(master, "moved")
			assert.NoError(t, os.Rename(filepath.Join(master, dir), moved))
			assert.NoError(t, os.Symlink(moved, filepath.Join(master, dir)))
		}, "symlink at"},
		{"file", func(t *testing.T, master string) {
			assert.NoError(t, os.RemoveAll(filepath.Join(master, dir)))
			assert.NoError(t, os.WriteFile(filepath.Join(master, dir), nil, 0o644))
		}, dir + " is not a directory"},
		{"parent is a file", func(t *testing.T, master string) {
			assert.NoError(t, os.RemoveAll(filepath.Join(master, "Artist")))
			assert.NoError(t, os.WriteFile(filepath.Join(master, "Artist"), nil, 0o644))
		}, "not a directory"},
		{"permission denied", func(t *testing.T, master string) {
			if os.Geteuid() == 0 {
				t.Skip("root ignores permissions")
			}
			parent := filepath.Join(master, "Artist")
			assert.NoError(t, os.Chmod(parent, 0))
			t.Cleanup(func() { _ = os.Chmod(parent, 0o755) })
		}, "permission denied"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := newEnv(t, false)
			id := e.local(t, dir, song(1), song(2))
			tc.setup(t, e.root.Path)
			p := e.plan(t, id)
			assert.False(t, p.Missing)
			assert.Equal(t, 1, len(p.Errs), "%v", p.Errs)
			assert.Contains(t, p.Errs[0], tc.want)
			err := (&Executor{Root: e.root, DB: e.db}).Apply(context.Background(), p)
			assert.Error(t, err)
			_, err = e.db.Q.GetAlbum(context.Background(), id)
			assert.NoError(t, err)
		})
	}
}

// TestFixUnsafeMoveTarget checks that an album gone from its recorded path
// is not missing when its desired path cannot be checked.
func TestFixUnsafeMoveTarget(t *testing.T) {
	e := newEnv(t, false)
	id := e.local(t, "rips/a", song(1), song(2))
	moved := filepath.Join(e.root.Path, "moved")
	assert.NoError(t, os.Rename(filepath.Join(e.root.Path, "rips/a"), moved))
	assert.NoError(t, os.MkdirAll(filepath.Join(e.root.Path, "Artist"), 0o755))
	assert.NoError(t, os.Symlink(moved, filepath.Join(e.root.Path, "Artist/Album (2000)")))
	p := e.plan(t, id)
	assert.False(t, p.Missing)
	assert.Equal(t, 1, len(p.Errs), "%v", p.Errs)
	assert.Contains(t, p.Errs[0], "symlink at")
}

func TestFixRecoversInterruptedMoves(t *testing.T) {
	e := newEnv(t, false)
	id := e.local(t, "rips/a", song(1), song(2))
	// A crash after moving the directory and one file, before recording.
	assert.NoError(t, os.MkdirAll(filepath.Join(e.root.Path, "Artist"), 0o755))
	assert.NoError(t, os.Rename(filepath.Join(e.root.Path, "rips/a"), filepath.Join(e.root.Path, "Artist/Album (2000)")))
	assert.NoError(t, os.Rename(filepath.Join(e.root.Path, "Artist/Album (2000)", song(1).name),
		filepath.Join(e.root.Path, "Artist/Album (2000)/01. Song 1.flac")))

	p := e.plan(t, id)
	assert.Equal(t, 0, len(p.Errs), "%v", p.Errs)
	assert.False(t, p.Missing)
	assert.Equal(t, "Artist/Album (2000)", p.From)
	e.apply(t, p)
	a, err := catalog.LoadAlbum(context.Background(), e.db.Q, id)
	assert.NoError(t, err)
	assert.Equal(t, "Artist/Album (2000)", a.Path)
	assert.Equal(t, []string{"01. Song 1.flac", "02. Song 2.flac"}, []string{a.Tracks[0].File, a.Tracks[1].File})
	assert.False(t, e.plan(t, id).HasWork())
}

func TestFixRefusesChangedFile(t *testing.T) {
	e := newEnv(t, false)
	id := e.local(t, "Artist/Album (2000)", song(1, "COMMENT", "x"))
	p := e.plan(t, id)
	rel := filepath.Join(e.root.Path, "Artist/Album (2000)", song(1).name)
	later := time.Now().Add(time.Hour)
	assert.NoError(t, os.Chtimes(rel, later, later))
	err := (&Executor{Root: e.root, DB: e.db}).Apply(context.Background(), p)
	assert.IsError(t, err, errChanged)
}

func TestFixReplayGain(t *testing.T) {
	e := newEnv(t, true)
	id := e.local(t, "Artist/Album (2000)", song(1, "REPLAYGAIN_TRACK_GAIN", "-1.00 dB"), song(2))
	p := e.plan(t, id)
	assert.True(t, p.Measure)
	out := screen(p)
	assert.Contains(t, out, "ReplayGain: measured for 2 tracks")
	assert.NotContains(t, out, "REPLAYGAIN_TRACK_GAIN")
	e.apply(t, p)
	f := e.read(t, "Artist/Album (2000)/01. Song 1.flac")
	assert.Equal(t, 1, len(f.Tags["REPLAYGAIN_ALBUM_GAIN"]))
	assert.NotEqual(t, []string{"-1.00 dB"}, f.Tags["REPLAYGAIN_TRACK_GAIN"])
	assert.False(t, e.plan(t, id).HasWork())

	// A re-rip changes the audio identity: gain is measured again.
	abs := filepath.Join(e.root.Path, "Artist/Album (2000)/02. Song 2.flac")
	fixture.FLAC{Tags: fixture.Tags(song(2).tags...), Tone: 900}.Write(t, abs)
	p = e.plan(t, id)
	assert.True(t, p.Tracks[1].AudioChanged)
	assert.True(t, p.Measure)
	assert.Contains(t, screen(p), "audio changed since it was recorded")
	e.apply(t, p)
	a, err := catalog.LoadAlbum(context.Background(), e.db.Q, id)
	assert.NoError(t, err)
	assert.Equal(t, p.Tracks[1].Audio, a.Tracks[1].AudioID)
	assert.NotZero(t, a.Tracks[1].Gain)
	assert.False(t, e.plan(t, id).HasWork())

	gains, err := e.db.Q.ListGain(context.Background())
	assert.NoError(t, err)
	assert.Equal(t, 2, len(gains))
}
