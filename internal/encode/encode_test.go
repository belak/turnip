package encode

import (
	"bytes"
	"context"
	"encoding/binary"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/alecthomas/assert/v2"

	"github.com/belak/turnip/internal/fixture"
	"github.com/belak/turnip/internal/flac"
)

func versions(string) string { return "test" }

func TestGate(t *testing.T) {
	tests := []struct {
		f  Format
		ok bool
	}{
		{Format{44100, 16, 2}, true},
		{Format{48000, 24, 2}, true},
		{Format{44100, 24, 2}, true},
		{Format{96000, 24, 2}, false},
		{Format{44100, 16, 1}, false},
		{Format{48000, 16, 6}, false},
		{Format{44100, 32, 2}, false},
		{Format{44100, 8, 2}, false},
		{Format{22050, 16, 2}, false},
	}
	for _, tt := range tests {
		err := Gate(tt.f)
		assert.Equal(t, tt.ok, err == nil, "%v: %v", tt.f, err)
	}
}

func TestKey(t *testing.T) {
	p := Pipeline{EncoderArgs: []string{"-V0"}, Versions: versions}
	k := p.Key("md5")
	stored, err := ParseKey(k.String())
	assert.NoError(t, err)
	assert.True(t, k.Matches(stored))

	// Arguments, versions, and the source all count.
	assert.False(t, Pipeline{EncoderArgs: []string{"-V2"}, Versions: versions}.Key("md5").Matches(stored))
	assert.False(t, p.Key("other").Matches(stored))
	newer := Pipeline{EncoderArgs: []string{"-V0"}, Versions: func(string) string { return "newer" }}
	assert.False(t, newer.Key("md5").Matches(stored))
	// A missing helper's version is not compared.
	missing := Pipeline{EncoderArgs: []string{"-V0"}, Versions: func(string) string { return "" }}
	assert.True(t, missing.Key("md5").Matches(stored))
}

func TestReadWAV(t *testing.T) {
	var buf bytes.Buffer
	data := []byte{1, 0, 2, 0, 3, 0, 4, 0, 5, 0, 6, 0}
	buf.WriteString("RIFF\x00\x00\x00\x00WAVE")
	buf.WriteString("LIST\x02\x00\x00\x00ab")
	fmtChunk := make([]byte, 16)
	binary.LittleEndian.PutUint16(fmtChunk[0:], 1)
	binary.LittleEndian.PutUint16(fmtChunk[2:], 2)
	binary.LittleEndian.PutUint32(fmtChunk[4:], 44100)
	binary.LittleEndian.PutUint16(fmtChunk[12:], 4)
	binary.LittleEndian.PutUint16(fmtChunk[14:], 16)
	buf.WriteString("fmt \x10\x00\x00\x00")
	buf.Write(fmtChunk)
	// A pipe writer declares more data than it sends.
	buf.WriteString("data\xff\xff\xff\x7f")
	buf.Write(data)
	w, err := ReadWAV(bytes.NewReader(buf.Bytes()), true)
	assert.NoError(t, err)
	assert.Equal(t, Format{44100, 16, 2}, w.Format)
	assert.Equal(t, int64(3), w.Frames)
	assert.NotEqual(t, "", w.MD5)

	_, err = ReadWAV(bytes.NewReader(append(bytes.Clone(buf.Bytes()), 9)), false)
	assert.Error(t, err, "partial frame")
	_, err = ReadWAV(bytes.NewReader([]byte("RIFF\x00\x00\x00\x00WAVE")), false)
	assert.Error(t, err)
}

