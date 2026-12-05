// Package lame encodes MP3s with the lame helper from raw PCM, as flac
// decodes it, and decodes them again so an encode's length can be checked.
package lame

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"strconv"
	"strings"
)

// maxStderr bounds the helper output kept for error messages.
const maxStderr = 2000

// fixed are the arguments turnip always passes that shape the output.
// lame's ReplayGain analysis is skipped: the mirror copies the measured
// tags instead.
var fixed = []string{"--noreplaygain"}

// Format is a raw PCM stream's format: little-endian signed samples,
// interleaved, each in as many bytes as its bit depth needs.
type Format struct {
	SampleRate int
	BitDepth   int
	Channels   int
}

// Supported reports why lame cannot encode a format from raw PCM, or nil.
// Given anything else, lame writes a file of the wrong length without
// failing.
func Supported(f Format) error {
	switch {
	case f.Channels != 1 && f.Channels != 2:
		return fmt.Errorf("%d channels; the MP3 encoder takes mono or stereo", f.Channels)
	case f.BitDepth != 16 && f.BitDepth != 24 && f.BitDepth != 32:
		return fmt.Errorf("%d-bit audio; the MP3 encoder takes 16, 24, or 32 bits", f.BitDepth)
	case f.SampleRate < 8000 || f.SampleRate > 192000:
		return fmt.Errorf("%s audio; the MP3 encoder takes 8 to 192 kHz", kHz(f.SampleRate)+" kHz")
	}
	return nil
}

// Settings names an encode by the arguments that shape its output: "lame
// --noreplaygain -V 0". A file encoded with other settings is encoded
// again.
func Settings(args []string) string {
	return strings.Join(append(append([]string{"lame"}, fixed...), args...), " ")
}

// owned are the options turnip sets itself, by name or, for short options
// that take a value, by prefix ("-s44.1"): the input format, the channel
// mode, decoding, and the LAME tag gapless playback needs.
var owned = map[string]bool{
	"-r": true, "-s": true, "--bitwidth": true, "--signed": true, "--unsigned": true,
	"--little-endian": true, "--big-endian": true, "-x": true, "-m": true, "-a": true,
	"--decode": true, "-t": true, "--nogap": true, "--nogapout": true, "--nogaptags": true,
	"--mp1input": true, "--mp2input": true, "--mp3input": true,
}

// CheckArgs rejects arguments that set what turnip sets.
func CheckArgs(args []string) error {
	var bad []string
	for _, a := range args {
		name := a
		if len(a) > 2 && a[0] == '-' && a[1] != '-' {
			name = a[:2]
		}
		if owned[name] {
			bad = append(bad, a)
		}
	}
	if len(bad) > 0 {
		return fmt.Errorf("%s: turnip sets the input format, channel mode, and LAME tag itself", strings.Join(bad, ", "))
	}
	return nil
}

// Helper runs the lame helper. Its zero value runs lame from PATH.
type Helper struct {
	// Path is the lame binary: a name looked up on PATH, or a path.
	Path string
}

func (h Helper) bin() string {
	if h.Path == "" {
		return "lame"
	}
	return h.Path
}

// Args returns lame's arguments to encode raw PCM of format f from stdin
// to dst, with the encoder arguments args.
func Args(f Format, args []string, dst string) []string {
	mode := "j"
	if f.Channels == 1 {
		mode = "m"
	}
	out := []string{
		"--silent", "-r", "-s", kHz(f.SampleRate), "--bitwidth", strconv.Itoa(f.BitDepth),
		"--signed", "--little-endian", "-m", mode,
	}
	out = append(out, fixed...)
	out = append(out, args...)
	return append(out, "-", dst)
}

// Encode encodes raw PCM of format f from pcm to a new file at dst.
func (h Helper) Encode(ctx context.Context, pcm io.Reader, f Format, args []string, dst string) error {
	if err := Supported(f); err != nil {
		return err
	}
	cmd := exec.CommandContext(ctx, h.bin(), Args(f, args, dst)...)
	cmd.Stdin = pcm
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("lame: %w: %s", err, trim(stderr.String()))
	}
	return nil
}

// Samples decodes an MP3 of the given channel count and returns its
// length in sample frames. lame decodes without the encoder delay and
// padding its LAME tag records, so an intact encode is as long as its
// source, at its own sample rate.
func (h Helper) Samples(ctx context.Context, path string, channels int) (int64, error) {
	if channels < 1 {
		return 0, errors.New("no channels")
	}
	cmd := exec.CommandContext(ctx, h.bin(), "--decode", "-t", "--silent", path, "-")
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	var n counter
	cmd.Stdout = &n
	if err := cmd.Run(); err != nil {
		return 0, fmt.Errorf("lame --decode %s: %w: %s", path, err, trim(stderr.String()))
	}
	// --decode writes 16-bit samples.
	return int64(n) / int64(2*channels), nil
}

type counter int64

func (c *counter) Write(p []byte) (int, error) {
	*c += counter(len(p))
	return len(p), nil
}

func kHz(rate int) string {
	return strconv.FormatFloat(float64(rate)/1000, 'f', -1, 64)
}

func trim(s string) string {
	s = strings.TrimSpace(s)
	if len(s) > maxStderr {
		s = s[:maxStderr] + "..."
	}
	return s
}
