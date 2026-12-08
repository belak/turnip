package mirror_test

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/alecthomas/assert/v2"

	"github.com/belak/turnip/internal/cache"
	"github.com/belak/turnip/internal/config"
	"github.com/belak/turnip/internal/fixture"
	"github.com/belak/turnip/internal/inspect"
	"github.com/belak/turnip/internal/mirror"
	"github.com/belak/turnip/internal/mp3"
	"github.com/belak/turnip/internal/tags"
)

type world struct {
	library, root string
	settings      mirror.Settings
}

func newWorld(t *testing.T) *world {
	t.Helper()
	w := &world{library: t.TempDir(), root: t.TempDir()}
	w.settings = mirror.Settings{Name: "default", Root: w.root, LAME: []string{"-V", "0"}, Art: config.ArtEmbed, ArtMax: 500, Quality: 90}
	dir := filepath.Join(w.library, "Artist", "Album")
	for i, title := range []string{"One", "Two"} {
		fixture.FLAC{
			Tags: fixture.Tags("TITLE", title, "TRACKNUMBER", []string{"1", "2"}[i], "TRACKTOTAL", "2",
				"ALBUM", "Album", "ALBUMARTIST", "Artist", "REPLAYGAIN_TRACK_GAIN", "-1.00 dB"),
			Tone: 440 + 220*i, CoverWidth: 700,
		}.Write(t, filepath.Join(dir, []string{"01. One.flac", "02. Two.flac"}[i]))
	}
	fixture.WriteJPEG(t, filepath.Join(dir, "cover.jpg"), 700, 700)
	fixture.WriteFile(t, filepath.Join(dir, "turnip.toml"), []byte("mb_release = \"\"\n"))
	// A player's own directory, which the mirror never looks in.
	fixture.WriteFile(t, filepath.Join(w.root, ".rockbox", "config.cfg"), []byte("x"))
	return w
}

func (w *world) plan(t *testing.T) *mirror.Sync {
	t.Helper()
	y := &mirror.Syncer{
		Settings: w.settings, Library: w.library,
		Read: func(ctx context.Context, dir string) (*inspect.Album, error) {
			return inspect.Read(ctx, dir, inspect.Options{})
		},
	}
	s, err := y.Plan(context.Background())
	assert.NoError(t, err)
	return s
}

func (w *world) sync(t *testing.T) mirror.Result {
	t.Helper()
	s := w.plan(t)
	var done []string
	ex := &mirror.Executor{Settings: w.settings, Done: func(p *mirror.Plan) { done = append(done, p.Rel) }}
	res, err := ex.Apply(context.Background(), s.Plans)
	assert.NoError(t, err)
	assert.Zero(t, res.Failed)
	var want []string
	for _, p := range s.Plans {
		want = append(want, p.Rel)
	}
	slices.Sort(want)
	slices.Sort(done)
	assert.Equal(t, want, done, "every album is done")
	again := w.plan(t)
	assert.False(t, again.Changes(), "idempotent: %+v", again.Plans)
	return res
}

func readMP3(t *testing.T, path string) *tags.File {
	t.Helper()
	f, err := tags.Read(path)
	assert.NoError(t, err)
	return f
}