// TestDurationTrial is the encode duration trial on generated fixtures:
// flac -d then lame -V0 at the sample rates and depths the gate takes and
// at lengths around MP3 frame boundaries. lame's decoder honours the
// encoder delay and padding in the LAME header, so every encode decodes to
// exactly the source's sample count. Real CD rips are still to be checked.
func TestDurationTrial(t *testing.T) {
	ctx := context.Background()
	p := Pipeline{EncoderArgs: []string{"-V0"}, Versions: versions}
	tests := []struct {
		rate, depth, frames int
	}{
		{44100, 16, 1},
		{44100, 16, 1151},
		{44100, 16, 1152},
		{44100, 16, 1153},
		{44100, 16, 17641},
		{44100, 24, 17640},
		{44100, 24, 44100*5 + 7},
		{48000, 16, 100003},
		{48000, 24, 48000 * 3},
	}
	for _, tt := range tests {
		dir := t.TempDir()
		src := filepath.Join(dir, "in.flac")
		fixture.FLAC{SampleRate: tt.rate, BitDepth: tt.depth, Frames: tt.frames}.Write(t, src)
		id, err := flac.AudioIdentity(ctx, src)
		assert.NoError(t, err)
		out, err := p.Run(ctx, src, Format{tt.rate, tt.depth, 2}, id, dir, "out.mp3")
		assert.NoError(t, err, "%+v", tt)
		assert.Equal(t, int64(tt.frames), out.Frames)
		assert.NotEqual(t, "", out.FrameHash)
		_, err = os.Stat(filepath.Join(dir, "out.wav"))
		assert.True(t, os.IsNotExist(err), "WAV left behind")
		// One frame more or less fails.
		assert.Error(t, VerifyDuration(ctx, out.Path, int64(tt.frames+1), tt.rate))
		assert.Error(t, VerifyDuration(ctx, out.Path, int64(tt.frames), 22050))
	}
}

func TestRunChecksSource(t *testing.T) {
	ctx := context.Background()
	p := Pipeline{EncoderArgs: []string{"-V0"}, Versions: versions}
	dir := t.TempDir()
	src := filepath.Join(dir, "in.flac")
	fixture.FLAC{}.Write(t, src)
	id, err := flac.AudioIdentity(ctx, src)
	assert.NoError(t, err)

	_, err = p.Run(ctx, src, Format{44100, 16, 2}, "0123", dir, "a.mp3")
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "audio identity")
	_, err = p.Run(ctx, src, Format{48000, 16, 2}, id, dir, "b.mp3")
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "catalog has")

	zero := filepath.Join(dir, "zero.flac")
	fixture.FLAC{ZeroMD5: true}.Write(t, zero)
	zid, err := flac.AudioIdentity(ctx, zero)
	assert.NoError(t, err)
	_, err = p.Run(ctx, zero, Format{44100, 16, 2}, zid, dir, "c.mp3")
	assert.NoError(t, err, "a zero STREAMINFO MD5 uses the decoded MD5")
}

func TestRunHelperFailures(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	src := filepath.Join(dir, "in.flac")
	fixture.FLAC{}.Write(t, src)
	id, err := flac.AudioIdentity(ctx, src)
	assert.NoError(t, err)
	f := Format{44100, 16, 2}

	// A failing encode and a bad encoder argument both report lame.
	_, err = Pipeline{EncoderArgs: []string{"--no-such-option"}, Versions: versions}.Run(ctx, src, f, id, dir, "a.mp3")
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "lame")

	// An encoder that truncates its output fails verification.
	bin := t.TempDir()
	lame, err := exec.LookPath("lame")
	assert.NoError(t, err)
	script := "#!/bin/sh\n" + lame + " \"$@\" || exit $?\nfor last; do :; done\ncase \"$last\" in *.mp3) head -c 2000 \"$last\" > \"$last.t\" && mv \"$last.t\" \"$last\";; esac\n"
	assert.NoError(t, os.WriteFile(filepath.Join(bin, "lame"), []byte(script), 0o755))
	flacPath, err := exec.LookPath("flac")
	assert.NoError(t, err)
	assert.NoError(t, os.Symlink(flacPath, filepath.Join(bin, "flac")))
	t.Setenv("PATH", bin)
	_, err = Pipeline{EncoderArgs: []string{"-V0"}, Versions: versions}.Run(ctx, src, f, id, dir, "b.mp3")
	assert.Error(t, err)

	// A missing decoder.
	assert.NoError(t, os.Remove(filepath.Join(bin, "flac")))
	_, err = Pipeline{EncoderArgs: []string{"-V0"}, Versions: versions}.Run(ctx, src, f, id, dir, "c.mp3")
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "flac")
}
