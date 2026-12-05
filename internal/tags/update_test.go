package tags_test

import (
	"path/filepath"
	"testing"

	"github.com/alecthomas/assert/v2"

	"github.com/belak/turnip/internal/fixture"
	"github.com/belak/turnip/internal/tags"
)

func gainTags() map[string][]string {
	return map[string][]string{
		"REPLAYGAIN_TRACK_GAIN": {"-6.50 dB"}, "REPLAYGAIN_TRACK_PEAK": {"0.900000"},
	}
}

func writeFile(t *testing.T) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "a.flac")
	fixture.FLAC{
		Tags:       fixture.Tags("TITLE", "Old", "COMMENT", "rip", "REPLAYGAIN_TRACK_GAIN", "-6.50 dB", "REPLAYGAIN_TRACK_PEAK", "0.900000"),
		CoverWidth: 16,
		Pictures:   []fixture.Picture{{Type: 4, MIME: "image/png", Data: fixture.PNG(t, 4, 4)}},
	}.Write(t, path)
	return path
}

func TestUpdateText(t *testing.T) {
	path := writeFile(t)
	assert.NoError(t, tags.Update(path, tags.Change{Text: map[string][]string{"TITLE": {"New"}, "ARTIST": {"A", "B"}}}))
	f, err := tags.Read(path)
	assert.NoError(t, err)
	want := gainTags()
	want["TITLE"] = []string{"New"}
	want["ARTIST"] = []string{"A", "B"}
	assert.Equal(t, want, f.Tags)
	assert.Equal(t, 2, len(f.Images), "pictures are kept")
}

func TestUpdateGain(t *testing.T) {
	path := writeFile(t)
	assert.NoError(t, tags.Update(path, tags.Change{Gain: map[string][]string{"REPLAYGAIN_TRACK_GAIN": {"-1.00 dB"}}}))
	f, err := tags.Read(path)
	assert.NoError(t, err)
	assert.Equal(t, map[string][]string{"TITLE": {"Old"}, "COMMENT": {"rip"}, "REPLAYGAIN_TRACK_GAIN": {"-1.00 dB"}}, f.Tags)

	assert.NoError(t, tags.Update(path, tags.Change{Gain: map[string][]string{}}))
	f, err = tags.Read(path)
	assert.NoError(t, err)
	assert.Equal(t, map[string][]string{"TITLE": {"Old"}, "COMMENT": {"rip"}}, f.Tags)
}

func TestUpdatePictures(t *testing.T) {
	path := writeFile(t)
	front := fixture.JPEG(t, 8, 8)
	assert.NoError(t, tags.Update(path, tags.Change{Pictures: true, Front: &tags.Picture{MIME: "image/jpeg", Data: front}}))
	f, err := tags.Read(path)
	assert.NoError(t, err)
	assert.Equal(t, 1, len(f.Images))
	assert.Equal(t, tags.FrontCoverType, f.Images[0].Type)
	assert.Equal(t, front, f.Front)
	assert.Equal(t, []string{"Old"}, f.Tags["TITLE"], "tags are kept")

	assert.NoError(t, tags.Update(path, tags.Change{Pictures: true}))
	f, err = tags.Read(path)
	assert.NoError(t, err)
	assert.Equal(t, 0, len(f.Images))
}

func TestMerge(t *testing.T) {
	text := tags.Change{Text: map[string][]string{"TITLE": {"x"}}}
	gain := tags.Change{Gain: gainTags()}
	pics := tags.Change{Pictures: true}
	m, err := tags.Merge(text, gain)
	assert.NoError(t, err)
	m, err = tags.Merge(m, pics)
	assert.NoError(t, err)
	assert.Equal(t, tags.Change{Text: text.Text, Gain: gain.Gain, Pictures: true}, m)

	_, err = tags.Merge(text, text)
	assert.Error(t, err)
	_, err = tags.Merge(pics, pics)
	assert.Error(t, err)
	assert.True(t, tags.Change{}.Empty())
}

func TestApply(t *testing.T) {
	cur := map[string][]string{"TITLE": {"a"}, "REPLAYGAIN_ALBUM_GAIN": {"1"}}
	got := tags.Change{Text: map[string][]string{"ALBUM": {"b"}, "REPLAYGAIN_X": {"ignored"}}}.Apply(cur)
	assert.Equal(t, map[string][]string{"ALBUM": {"b"}, "REPLAYGAIN_ALBUM_GAIN": {"1"}}, got)
}

// TestStorable matches what an MP3 holds once written: no track number
// of 0, as TagLib writes none.
func TestStorable(t *testing.T) {
	path := filepath.Join(t.TempDir(), "00. Intro.mp3")
	fixture.FLAC{}.WriteMP3(t, path)
	for _, want := range []map[string][]string{
		{"TITLE": {"Intro"}, "TRACKNUMBER": {"0/12"}, "DISCNUMBER": {"1/2"}},
		{"TITLE": {"Intro"}, "TRACKNUMBER": {"00"}, "DISCNUMBER": {"0"}},
		{"TITLE": {"One"}, "TRACKNUMBER": {"1/12"}},
	} {
		assert.NoError(t, tags.Update(path, tags.Change{Text: want}))
		f, err := tags.Read(path)
		assert.NoError(t, err)
		assert.Equal(t, tags.Storable(path, want), f.Tags, "%v", want)
	}
	flac := map[string][]string{"TRACKNUMBER": {"0"}}
	assert.Equal(t, flac, tags.Storable("00. Intro.flac", flac), "a FLAC holds it")
}
