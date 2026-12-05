package lame_test

import (
	"context"
	"fmt"
	"io"
	"path/filepath"
	"testing"

	"github.com/alecthomas/assert/v2"

	"github.com/belak/turnip/internal/fixture"
	"github.com/belak/turnip/internal/flac"
	"github.com/belak/turnip/internal/lame"
	"github.com/belak/turnip/internal/tags"
)

func TestSupported(t *testing.T) {
	for _, tc := range []struct {
		f    lame.Format
		want string
	}{
		{lame.Format{SampleRate: 44100, BitDepth: 16, Channels: 2}, ""},
		{lame.Format{SampleRate: 192000, BitDepth: 32, Channels: 1}, ""},
		{lame.Format{SampleRate: 8000, BitDepth: 24, Channels: 2}, ""},
		{lame.Format{SampleRate: 48000, BitDepth: 24, Channels: 6}, "6 channels; the MP3 encoder takes mono or stereo"},
		{lame.Format{SampleRate: 44100, BitDepth: 20, Channels: 2}, "20-bit audio; the MP3 encoder takes 16, 24, or 32 bits"},
		{lame.Format{SampleRate: 352800, BitDepth: 24, Channels: 2}, "352.8 kHz audio; the MP3 encoder takes 8 to 192 kHz"},
	} {
		err := lame.Supported(tc.f)
		if tc.want == "" {
			assert.NoError(t, err, "%+v", tc.f)
		} else {
			assert.EqualError(t, err, tc.want)
		}
	}
}

func TestSettings(t *testing.T) {
	assert.Equal(t, "lame --noreplaygain -V 0", lame.Settings([]string{"-V", "0"}))
	assert.Equal(t, "lame --noreplaygain", lame.Settings(nil))
}

func TestCheckArgs(t *testing.T) {
	assert.NoError(t, lame.CheckArgs([]string{"-V", "0", "-q", "0", "--resample", "44.1", "-S"}))
	assert.EqualError(t, lame.CheckArgs([]string{"-V0", "-ms", "--bitwidth", "16", "-s44.1"}),
		"-ms, --bitwidth, -s44.1: turnip sets the input format, channel mode, and LAME tag itself")
}

// TestEncode encodes each format from flac's raw output and checks the
// MP3 decodes to the source's length, at the rate lame chose.
func TestEncode(t *testing.T) {
	ctx := context.Background()
	for _, tc := range []struct {
		f        fixture.FLAC
		wantRate int
	}{
		{fixture.FLAC{}, 44100},
		{fixture.FLAC{SampleRate: 48000, BitDepth: 24}, 48000},
		{fixture.FLAC{SampleRate: 96000, BitDepth: 24}, 48000},
		{fixture.FLAC{SampleRate: 96000, BitDepth: 32}, 48000},
		{fixture.FLAC{Channels: 1}, 44100},
		{fixture.FLAC{SampleRate: 22050}, 22050},
	} {
		t.Run(fmt.Sprintf("%d-%d-%d", tc.f.SampleRate, tc.f.BitDepth, tc.f.Channels), func(t *testing.T) {
			dir := t.TempDir()
			src, dst := filepath.Join(dir, "a.flac"), filepath.Join(dir, "a.mp3")
			tc.f.Frames = 2 * max(tc.f.SampleRate, 44100)
			tc.f.Write(t, src)
			info, err := flac.ReadStreamInfo(src)
			assert.NoError(t, err)

			pr, pw := io.Pipe()
			go func() { pw.CloseWithError(flac.Helper{}.Decode(ctx, src, pw)) }()
			f := lame.Format{SampleRate: info.SampleRate, BitDepth: info.BitDepth, Channels: info.Channels}
			assert.NoError(t, lame.Helper{}.Encode(ctx, pr, f, []string{"-V", "0"}, dst))
			_ = pr.Close()

			got, err := tags.Read(dst)
			assert.NoError(t, err)
			assert.Equal(t, tc.wantRate, got.Audio.SampleRate)
			assert.Equal(t, info.Channels, got.Audio.Channels)
			n, err := lame.Helper{}.Samples(ctx, dst, got.Audio.Channels)
			assert.NoError(t, err)
			want := info.Samples * int64(tc.wantRate) / int64(info.SampleRate)
			assert.True(t, n >= want-1 && n <= want+1, "decoded %d frames, want %d", n, want)
		})
	}
}

func TestEncodeRefusesFormat(t *testing.T) {
	err := lame.Helper{}.Encode(context.Background(), nil, lame.Format{SampleRate: 48000, BitDepth: 24, Channels: 6}, nil, filepath.Join(t.TempDir(), "a.mp3"))
	assert.EqualError(t, err, "6 channels; the MP3 encoder takes mono or stereo")
}
