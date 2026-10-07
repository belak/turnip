// Package fixture generates audio files for tests with the flac helper.
package fixture

import (
	"bytes"
	"encoding/binary"
	"image"
	"image/color"
	"image/jpeg"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"testing"
)

// FLAC describes a generated FLAC file.
type FLAC struct {
	// Tags are Vorbis comments, written in order. A key may repeat.
	Tags [][2]string
	// SampleRate defaults to 44100 and BitDepth to 16.
	SampleRate int
	BitDepth   int
	// CoverWidth, when non-zero, embeds a square front-cover JPEG.
	CoverWidth int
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

	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}

	args := []string{
		"--silent", "--force", "--force-raw-format", "--endian=little", "--sign=signed",
		"--channels=2", "--bps=" + strconv.Itoa(depth), "--sample-rate=" + strconv.Itoa(rate),
		"-o", path,
	}
	for _, kv := range f.Tags {
		args = append(args, "-T", kv[0]+"="+kv[1])
	}
	if f.CoverWidth > 0 {
		cover := filepath.Join(t.TempDir(), "cover.jpg")
		WriteJPEG(t, cover, f.CoverWidth, f.CoverWidth)
		args = append(args, "--picture=3|image/jpeg|||"+cover)
	}
	args = append(args, "-")

	cmd := exec.Command("flac", args...)
	cmd.Stdin = bytes.NewReader(sine(rate, depth))
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("flac %v: %v\n%s", args, err, out)
	}
}

// WriteJPEG writes a solid-color baseline JPEG.
func WriteJPEG(t *testing.T, path string, width, height int) {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, width, height))
	for y := range height {
		for x := range width {
			img.Set(x, y, color.RGBA{R: 200, G: 120, B: 40, A: 255})
		}
	}
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, img, nil); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, buf.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}
}

// sine returns a tenth of a second of interleaved little-endian stereo PCM.
func sine(rate, depth int) []byte {
	frames := rate / 10
	amp := float64(int(1)<<(depth-1)-1) / 4
	bytesPer := depth / 8
	buf := make([]byte, 0, frames*2*bytesPer)
	var sample [4]byte
	for i := range frames {
		v := int32(amp * math.Sin(2*math.Pi*440*float64(i)/float64(rate)))
		binary.LittleEndian.PutUint32(sample[:], uint32(v))
		for range 2 {
			buf = append(buf, sample[:bytesPer]...)
		}
	}
	return buf
}
