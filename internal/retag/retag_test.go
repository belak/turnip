package retag_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/alecthomas/assert/v2"

	"github.com/belak/turnip/internal/fixture"
	"github.com/belak/turnip/internal/inspect"
	"github.com/belak/turnip/internal/mp3"
	"github.com/belak/turnip/internal/retag"
	"github.com/belak/turnip/internal/tags"
)

func album(t *testing.T) *inspect.Album {
	t.Helper()
	dir := t.TempDir()
	fixture.FLAC{Tags: fixture.Tags("TITLE", "One", "REPLAYGAIN_TRACK_GAIN", "-1.00 dB"), CoverWidth: 8}.Write(t, filepath.Join(dir, "01.flac"))
	fixture.FLAC{Tags: fixture.Tags("TITLE", "Two"), Tone: 600}.Write(t, filepath.Join(dir, "02.flac"))
	a, err := inspect.Read(context.Background(), dir, inspect.Options{})
	assert.NoError(t, err)
	return a
}

func TestApply(t *testing.T) {
	a := album(t)
	// A crash left a staging directory behind.
	assert.NoError(t, os.MkdirAll(filepath.Join(a.Dir, inspect.TempPrefix+"old", "x"), 0o755))

	text := []retag.Edit{retag.For(a.Files[0], tags.Change{Text: map[string][]string{"TITLE": {"Uno"}}})}
	pics := []retag.Edit{retag.For(a.Files[0], tags.Change{Pictures: true}), retag.For(a.Files[1], tags.Change{})}
	edits, err := retag.Merge(text, pics)
	assert.NoError(t, err)
	assert.Equal(t, 2, len(edits))

	w := &retag.Writer{}
	n, err := w.Apply(context.Background(), a.Dir, edits)
	assert.NoError(t, err)
	assert.Equal(t, 1, n, "an empty change writes nothing")

	f, err := tags.Read(filepath.Join(a.Dir, "01.flac"))
	assert.NoError(t, err)
	assert.Equal(t, map[string][]string{"TITLE": {"Uno"}, "REPLAYGAIN_TRACK_GAIN": {"-1.00 dB"}}, f.Tags)
	assert.Equal(t, 0, len(f.Images))

	entries, err := os.ReadDir(a.Dir)
	assert.NoError(t, err)
	var names []string
	for _, e := range entries {
		names = append(names, e.Name())
	}
	assert.Equal(t, []string{"01.flac", "02.flac"}, names, "staging is cleaned up")
}

func TestApplyRefusesChangedFile(t *testing.T) {
	a := album(t)
	later := time.Now().Add(time.Hour)
	assert.NoError(t, os.Chtimes(a.Path(a.Files[1]), later, later))

	w := &retag.Writer{}
	_, err := w.Apply(context.Background(), a.Dir, []retag.Edit{
		retag.For(a.Files[1], tags.Change{Text: map[string][]string{"TITLE": {"Dos"}}}),
	})
	assert.True(t, errors.Is(err, retag.ErrChanged), "%v", err)
	f, err := tags.Read(a.Path(a.Files[1]))
	assert.NoError(t, err)
	assert.Equal(t, []string{"Two"}, f.Tags["TITLE"])
}

func TestApplyRefusesOtherAudio(t *testing.T) {
	a := album(t)
	e := retag.For(a.Files[0], tags.Change{Text: map[string][]string{"TITLE": {"x"}}})
	e.AudioID = a.Files[1].AudioID
	w := &retag.Writer{}
	_, err := w.Apply(context.Background(), a.Dir, []retag.Edit{e})
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "verification")
}

func TestMergeConflict(t *testing.T) {
	a := album(t)
	one := []retag.Edit{retag.For(a.Files[0], tags.Change{Text: map[string][]string{}})}
	_, err := retag.Merge(one, one)
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "01.flac")
}

func TestApplyInterrupted(t *testing.T) {
	a := album(t)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	w := &retag.Writer{}
	_, err := w.Apply(ctx, a.Dir, []retag.Edit{retag.For(a.Files[0], tags.Change{Pictures: true})})
	assert.True(t, errors.Is(err, retag.ErrInterrupted))
}

// TestApplyInPlace writes into the files themselves, as for import's
// staged copy: no staging directory, the same file afterwards, and the
// same verification.
func TestApplyInPlace(t *testing.T) {
	a := album(t)
	path := filepath.Join(a.Dir, "01.flac")
	before, err := os.Stat(path)
	assert.NoError(t, err)

	w := &retag.Writer{InPlace: true}
	edit := retag.For(a.Files[0], tags.Change{Text: map[string][]string{"TITLE": {"Uno"}}})
	_, err = w.Apply(context.Background(), a.Dir, []retag.Edit{edit})
	assert.NoError(t, err)
	f, err := tags.Read(path)
	assert.NoError(t, err)
	assert.Equal(t, []string{"Uno"}, f.Tags["TITLE"])
	after, err := os.Stat(path)
	assert.NoError(t, err)
	assert.True(t, os.SameFile(before, after), "written where it is, not replaced")
	entries, err := os.ReadDir(a.Dir)
	assert.NoError(t, err)
	assert.Equal(t, 2, len(entries), "no staging directory")

	other := retag.For(a.Files[1], tags.Change{Text: map[string][]string{"TITLE": {"Dos"}}})
	other.AudioID = "0123456789abcdef0123456789abcdef"
	_, err = w.Apply(context.Background(), a.Dir, []retag.Edit{other})
	assert.Error(t, err, "still verified")
}

// TestApplyMP3 writes an MP3, verified by its audio frames.
func TestApplyMP3(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "01.mp3")
	fixture.FLAC{}.WriteMP3(t, path)
	id, err := mp3.FrameHash(path)
	assert.NoError(t, err)
	info, err := os.Stat(path)
	assert.NoError(t, err)
	edit := retag.Edit{
		Name: "01.mp3", AudioID: id, Size: info.Size(), ModTime: info.ModTime().UnixNano(),
		Change: tags.Change{
			Text:     map[string][]string{"TITLE": {"Uno"}},
			Pictures: true, Front: &tags.Picture{MIME: "image/jpeg", Data: fixture.JPEG(t, 8, 8)},
		},
	}
	w := &retag.Writer{}
	_, err = w.Apply(context.Background(), dir, []retag.Edit{edit})
	assert.NoError(t, err)
	f, err := tags.Read(path)
	assert.NoError(t, err)
	assert.Equal(t, []string{"Uno"}, f.Tags["TITLE"])
	assert.Equal(t, 1, len(f.Images))
	got, err := mp3.FrameHash(path)
	assert.NoError(t, err)
	assert.Equal(t, id, got)

	info, err = os.Stat(path)
	assert.NoError(t, err)
	edit.Size, edit.ModTime, edit.AudioID = info.Size(), info.ModTime().UnixNano(), "other"
	_, err = w.Apply(context.Background(), dir, []retag.Edit{edit})
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "verification")
}