func TestSync(t *testing.T) {
	w := newWorld(t)
	src := filepath.Join(w.library, "Artist", "Album")
	dst := filepath.Join(w.root, "Artist", "Album")

	res := w.sync(t)
	assert.Equal(t, 2, res.Encoded)
	one := readMP3(t, filepath.Join(dst, "01. One.mp3"))
	assert.Equal(t, []string{"One"}, one.Tags["TITLE"])
	assert.Equal(t, []string{"1/2"}, one.Tags["TRACKNUMBER"])
	assert.Equal(t, []string{"-1.00 dB"}, one.Tags["REPLAYGAIN_TRACK_GAIN"])
	assert.Equal(t, []string{"lame --noreplaygain -V 0"}, one.Tags[mirror.EncoderTag])
	assert.Equal(t, 1, len(one.Images))
	assert.Equal(t, 500, one.Images[0].Width, "the cover is scaled to art_max")
	entries, err := os.ReadDir(dst)
	assert.NoError(t, err)
	assert.Equal(t, 2, len(entries), "only the audio: no cover.jpg, no staging")
	id, err := mp3.FrameHash(filepath.Join(dst, "01. One.mp3"))
	assert.NoError(t, err)

	t.Run("a tag change retags", func(t *testing.T) {
		assert.NoError(t, tags.Update(filepath.Join(src, "01. One.flac"), tags.Change{Text: map[string][]string{
			"TITLE": {"Uno"}, "TRACKNUMBER": {"1"}, "TRACKTOTAL": {"2"}, "ALBUM": {"Album"}, "ALBUMARTIST": {"Artist"},
		}}))
		res := w.sync(t)
		assert.Equal(t, mirror.Result{Written: 1}, res)
		assert.Equal(t, []string{"Uno"}, readMP3(t, filepath.Join(dst, "01. One.mp3")).Tags["TITLE"])
		got, err := mp3.FrameHash(filepath.Join(dst, "01. One.mp3"))
		assert.NoError(t, err)
		assert.Equal(t, id, got, "the audio is untouched")
	})

	t.Run("a rename moves", func(t *testing.T) {
		assert.NoError(t, os.Rename(filepath.Join(src, "01. One.flac"), filepath.Join(src, "01. Uno.flac")))
		res := w.sync(t)
		assert.Equal(t, mirror.Result{Moved: 1}, res)
		_, err := os.Stat(filepath.Join(dst, "01. Uno.mp3"))
		assert.NoError(t, err)
	})

	t.Run("a moved album moves without encoding", func(t *testing.T) {
		moved := filepath.Join(w.library, "Artist", "Album (2001)")
		assert.NoError(t, os.Rename(src, moved))
		src = moved
		res := w.sync(t)
		assert.Equal(t, mirror.Result{Moved: 2, Pruned: 1}, res)
		_, err := os.Stat(dst)
		assert.True(t, os.IsNotExist(err), "the old directory is gone")
		dst = filepath.Join(w.root, "Artist", "Album (2001)")
	})

	t.Run("other settings encode again", func(t *testing.T) {
		w.settings.LAME = []string{"-V", "2"}
		res := w.sync(t)
		assert.Equal(t, mirror.Result{Encoded: 2}, res)
		assert.Equal(t, []string{"lame --noreplaygain -V 2"}, readMP3(t, filepath.Join(dst, "02. Two.mp3")).Tags[mirror.EncoderTag])
	})

	t.Run("art file writes cover.jpg instead", func(t *testing.T) {
		w.settings.Art = config.ArtFile
		res := w.sync(t)
		assert.Equal(t, mirror.Result{Written: 2, Covers: 1}, res)
		assert.Equal(t, 0, len(readMP3(t, filepath.Join(dst, "02. Two.mp3")).Images))
		_, err := os.Stat(filepath.Join(dst, mirror.CoverName))
		assert.NoError(t, err)
	})

	t.Run("an album gone from the library goes", func(t *testing.T) {
		fixture.WriteFile(t, filepath.Join(w.root, "Other", "Album", "notes.txt"), []byte("mine"))
		fixture.FLAC{Tags: fixture.Tags("TITLE", "Kept"), Tone: 1000}.Write(t, filepath.Join(w.library, "Kept", "01.flac"))
		fixture.WriteFile(t, filepath.Join(w.library, "Kept", "turnip.toml"), []byte("mb_release = \"\"\n"))
		assert.NoError(t, os.RemoveAll(filepath.Join(w.library, "Artist")))
		res := w.sync(t)
		assert.Equal(t, mirror.Result{Removed: 3, Pruned: 1, Encoded: 1}, res)
		entries, err := os.ReadDir(w.root)
		assert.NoError(t, err)
		var names []string
		for _, e := range entries {
			names = append(names, e.Name())
		}
		assert.Equal(t, []string{".rockbox", "Kept", "Other"}, names, "empty parents go, other files stay")
	})
}

// TestEmptyLibrary refuses to plan a library with no albums over a
// mirror with some: it is more likely unmounted than emptied.
func TestEmptyLibrary(t *testing.T) {
	w := newWorld(t)
	w.sync(t)
	assert.NoError(t, os.RemoveAll(filepath.Join(w.library, "Artist")))
	y := &mirror.Syncer{Settings: w.settings, Library: w.library}
	_, err := y.Plan(context.Background())
	assert.EqualError(t, err, "the library at "+w.library+" has no albums; is it mounted?")
}

