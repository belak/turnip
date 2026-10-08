package tags

import (
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/alecthomas/assert/v2"

	"github.com/belak/turnip/internal/fixture"
	"github.com/belak/turnip/internal/mp3"
)

// TestMP3Fidelity is the MP3 tag-fidelity trial: every registry tag,
// including multi-valued MusicBrainz IDs, multi-line lyrics, totals, and
// ReplayGain, survives TagLib's ID3v2 writer and reads back exactly, with
// the front cover as the only picture, and rewriting the tags leaves the
// MPEG frames (including the Xing/LAME frame) unchanged.
func TestMP3Fidelity(t *testing.T) {
	dir := t.TempDir()
	src, wav, path := filepath.Join(dir, "a.flac"), filepath.Join(dir, "a.wav"), filepath.Join(dir, "a.mp3")
	fixture.FLAC{}.Write(t, src)
	for _, args := range [][]string{{"flac", "-d", "--silent", "-o", wav, src}, {"lame", "--silent", "-V0", wav, path}} {
		out, err := exec.Command(args[0], args[1:]...).CombinedOutput()
		assert.NoError(t, err, string(out))
	}
	frames, err := mp3.FrameHash(path)
	assert.NoError(t, err)

	want := map[string][]string{
		"ALBUM": {"Kind of Blue"}, "ALBUMARTIST": {"Miles Davis"}, "ALBUMARTISTSORT": {"Davis, Miles"},
		"GENRE": {"Jazz"}, "DATE": {"1959-08-17"}, "ORIGINALDATE": {"1959"}, "COMPILATION": {"1"},
		"DISCTOTAL": {"2"}, "MUSICBRAINZ_ALBUMID": {"album-id"}, "MUSICBRAINZ_ALBUMARTISTID": {"artist-1", "artist-2"},
		"MUSICBRAINZ_RELEASEGROUPID": {"rg-id"}, "TITLE": {"So What (feat. Somebody)"}, "ARTIST": {"Miles Davis"},
		"COMPOSER": {"Miles Davis"}, "COMPOSERSORT": {"Davis, Miles"}, "DISCNUMBER": {"1"}, "TRACKNUMBER": {"1"},
		"TRACKTOTAL": {"5"}, "LYRICS": {"line one\nline two"}, "MUSICBRAINZ_TRACKID": {"rec-id"},
		"MUSICBRAINZ_RELEASETRACKID": {"track-id"}, "MUSICBRAINZ_ARTISTID": {"artist-1", "artist-3"},
		"REPLAYGAIN_TRACK_GAIN": {"-7.00 dB"}, "REPLAYGAIN_TRACK_PEAK": {"0.988000"},
		"REPLAYGAIN_ALBUM_GAIN": {"-6.50 dB"}, "REPLAYGAIN_ALBUM_PEAK": {"0.999000"},
	}
	cover := fixture.JPEG(t, 40, 40)
	assert.NoError(t, WriteOutput(path, want, cover))
	f, err := Read(path)
	assert.NoError(t, err)
	assert.Equal(t, want, f.Tags)
	assert.Equal(t, cover, f.Front)
	assert.Equal(t, 1, len(f.Images))
	got, err := mp3.FrameHash(path)
	assert.NoError(t, err)
	assert.Equal(t, frames, got)

	// A second write replaces everything, including the picture.
	fewer := map[string][]string{"TITLE": {"Other"}, "TRACKNUMBER": {"2"}}
	assert.NoError(t, WriteOutput(path, fewer, nil))
	f, err = Read(path)
	assert.NoError(t, err)
	assert.Equal(t, fewer, f.Tags)
	assert.Equal(t, 0, len(f.Images))
	got, err = mp3.FrameHash(path)
	assert.NoError(t, err)
	assert.Equal(t, frames, got)
}
