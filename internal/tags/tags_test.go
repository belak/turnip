package tags

import (
	"path/filepath"
	"testing"

	"github.com/alecthomas/assert/v2"

	"github.com/belak/turnip/internal/fixture"
	"github.com/belak/turnip/internal/meta"
)

func TestReadMapsRegistry(t *testing.T) {
	path := filepath.Join(t.TempDir(), "01. So What.flac")
	fixture.FLAC{
		Tags: fixture.Tags(
			"ALBUM", "Kind of Blue",
			"ALBUMARTIST", "Miles Davis",
			"ALBUMARTISTSORT", "Davis, Miles",
			"GENRE", "Jazz",
			"DATE", "1959-08-17",
			"ORIGINALDATE", "1959",
			"COMPILATION", "0",
			"DISCTOTAL", "1",
			"MUSICBRAINZ_ALBUMID", "album-id",
			"MUSICBRAINZ_ALBUMARTISTID", "artist-1",
			"MUSICBRAINZ_ALBUMARTISTID", "artist-2",
			"MUSICBRAINZ_RELEASEGROUPID", "rg-id",
			"TITLE", "So What",
			"ARTIST", "Miles Davis",
			"COMPOSER", "Miles Davis",
			"COMPOSERSORT", "Davis, Miles",
			"DISCNUMBER", "1",
			"TRACKNUMBER", "1",
			"TRACKTOTAL", "5",
			"LYRICS", "line one\nline two",
			"MUSICBRAINZ_TRACKID", "rec-id",
			"MUSICBRAINZ_RELEASETRACKID", "track-id",
			"MUSICBRAINZ_ARTISTID", "artist-1",
			"REPLAYGAIN_TRACK_GAIN", "-7.00 dB",
			"REPLAYGAIN_TRACK_PEAK", "0.988",
			"REPLAYGAIN_ALBUM_GAIN", "-6.50 dB",
			"REPLAYGAIN_ALBUM_PEAK", "0.999",
			"encoder", "junk",
			"COMMENT", "ripped with something",
		),
		CoverWidth: 32,
	}.Write(t, path)

	f, err := Read(path)
	assert.NoError(t, err)

	assert.Equal(t, "flac", f.Audio.Format)
	assert.Equal(t, 44100, f.Audio.SampleRate)
	assert.Equal(t, 16, f.Audio.BitDepth)
	assert.Equal(t, 2, f.Audio.Channels)
	assert.Equal(t, []Image{{Type: "Front Cover", MIME: "image/jpeg", Width: 32, Height: 32}}, f.Images)

	// Keys come back upper-cased; tags outside the registry are kept in
	// the snapshot and listed as unmanaged.
	assert.Equal(t, []string{"COMMENT", "ENCODER"}, f.Unmanaged())

	field, _ := meta.Lookup("mb_albumartistid")
	assert.Equal(t, []string{"artist-1", "artist-2"}, f.Values(field))

	a := meta.FromTags([]meta.TrackTags{f.Snapshot()})
	tr := a.Tracks[0]
	tests := []struct {
		field string
		want  string
	}{
		{"album", "Kind of Blue"},
		{"albumartist", "Miles Davis"},
		{"albumartist_sort", "Davis, Miles"},
		{"genre", "Jazz"},
		{"date", "1959-08-17"},
		{"year", "1959"},
		{"original_date", "1959"},
		{"compilation", "false"},
		{"discs", "1"},
		{"mb_albumid", "album-id"},
		{"mb_albumartistid", "artist-1; artist-2"},
		{"mb_releasegroupid", "rg-id"},
		{"title", "So What"},
		{"artist", "Miles Davis"},
		{"composer", "Miles Davis"},
		{"composer_sort", "Davis, Miles"},
		{"disc", "1"},
		{"number", "1"},
		{"disc_tracks", "1"},
		{"lyrics", "line one\nline two"},
		{"mb_trackid", "rec-id"},
		{"mb_releasetrackid", "track-id"},
		{"mb_artistid", "artist-1"},
	}
	for _, tt := range tests {
		t.Run(tt.field, func(t *testing.T) {
			field, ok := meta.Lookup(tt.field)
			assert.True(t, ok)
			got := a.Value(tt.field)
			if field.Scope == meta.TrackScope {
				got = tr.Value(tt.field)
			}
			assert.Equal(t, tt.want, got)
		})
	}
}

func TestReadUnicodeAndHighResolution(t *testing.T) {
	path := filepath.Join(t.TempDir(), "track.flac")
	fixture.FLAC{
		Tags:       fixture.Tags("TITLE", "Re\u0301sume\u0301 \u2019 \U0001F3B7"),
		SampleRate: 48000,
		BitDepth:   24,
	}.Write(t, path)

	f, err := Read(path)
	assert.NoError(t, err)
	assert.Equal(t, []string{"Re\u0301sume\u0301 \u2019 \U0001F3B7"}, f.Tags["TITLE"])
	assert.Equal(t, 48000, f.Audio.SampleRate)
	assert.Equal(t, 24, f.Audio.BitDepth)
	assert.Equal(t, 0, len(f.Images))
}

func TestReadNotAudio(t *testing.T) {
	path := filepath.Join(t.TempDir(), "notes.flac")
	fixture.WriteJPEG(t, path, 2, 2)
	_, err := Read(path)
	assert.Error(t, err)
}

func TestWrite(t *testing.T) {
	path := filepath.Join(t.TempDir(), "track.flac")
	back := fixture.JPEG(t, 20, 20)
	fixture.FLAC{
		Tags:     fixture.Tags("TITLE", "Old", "ALBUM ARTIST", "dup", "COMMENT", "x"),
		Pictures: []fixture.Picture{{Type: 4, MIME: "image/jpeg", Data: back}},
	}.Write(t, path)

	f, err := Read(path)
	assert.NoError(t, err)
	assert.Equal(t, -1, f.FrontIndex)

	front := fixture.JPEG(t, 30, 30)
	want := map[string][]string{"TITLE": {"New"}, "MUSICBRAINZ_ARTISTID": {"a", "b"}}
	assert.NoError(t, Write(path, want, front, f.FrontIndex))

	f, err = Read(path)
	assert.NoError(t, err)
	assert.Equal(t, want, f.Tags)
	assert.Equal(t, front, f.Front)
	assert.Equal(t, 2, len(f.Images))
	assert.Equal(t, "Back Cover", f.Images[0].Type)

	// Replace in place, then remove; the back cover stays.
	other := fixture.JPEG(t, 40, 40)
	assert.NoError(t, Write(path, want, other, f.FrontIndex))
	f, err = Read(path)
	assert.NoError(t, err)
	assert.Equal(t, other, f.Front)
	assert.Equal(t, 2, len(f.Images))

	assert.NoError(t, Write(path, want, nil, f.FrontIndex))
	f, err = Read(path)
	assert.NoError(t, err)
	assert.Equal(t, -1, f.FrontIndex)
	assert.Equal(t, []Image{{Type: "Back Cover", MIME: "image/jpeg", Width: 20, Height: 20}}, f.Images)
}
