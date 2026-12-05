package flac

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/alecthomas/assert/v2"

	"github.com/belak/turnip/internal/fixture"
)

func TestAudioIdentity(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	withMD5 := filepath.Join(dir, "a.flac")
	without := filepath.Join(dir, "b.flac")
	other := filepath.Join(dir, "c.flac")
	hiRes := filepath.Join(dir, "d.flac")
	fixture.FLAC{Tags: fixture.Tags("TITLE", "a")}.Write(t, withMD5)
	fixture.FLAC{Tags: fixture.Tags("TITLE", "b"), ZeroMD5: true}.Write(t, without)
	fixture.FLAC{Tone: 660}.Write(t, other)
	fixture.FLAC{BitDepth: 24, SampleRate: 48000}.Write(t, hiRes)

	stream, err := StreamMD5(withMD5)
	assert.NoError(t, err)
	assert.False(t, IsZero(stream))

	// The decoded digest is the same thing STREAMINFO records.
	decoded, err := Helper{}.DecodedMD5(ctx, withMD5)
	assert.NoError(t, err)
	assert.Equal(t, stream, decoded)
	hiStream, err := StreamMD5(hiRes)
	assert.NoError(t, err)
	hiDecoded, err := Helper{}.DecodedMD5(ctx, hiRes)
	assert.NoError(t, err)
	assert.Equal(t, hiStream, hiDecoded)

	zero, err := StreamMD5(without)
	assert.NoError(t, err)
	assert.True(t, IsZero(zero))
	id, err := Helper{}.AudioIdentity(ctx, without)
	assert.NoError(t, err)
	assert.Equal(t, stream, id, "same audio, different tags")

	otherID, err := Helper{}.AudioIdentity(ctx, other)
	assert.NoError(t, err)
	assert.NotEqual(t, stream, otherID)

	assert.NoError(t, Helper{}.Verify(ctx, withMD5, stream))
	assert.NoError(t, Helper{}.Verify(ctx, without, stream))
	assert.Error(t, Helper{}.Verify(ctx, other, stream))
}

func TestReadStreamInfo(t *testing.T) {
	dir := t.TempDir()
	for _, f := range []fixture.FLAC{
		{},
		{SampleRate: 96000, BitDepth: 24, Frames: 12345},
		{SampleRate: 22050, Channels: 1, Frames: 100},
		{SampleRate: 48000, BitDepth: 32, Channels: 6, Frames: 4800},
	} {
		path := filepath.Join(dir, "a.flac")
		f.Write(t, path)
		info, err := ReadStreamInfo(path)
		assert.NoError(t, err)
		md5, err := StreamMD5(path)
		assert.NoError(t, err)
		want := StreamInfo{SampleRate: 44100, Channels: 2, BitDepth: 16, Samples: 44100 * 4 / 10, MD5: md5}
		if f.SampleRate != 0 {
			want.SampleRate, want.Samples = f.SampleRate, int64(f.Frames)
		}
		if f.BitDepth != 0 {
			want.BitDepth = f.BitDepth
		}
		if f.Channels != 0 {
			want.Channels = f.Channels
		}
		assert.Equal(t, want, info)
	}
}

// TestEncode encodes a file again at another level: the same audio, tags,
// and pictures, and fewer audio bytes.
func TestEncode(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	src, dst := filepath.Join(dir, "a.flac"), filepath.Join(dir, "b.flac")
	fixture.FLAC{Tags: fixture.Tags("TITLE", "a"), CoverWidth: 64, Frames: 441000}.Write(t, src)
	assert.NoError(t, Helper{}.Encode(ctx, src, dst, []string{"-0"}))
	assert.NoError(t, Helper{}.Encode(ctx, dst, src+".8", []string{"-8"}))

	id, err := Helper{}.AudioIdentity(ctx, src)
	assert.NoError(t, err)
	assert.NoError(t, Helper{}.Verify(ctx, dst, id))
	assert.NoError(t, Helper{}.Verify(ctx, src+".8", id))

	size := func(path string) int64 {
		off, err := AudioOffset(path)
		assert.NoError(t, err)
		data, err := os.ReadFile(path)
		assert.NoError(t, err)
		assert.True(t, data[off] == 0xff && data[off+1]&0xfe == 0xf8, "a frame sync code starts the audio")
		info, err := os.Stat(path)
		assert.NoError(t, err)
		return info.Size() - off
	}
	assert.True(t, size(src+".8") < size(dst), "-8 is smaller than -0")

	_, err = AudioOffset(filepath.Join(dir, "missing.flac"))
	assert.Error(t, err)
}

func TestCheckArgs(t *testing.T) {
	assert.NoError(t, CheckArgs([]string{"-8", "-e", "-p", "--padding=4096", "-V"}))
	assert.EqualError(t, CheckArgs([]string{"-8", "-ofoo.flac", "--skip=10", "-d"}),
		"-ofoo.flac, --skip=10, -d: turnip sets what flac encodes, and where to")
}

func TestCorrupt(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "a.flac")
	fixture.FLAC{}.Write(t, path)
	data, err := os.ReadFile(path)
	assert.NoError(t, err)
	// Flip bits in the last audio frame.
	for i := len(data) - 40; i < len(data)-20; i++ {
		data[i] ^= 0xff
	}
	assert.NoError(t, os.WriteFile(path, data, 0o644))
	assert.Error(t, Helper{}.Test(ctx, path))

	notFLAC := filepath.Join(t.TempDir(), "x.flac")
	assert.NoError(t, os.WriteFile(notFLAC, []byte("hello world, not audio"), 0o644))
	_, err = StreamMD5(notFLAC)
	assert.Error(t, err)
}

func TestHelperPath(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	withMD5 := filepath.Join(dir, "a.flac")
	without := filepath.Join(dir, "b.flac")
	fixture.FLAC{}.Write(t, withMD5)
	fixture.FLAC{ZeroMD5: true}.Write(t, without)

	missing := Helper{Path: filepath.Join(dir, "no-such-flac")}
	// STREAMINFO is read directly, so the helper is needed only to decode.
	id, err := missing.AudioIdentity(ctx, withMD5)
	assert.NoError(t, err)
	_, err = missing.AudioIdentity(ctx, without)
	assert.Error(t, err)

	decoded, err := Helper{Path: "flac"}.AudioIdentity(ctx, without)
	assert.NoError(t, err)
	assert.Equal(t, id, decoded)
}
