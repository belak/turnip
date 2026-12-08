package inspect_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/alecthomas/assert/v2"

	"github.com/belak/turnip/internal/fixture"
	"github.com/belak/turnip/internal/flac"
	"github.com/belak/turnip/internal/inspect"
	"github.com/belak/turnip/internal/meta"
)

func TestRead(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	fixture.FLAC{Tags: fixture.Tags("TITLE", "Two", "TRACKNUMBER", "2", "COMMENT", "rip"), Tone: 550}.Write(t, filepath.Join(dir, "b.flac"))
	fixture.FLAC{Tags: fixture.Tags("TITLE", "One", "TRACKNUMBER", "1/2"), CoverWidth: 32}.Write(t, filepath.Join(dir, "a.flac"))
	fixture.FLAC{Tags: fixture.Tags("TITLE", "Zero"), ZeroMD5: true}.Write(t, filepath.Join(dir, "c.flac"))
	fixture.WriteFile(t, filepath.Join(dir, "turnip.toml"), []byte("mb_release = \"\"\n"))
	fixture.WriteJPEG(t, filepath.Join(dir, "scans", "back.jpg"), 8, 8)

	a, err := inspect.Read(ctx, dir, inspect.Options{})
	assert.NoError(t, err)
	assert.Equal(t, dir, a.Dir)
	assert.Equal(t, []string{"scans/back.jpg", "turnip.toml"}, a.Other)

	var names []string
	for _, f := range a.Files {
		names = append(names, f.Name)
	}
	assert.Equal(t, []string{"a.flac", "b.flac", "c.flac"}, names)

	one := a.Files[0]
	assert.Equal(t, meta.Values{"title": {"One"}, "number": {"1"}}, one.Values)
	assert.Equal(t, []string{"1/2"}, one.Tags["TRACKNUMBER"])
	assert.True(t, one.Audio.Length > 0)
	assert.Equal(t, 1, len(one.Images))
	assert.Equal(t, 32, one.Images[0].Width)
	assert.NotZero(t, len(one.Front))
	assert.Equal(t, []string{"rip"}, a.Files[1].Tags["COMMENT"])

	stream, err := flac.StreamMD5(a.Path(one))
	assert.NoError(t, err)
	assert.Equal(t, stream, one.AudioID)
	assert.NotEqual(t, one.AudioID, a.Files[1].AudioID, "different tones")
	// c.flac has no STREAMINFO MD5 and the same audio as a.flac.
	assert.Equal(t, one.AudioID, a.Files[2].AudioID)
}

// TestReadMP3 reads an MP3 beside a FLAC as one of the album's tracks,
// with the MD5 of its audio frames as its identity, which a retag keeps.
func TestReadMP3(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	fixture.FLAC{Tags: fixture.Tags("TITLE", "One", "TRACKNUMBER", "1")}.Write(t, filepath.Join(dir, "01.flac"))
	fixture.FLAC{Tags: fixture.Tags("TITLE", "Bonus", "TRACKNUMBER", "2"), CoverWidth: 16, Tone: 700}.WriteMP3(t, filepath.Join(dir, "02.mp3"))
	a, err := inspect.Read(ctx, dir, inspect.Options{})
	assert.NoError(t, err)
	assert.Equal(t, []string{"01.flac", "02.mp3"}, a.Names())
	f := a.Files[1]
	assert.Equal(t, "Bonus", f.Values.Get("title"))
	assert.Equal(t, 2, f.Values.Int("number"))
	assert.Equal(t, 1, len(f.Images))
	assert.True(t, inspect.IsLossy(f.Name))
	assert.Equal(t, "MP3", inspect.Format(f.Name))
	assert.Equal(t, "", inspect.Format("01.flac"))
	assert.Equal(t, 32, len(f.AudioID))
	assert.NoError(t, inspect.Options{}.Verify(ctx, a.Path(f), f.AudioID))
	assert.Error(t, inspect.Options{}.Verify(ctx, a.Path(f), a.Files[0].AudioID))
}

func TestReadAudioBelow(t *testing.T) {
	dir := t.TempDir()
	fixture.FLAC{}.Write(t, filepath.Join(dir, "CD2", "01.flac"))
	fixture.FLAC{Tone: 700}.Write(t, filepath.Join(dir, "CD1", "01.flac"))
	fixture.WriteFile(t, filepath.Join(dir, "CD1", "rip.log"), []byte("log"))

	_, err := inspect.Read(context.Background(), dir, inspect.Options{})
	var sub *inspect.SubdirAudioError
	assert.True(t, errors.As(err, &sub), "%v", err)
	assert.Equal(t, []string{"CD1/01.flac", "CD2/01.flac"}, sub.Files)
	assert.Equal(t, dir+": audio files below the album directory:\n"+
		"  CD1/ (1 file)\n  CD2/ (1 file)\n"+
		"move them into the album directory, import with --disc-per-folder\n"+
		"to read each folder as a disc, or tag each folder as its own album", err.Error())

	a, err := inspect.Read(context.Background(), dir, inspect.Options{AnyDiscFolder: true})
	assert.NoError(t, err)
	assert.Equal(t, []string{"CD1/01.flac", "CD2/01.flac"}, a.Names())
	assert.Equal(t, []string{"CD1/rip.log"}, a.Other)
	assert.Equal(t, map[string]int{"CD1": 1, "CD2": 2}, a.Discs, "numbered in name order")
	assert.Equal(t, 2, a.Disc("CD2/01.flac"))
	assert.Equal(t, 0, a.Disc("01.flac"))

	fixture.FLAC{Tone: 900}.Write(t, filepath.Join(dir, "CD1", "Extra", "01.flac"))
	_, err = inspect.Read(context.Background(), dir, inspect.Options{AnyDiscFolder: true})
	assert.True(t, errors.As(err, &sub), "%v", err)
	assert.Equal(t, []string{"CD1/Extra/01.flac"}, sub.Files, "only one level down")
}

func TestReadSymlink(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(t.TempDir(), "real.flac")
	fixture.FLAC{}.Write(t, target)
	assert.NoError(t, os.Symlink(target, filepath.Join(dir, "01.flac")))

	_, err := inspect.Read(context.Background(), dir, inspect.Options{})
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "symlink")
}

func TestReadUnreadable(t *testing.T) {
	dir := t.TempDir()
	fixture.WriteFile(t, filepath.Join(dir, "01.flac"), []byte("not audio"))
	_, err := inspect.Read(context.Background(), dir, inspect.Options{})
	assert.Error(t, err)
}

func TestDir(t *testing.T) {
	dir, err := filepath.EvalSymlinks(t.TempDir())
	assert.NoError(t, err)
	file := filepath.Join(dir, "01.flac")
	fixture.FLAC{}.Write(t, file)

	got, err := inspect.Dir(file)
	assert.NoError(t, err)
	assert.Equal(t, dir, got)
	got, err = inspect.Dir(dir + "/.")
	assert.NoError(t, err)
	assert.Equal(t, dir, got)
	_, err = inspect.Dir(filepath.Join(dir, "missing"))
	assert.EqualError(t, err, filepath.Join(dir, "missing")+": no such file or directory")
}