func TestApplyRefusesChangedSource(t *testing.T) {
	w := newWorld(t)
	s := w.plan(t)
	path := filepath.Join(w.library, "Artist", "Album", "02. Two.flac")
	assert.NoError(t, tags.Update(path, tags.Change{Text: map[string][]string{"TITLE": {"Dos"}}}))
	ex := &mirror.Executor{Settings: w.settings, Jobs: 1}
	res, err := ex.Apply(context.Background(), s.Plans)
	assert.NoError(t, err)
	assert.Equal(t, 1, len(res.Failed))
	assert.Contains(t, res.Failed[0].Error(), "changed since it was read")
	assert.Equal(t, 1, res.Encoded, "the album's other file is in place")
}

func TestApplyInterrupted(t *testing.T) {
	w := newWorld(t)
	s := w.plan(t)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err := (&mirror.Executor{Settings: w.settings}).Apply(ctx, s.Plans)
	assert.Error(t, err)
	entries, err := os.ReadDir(filepath.Join(w.root, "Artist", "Album"))
	assert.NoError(t, err)
	assert.Equal(t, 0, len(entries), "nothing half-written")
}

func TestMirrorDirs(t *testing.T) {
	root := t.TempDir()
	for _, p := range []string{"A/B/01.flac", "A/B/cover.jpg", "A/B/CD2/01.flac", "A/notes.txt", ".turnip-staging/x/01.flac", "C/.hidden/01.flac", "D/01.FLAC", "E/.DS_Store"} {
		fixture.WriteFile(t, filepath.Join(root, p), nil)
	}
	got, err := mirror.MirrorDirs(root)
	assert.NoError(t, err)
	assert.Equal(t, []string{"A", "A/B", "A/B/CD2", "D"}, got, "E holds only hidden files")
}

// TestReadDest leaves out hidden files and directories: staging, a
// desktop's files, and the albums below.
func TestReadDest(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "A")
	fixture.FLAC{}.WriteMP3(t, filepath.Join(dir, "01.mp3"))
	for _, p := range []string{".DS_Store", "._01.mp3", ".turnip-tmp-x/01.mp3", "CD2/01.mp3", "notes.txt", "cover.jpg"} {
		fixture.WriteFile(t, filepath.Join(dir, p), []byte("x"))
	}
	d, err := mirror.ReadDest(root, "A")
	assert.NoError(t, err)
	assert.Equal(t, 1, len(d.Files))
	assert.Equal(t, "A/01.mp3", d.Files[0].Rel)
	assert.Equal(t, "", d.Files[0].Source(), "not made by turnip")
	assert.Equal(t, []string{"notes.txt"}, d.Other)
	assert.Equal(t, mirror.Hash([]byte("x")), d.Cover)

	d, err = mirror.ReadDest(root, "missing")
	assert.NoError(t, err)
	assert.Equal(t, &mirror.Dest{Dir: filepath.Join(root, "missing")}, d)
}

