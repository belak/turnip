package rsgain

import (
	"context"
	"path/filepath"
	"strings"
	"testing"

	"github.com/alecthomas/assert/v2"

	"github.com/belak/turnip/internal/fixture"
	"github.com/belak/turnip/internal/fsafe"
)

// TestMeasure is the rsgain trial: custom mode with --tagmode=s measures an
// explicit album file list, prints machine-readable rows in argument order,
// and leaves the files byte-for-byte unchanged.
func TestMeasure(t *testing.T) {
	dir := t.TempDir()
	files := []string{
		filepath.Join(dir, "CD2", "01. b.flac"),
		filepath.Join(dir, "CD1", "01. b.flac"),
	}
	fixture.FLAC{Tone: 880}.Write(t, files[0])
	fixture.FLAC{Tone: 440, Tags: fixture.Tags("REPLAYGAIN_TRACK_GAIN", "+1.00 dB")}.Write(t, files[1])

	var before []string
	for _, f := range files {
		h, _, err := fsafe.Hash(f)
		assert.NoError(t, err)
		before = append(before, h)
	}

	res, err := Helper{}.Measure(context.Background(), files, Album)
	assert.NoError(t, err)
	assert.Equal(t, 2, len(res))
	for _, r := range res {
		assert.True(t, r.TrackGain < 0 && r.TrackGain > -20, "%v", r)
		assert.True(t, r.TrackPeak > 0.2 && r.TrackPeak < 0.3, "%v", r)
		assert.Equal(t, res[0].AlbumGain, r.AlbumGain)
	}
	assert.NotEqual(t, res[0].TrackGain, res[1].TrackGain)

	for i, f := range files {
		h, _, err := fsafe.Hash(f)
		assert.NoError(t, err)
		assert.Equal(t, before[i], h, "rsgain modified %s", f)
	}
}

func TestParse(t *testing.T) {
	const header = "Filename\tLoudness (LUFS)\tGain (dB)\tPeak\t Peak (dB)\tPeak Type\tClipping Adjustment?\n"
	tests := []struct {
		name    string
		out     string
		files   []string
		want    []Result
		wantErr string
	}{
		{
			name:  "album",
			out:   header + "a.flac\t-12.93\t-5.07\t0.244110\t-12.25\tSample\tN\nb.flac\t-∞\t0.00\t0.000000\t-∞\tSample\tN\nAlbum\t-12.70\t-5.30\t0.244110\t-12.25\tSample\tN\n",
			files: []string{"/x/a.flac", "/y/b.flac"},
			want: []Result{
				{TrackGain: -5.07, TrackPeak: 0.24411, AlbumGain: -5.3, AlbumPeak: 0.24411},
				{TrackGain: 0, TrackPeak: 0, AlbumGain: -5.3, AlbumPeak: 0.24411},
			},
		},
		{name: "silent album", out: header + "a.flac\t-∞\t0.00\t0.0\t-∞\tSample\tN\nAlbum\t-∞\tinf\t0.0\t-∞\tSample\tN\n", files: []string{"a.flac"}, wantErr: "probably a bad rip"},
		{name: "bad album gain", out: header + "a.flac\t-1\t-1\t0.5\t-1\tSample\tN\nAlbum\t-1\tnan\t0.5\t-1\tSample\tN\n", files: []string{"a.flac"}, wantErr: "not a finite number"},
		{name: "wrong order", out: header + "b.flac\t-1\t-1\t0.1\t-1\tSample\tN\nAlbum\t-1\t-1\t0.1\t-1\tSample\tN\n", files: []string{"a.flac"}, wantErr: "want \"a.flac\""},
		{name: "missing row", out: header + "Album\t-1\t-1\t0.1\t-1\tSample\tN\n", files: []string{"a.flac"}, wantErr: "1 rows for 1 files"},
		{name: "bad header", out: "File\tGain\n", files: []string{"a.flac"}, wantErr: "unexpected rsgain header"},
		{name: "empty", out: "", files: []string{"a.flac"}, wantErr: "printed nothing"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := Parse(strings.NewReader(tt.out), tt.files, Album)
			if tt.wantErr != "" {
				assert.Error(t, err)
				assert.Contains(t, err.Error(), tt.wantErr)
				return
			}
			assert.NoError(t, err)
			assert.Equal(t, tt.want, got)
		})
	}
}

func TestFormat(t *testing.T) {
	assert.Equal(t, "-5.07 dB", FormatGain(-5.071))
	assert.Equal(t, "0.00 dB", FormatGain(-0.001))
	assert.Equal(t, "3.50 dB", FormatGain(3.5))
	assert.Equal(t, "0.244110", FormatPeak(0.24411))
}

func TestMeasureSilentAlbum(t *testing.T) {
	dir := t.TempDir()
	files := []string{filepath.Join(dir, "01.flac"), filepath.Join(dir, "02.flac")}
	for _, f := range files {
		fixture.FLAC{Silent: true}.Write(t, f)
	}
	_, err := Helper{}.Measure(context.Background(), files, Album)
	assert.IsError(t, err, ErrSilentAlbum)

	// One silent track in an otherwise audible album is fine.
	fixture.FLAC{}.Write(t, files[1])
	res, err := Helper{}.Measure(context.Background(), files, Album)
	assert.NoError(t, err)
	assert.Equal(t, 0.0, res[0].TrackPeak)
	assert.True(t, res[1].TrackPeak > 0)
}

func TestMeasureTrackMode(t *testing.T) {
	dir := t.TempDir()
	files := []string{filepath.Join(dir, "a.flac"), filepath.Join(dir, "b.flac")}
	fixture.FLAC{Tone: 880}.Write(t, files[0])
	fixture.FLAC{Tone: 440}.Write(t, files[1])

	res, err := Helper{Path: "rsgain"}.Measure(context.Background(), files, Track)
	assert.NoError(t, err)
	assert.Equal(t, 2, len(res))
	for _, r := range res {
		assert.True(t, r.TrackGain < 0, "%v", r)
		assert.Equal(t, 0.0, r.AlbumGain)
		assert.Equal(t, 0.0, r.AlbumPeak)
	}
	assert.Equal(t, []string{"custom", "--tagmode=s", "--loudness=-18", "--output", "--quiet", "--", "x"}, Args([]string{"x"}, Track))
	assert.NotEqual(t, Settings(Album), Settings(Track))

	_, err = Helper{Path: filepath.Join(dir, "missing")}.Measure(context.Background(), files, Track)
	assert.Error(t, err)
}
