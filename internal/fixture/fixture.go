// Package fixture generates audio files for tests with the flac helper,
// and MP3s from them with lame.
package fixture

import (
	"bytes"
	"encoding/binary"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"testing"

	"go.senan.xyz/taglib"
)

// FLAC describes a generated FLAC file.
type FLAC struct {
	// Tags are Vorbis comments, written in order. A key may repeat.
	Tags [][2]string
	// SampleRate defaults to 44100, BitDepth to 16, and Channels to 2.
	SampleRate int
	BitDepth   int
	Channels   int
	// Frames is the length in sample frames, default 0.4 seconds.
	Frames int
	// CoverWidth, when non-zero, embeds a square front-cover JPEG.
	CoverWidth int
	// Pictures are embedded after the cover, in order.
	Pictures []Picture
	// Tone is the sine frequency in Hz, default 440. Different tones give
	// different audio identities.
	Tone int
	// ZeroMD5 clears the STREAMINFO MD5, as some encoders leave it.
	ZeroMD5 bool
	// Silent writes digital silence instead of a tone.
	Silent bool
}

// Picture is an embedded picture. Type is the FLAC picture type (3 is the
// front cover, 4 the back cover).
type Picture struct {
	Type int
	MIME string
	Data []byte
}

// Tags builds a tag list from alternating keys and values.
func Tags(kv ...string) [][2]string {
	out := make([][2]string, 0, len(kv)/2)
	for i := 0; i+1 < len(kv); i += 2 {
		out = append(out, [2]string{kv[i], kv[i+1]})
	}
	return out
}

// Write encodes a short stereo sine wave to path, creating parent
// directories. It fails the test if flac is not on PATH.
func (f FLAC) Write(t *testing.T, path string) {
	t.Helper()

	rate := f.SampleRate
	if rate == 0 {
		rate = 44100
	}
	depth := f.BitDepth
	if depth == 0 {
		depth = 16
	}
	channels := f.Channels
	if channels == 0 {
		channels = 2
	}
	frames := f.Frames
	if frames == 0 {
		frames = rate * 4 / 10
	}

	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}

	args := []string{
		"--silent", "--force", "--force-raw-format", "--endian=little", "--sign=signed",
		"--channels=" + strconv.Itoa(channels), "--bps=" + strconv.Itoa(depth), "--sample-rate=" + strconv.Itoa(rate),
		"--no-utf8-convert", "-o", path,
	}
	for _, kv := range f.Tags {
		args = append(args, "-T", kv[0]+"="+kv[1])
	}
	if f.CoverWidth > 0 {
		cover := filepath.Join(t.TempDir(), "cover.jpg")
		WriteJPEG(t, cover, f.CoverWidth, f.CoverWidth)
		args = append(args, "--picture=3|image/jpeg|||"+cover)
	}
	for i, pic := range f.Pictures {
		file := filepath.Join(t.TempDir(), "pic"+strconv.Itoa(i))
		if err := os.WriteFile(file, pic.Data, 0o644); err != nil {
			t.Fatal(err)
		}
		args = append(args, "--picture="+strconv.Itoa(pic.Type)+"|"+pic.MIME+"|||"+file)
	}
	args = append(args, "-")

	tone := f.Tone
	if tone == 0 {
		tone = 440
	}
	cmd := exec.Command("flac", args...)
	pcm := sine(rate, depth, channels, frames, tone)
	if f.Silent {
		pcm = make([]byte, len(pcm))
	}
	cmd.Stdin = bytes.NewReader(pcm)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("flac %v: %v\n%s", args, err, out)
	}
	if f.ZeroMD5 {
		zeroMD5(t, path)
	}
}

// zeroMD5 overwrites the STREAMINFO MD5, which flac always writes first:
// "fLaC", a 4-byte block header, then 18 bytes before the MD5.
func zeroMD5(t *testing.T, path string) {
	t.Helper()
	f, err := os.OpenFile(path, os.O_RDWR, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if _, err := f.WriteAt(make([]byte, 16), 4+4+18); err != nil {
		t.Fatal(err)
	}
}

// WriteMP3 encodes f's audio to an MP3 at path with lame -V 0, then
// writes f's tags and, with CoverWidth, a front cover, through TagLib.
// Pictures are left out.
func (f FLAC) WriteMP3(t *testing.T, path string) {
	t.Helper()
	tagList, cover := f.Tags, f.CoverWidth
	f.Tags, f.CoverWidth, f.Pictures = nil, 0, nil
	src := filepath.Join(t.TempDir(), "src.flac")
	f.Write(t, src)
	wav := filepath.Join(t.TempDir(), "src.wav")
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{
		{"flac", "--decode", "--silent", "-o", wav, src},
		{"lame", "--silent", "-V", "0", wav, path},
	} {
		if out, err := exec.Command(args[0], args[1:]...).CombinedOutput(); err != nil {
			t.Fatalf("%v: %v\n%s", args, err, out)
		}
	}
	if len(tagList) > 0 {
		m := map[string][]string{}
		for _, kv := range tagList {
			m[kv[0]] = append(m[kv[0]], kv[1])
		}
		if err := taglib.WriteTags(path, m, taglib.Clear); err != nil {
			t.Fatal(err)
		}
	}
	if cover > 0 {
		if err := taglib.WriteImageOptions(path, JPEG(t, cover, cover), 0, "Front Cover", "", "image/jpeg"); err != nil {
			t.Fatal(err)
		}
	}
}

// WriteJPEG writes a baseline JPEG gradient.
func WriteJPEG(t *testing.T, path string, width, height int) {
	t.Helper()
	WriteFile(t, path, JPEG(t, width, height))
}

// WriteFile writes data to path, creating parent directories.
func WriteFile(t *testing.T, path string, data []byte) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, data, 0o644); err != nil {
		t.Fatal(err)
	}
}

// JPEG returns a baseline JPEG gradient.
func JPEG(t *testing.T, width, height int) []byte {
	t.Helper()
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, gradient(width, height), &jpeg.Options{Quality: 90}); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

// PNG returns a PNG gradient.
func PNG(t *testing.T, width, height int) []byte {
	t.Helper()
	var buf bytes.Buffer
	if err := png.Encode(&buf, gradient(width, height)); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func gradient(width, height int) image.Image {
	img := image.NewRGBA(image.Rect(0, 0, width, height))
	for y := range height {
		for x := range width {
			img.Set(x, y, color.RGBA{R: uint8(200 * x / max(1, width)), G: 120, B: uint8(40 + 200*y/max(1, height)), A: 255})
		}
	}
	return img
}

// sine returns frames sample frames of interleaved little-endian PCM. The
// default 0.4 seconds is long enough for rsgain to measure.
func sine(rate, depth, channels, frames, tone int) []byte {
	amp := float64(int(1)<<(depth-1)-1) / 4
	bytesPer := depth / 8
	buf := make([]byte, 0, frames*channels*bytesPer)
	var sample [4]byte
	for i := range frames {
		v := int32(amp * math.Sin(2*math.Pi*float64(tone)*float64(i)/float64(rate)))
		binary.LittleEndian.PutUint32(sample[:], uint32(v))
		for range channels {
			buf = append(buf, sample[:bytesPer]...)
		}
	}
	return buf
}