// TestSnapshots skips an album nothing touched, and reads it again when
// anything did, even a write that put the old mtime back.
func TestSnapshots(t *testing.T) {
	ctx := context.Background()
	w := newWorld(t)
	c := cache.Cache{Dir: t.TempDir()}
	reads := 0
	plan := func() *mirror.Sync {
		t.Helper()
		y := &mirror.Syncer{
			Settings: w.settings, Library: w.library, Snapshots: &mirror.Snapshots{Cache: c, Settings: w.settings, Library: w.library},
			Read: func(ctx context.Context, dir string) (*inspect.Album, error) {
				reads++
				return inspect.Read(ctx, dir, inspect.Options{})
			},
		}
		s, err := y.Plan(ctx)
		assert.NoError(t, err)
		return s
	}
	apply := func(s *mirror.Sync) {
		t.Helper()
		ex := &mirror.Executor{Settings: w.settings, Done: func(p *mirror.Plan) { assert.NoError(t, s.Done(p)) }}
		res, err := ex.Apply(ctx, s.Plans)
		assert.NoError(t, err)
		assert.Zero(t, res.Failed)
	}

	apply(plan())
	assert.Equal(t, 1, reads)
	s := plan()
	assert.Equal(t, 1, reads, "in sync since the last apply: not read")
	assert.Equal(t, 1, s.UpToDate)

	path := filepath.Join(w.library, "Artist", "Album", "01. One.flac")
	info, err := os.Stat(path)
	assert.NoError(t, err)
	assert.NoError(t, tags.Update(path, tags.Change{Text: map[string][]string{
		"TITLE": {"Uno"}, "TRACKNUMBER": {"1"}, "TRACKTOTAL": {"2"}, "ALBUM": {"Album"}, "ALBUMARTIST": {"Artist"},
	}}))
	assert.NoError(t, os.Chtimes(path, info.ModTime(), info.ModTime()))
	s = plan()
	assert.Equal(t, 2, reads, "the ctime changed")
	assert.Equal(t, 1, len(s.Plans))
	assert.Equal(t, 1, len(s.Plans[0].Edits))
	apply(s)

	plan()
	assert.Equal(t, 2, reads)
	assert.NoError(t, os.Remove(filepath.Join(w.root, "Artist", "Album", "02. Two.mp3")))
	s = plan()
	assert.Equal(t, 3, reads, "the mirror changed")
	assert.Equal(t, 1, len(s.Plans[0].Encode))
	apply(s)

	plan()
	assert.Equal(t, 3, reads)
	w.settings.ArtMax = 400
	s = plan()
	assert.Equal(t, 4, reads, "the settings changed")
	assert.Equal(t, 2, len(s.Plans[0].Edits))
}

// TestSyncCopiesLossy copies a lossy track rather than encoding it: the
// same audio frames, the mirror's tags, and a retag when the source's
// tags change.
func TestSyncCopiesLossy(t *testing.T) {
	w := newWorld(t)
	src := filepath.Join(w.library, "Artist", "Album", "03. Bonus.mp3")
	fixture.FLAC{Tags: fixture.Tags("TITLE", "Bonus", "TRACKNUMBER", "3", "ALBUM", "Album", "ALBUMARTIST", "Artist"), Tone: 900}.WriteMP3(t, src)
	id, err := mp3.FrameHash(src)
	assert.NoError(t, err)

	res := w.sync(t)
	assert.Equal(t, mirror.Result{Encoded: 2, Copied: 1}, res)
	dst := filepath.Join(w.root, "Artist", "Album", "03. Bonus.mp3")
	got, err := mp3.FrameHash(dst)
	assert.NoError(t, err)
	assert.Equal(t, id, got, "the audio is copied as it is")
	f := readMP3(t, dst)
	assert.Equal(t, []string{"Bonus"}, f.Tags["TITLE"])
	assert.Equal(t, []string{mirror.Copied}, f.Tags[mirror.EncoderTag])
	assert.Equal(t, []string{id}, f.Tags[mirror.SourceTag])
	assert.Equal(t, 1, len(f.Images), "the album's cover, as the other tracks get")

	assert.NoError(t, tags.Update(src, tags.Change{Text: map[string][]string{
		"TITLE": {"Bonus Track"}, "TRACKNUMBER": {"3"}, "ALBUM": {"Album"}, "ALBUMARTIST": {"Artist"},
	}}))
	res = w.sync(t)
	assert.Equal(t, mirror.Result{Written: 1}, res)
	assert.Equal(t, []string{"Bonus Track"}, readMP3(t, dst).Tags["TITLE"])
}

// TestSyncPregap mirrors a pregap track, number 0, which an MP3 holds no
// track number for.
func TestSyncPregap(t *testing.T) {
	w := newWorld(t)
	fixture.FLAC{
		Tags: fixture.Tags("TITLE", "Intro", "TRACKNUMBER", "0", "TRACKTOTAL", "2", "ALBUM", "Album", "ALBUMARTIST", "Artist"),
		Tone: 1200,
	}.Write(t, filepath.Join(w.library, "Artist", "Album", "00. Intro.flac"))
	res := w.sync(t)
	assert.Equal(t, 3, res.Encoded)
	f := readMP3(t, filepath.Join(w.root, "Artist", "Album", "00. Intro.mp3"))
	assert.Equal(t, []string{"Intro"}, f.Tags["TITLE"])
	assert.Zero(t, f.Tags["TRACKNUMBER"])
}
