// Package encode turns a master FLAC into a mirror's MP3 through a fixed
// sequence of stages, written in Go rather than configured:
//
//	probe -> format gate -> decode -> encode
//
// Each stage takes the previous stage's staged file and audio format and
// returns the next. Stages that run a helper add its argument vector and
// version to the output's encode key, so changing either re-encodes.
// Resampling or downmixing would be one more stage between decode and
// encode, with the gate relaxed for the formats it handles.
package encode

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"

	"github.com/belak/turnip/internal/mp3"
	"github.com/belak/turnip/internal/tags"
)

// maxStderr bounds the helper output kept for error messages.
const maxStderr = 2000

// Helpers the stages run.
const (
	FLAC = "flac"
	LAME = "lame"
)

// Format is an audio stream format.
type Format struct {
	SampleRate int
	BitDepth   int
	Channels   int
}

// Known reports whether the format has been read.
func (f Format) Known() bool { return f.SampleRate > 0 && f.Channels > 0 }

func (f Format) String() string {
	rate := fmt.Sprintf("%g kHz", float64(f.SampleRate)/1000)
	return fmt.Sprintf("%s, %d-bit, %d channel(s)", rate, f.BitDepth, f.Channels)
}

// Probe returns a master file's format: the cached observation when it is
// known, otherwise read from the file. fresh reports a read, which the
// caller caches.
func Probe(cached Format, path string) (f Format, fresh bool, err error) {
	if cached.Known() {
		return cached, false, nil
	}
	a, err := tags.ReadAudio(path)
	if err != nil {
		return Format{}, false, err
	}
	return Format{SampleRate: a.SampleRate, BitDepth: a.BitDepth, Channels: a.Channels}, true, nil
}

// Gate is the format gate: the formats the encode stage takes, which lame
// encodes from flac's WAV output directly. Anything else needs a stage v1
// does not have, so the album is skipped rather than resampled or
// downmixed.
func Gate(f Format) error {
	if f.Channels != 2 || (f.SampleRate != 44100 && f.SampleRate != 48000) || (f.BitDepth != 16 && f.BitDepth != 24) {
		return fmt.Errorf("unsupported audio format %s; the MP3 encoder takes stereo 44.1 or 48 kHz, 16- or 24-bit", f)
	}
	return nil
}

// Stage is one helper run recorded in an encode key.
type Stage struct {
	Name    string   `json:"stage"`
	Helper  string   `json:"helper"`
	Args    []string `json:"args"`
	Version string   `json:"version"`
}

// Key identifies an encode: the source audio identity and every helper
// stage's arguments and version.
type Key struct {
	Source string  `json:"source"`
	Stages []Stage `json:"stages"`
}

// String returns the key as stored.
func (k Key) String() string {
	data, err := json.Marshal(k)
	if err != nil {
		panic(err) // plain strings always marshal
	}
	return string(data)
}

// ParseKey reads a stored key.
func ParseKey(s string) (Key, error) {
	var k Key
	err := json.Unmarshal([]byte(s), &k)
	return k, err
}

// Matches reports whether stored describes the encode k would produce. A
// stage version k leaves empty, because its helper is not available, is
// not compared: the encode could not run anyway.
func (k Key) Matches(stored Key) bool {
	if k.Source != stored.Source || len(k.Stages) != len(stored.Stages) {
		return false
	}
	for i, s := range k.Stages {
		o := stored.Stages[i]
		if s.Name != o.Name || s.Helper != o.Helper || !slices.Equal(s.Args, o.Args) ||
			(s.Version != "" && s.Version != o.Version) {
			return false
		}
	}
	return true
}

// Fixed helper arguments. Input and output paths follow them and are not
// part of the key.
var decodeArgs = []string{"--decode", "--silent", "--force"}

func encodeArgs(encoderArgs []string) []string {
	return append([]string{"--silent"}, encoderArgs...)
}

// Pipeline is a mirror's encode settings and the helper versions found.
type Pipeline struct {
	EncoderArgs []string
	// Versions maps each helper to its version, or "" when it is missing.
	Versions func(helper string) string
}

// Key returns the encode key for a source audio identity.
func (p Pipeline) Key(source string) Key {
	return Key{Source: source, Stages: []Stage{
		{Name: "decode", Helper: FLAC, Args: decodeArgs, Version: p.Versions(FLAC)},
		{Name: "encode", Helper: LAME, Args: encodeArgs(p.EncoderArgs), Version: p.Versions(LAME)},
	}}
}

// Encoded is an MP3 written to staging, before tagging.
type Encoded struct {
	Path string
	// Frames is the source length in sample frames, which the MP3 decodes
	// to.
	Frames int64
	// FrameHash is the hash of the MPEG frames; tagging must keep it.
	FrameHash string
}

// Run decodes the master at src to a WAV in dir, checks it is the audio
// the catalog knows (identity, the STREAMINFO or decoded MD5) in the
// probed format, encodes it to dir/name with lame, and verifies the MP3
// decodes to exactly the source's length. The WAV is removed.
func (p Pipeline) Run(ctx context.Context, src string, probed Format, identity, dir, name string) (Encoded, error) {
	wav := filepath.Join(dir, strings.TrimSuffix(name, filepath.Ext(name))+".wav")
	defer func() { _ = os.Remove(wav) }()
	info, err := decode(ctx, src, wav)
	if err != nil {
		return Encoded{}, err
	}
	if info.MD5 != identity {
		return Encoded{}, errors.New("decoded audio differs from the catalog's audio identity (master replaced outside Turnip)")
	}
	if info.Format != probed {
		return Encoded{}, fmt.Errorf("decoded audio is %s, but the catalog has %s", info.Format, probed)
	}
	if err := Gate(info.Format); err != nil {
		return Encoded{}, err
	}

	out := filepath.Join(dir, name)
	if err := run(ctx, LAME, append(encodeArgs(p.EncoderArgs), wav, out)...); err != nil {
		return Encoded{}, err
	}
	if err := os.Remove(wav); err != nil {
		return Encoded{}, err
	}
	if err := VerifyDuration(ctx, out, info.Frames, info.Format.SampleRate); err != nil {
		return Encoded{}, err
	}
	hash, err := mp3.FrameHash(out)
	if err != nil {
		return Encoded{}, err
	}
	return Encoded{Path: out, Frames: info.Frames, FrameHash: hash}, nil
}

// decode is the decode stage: flac -d to a WAV.
func decode(ctx context.Context, src, wav string) (WAV, error) {
	if err := run(ctx, FLAC, append(slices.Clone(decodeArgs), "-o", wav, "--", src)...); err != nil {
		return WAV{}, err
	}
	f, err := os.Open(wav)
	if err != nil {
		return WAV{}, err
	}
	defer f.Close()
	return ReadWAV(f, true)
}

// VerifyDuration checks that an MP3 decodes, with lame's own decoder, to
// frames sample frames at rate. lame's decoder trims the encoder delay
// and padding recorded in the LAME header, so a gapless encode decodes to
// exactly the source's length: the trial on generated 16- and 24-bit,
// 44.1 and 48 kHz fixtures of many lengths found no difference, so none
// is tolerated.
func VerifyDuration(ctx context.Context, path string, frames int64, rate int) error {
	cmd := exec.CommandContext(ctx, LAME, "--decode", "--silent", path, "-")
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("run lame: %w", err)
	}
	info, readErr := ReadWAV(out, false)
	if err := cmd.Wait(); err != nil {
		return fmt.Errorf("lame --decode: %w: %s", err, trim(stderr.String()))
	}
	if readErr != nil {
		return fmt.Errorf("lame --decode: %w", readErr)
	}
	switch {
	case info.Format.SampleRate != rate:
		return fmt.Errorf("encoded audio is %d Hz, the source %d Hz", info.Format.SampleRate, rate)
	case info.Frames != frames:
		return fmt.Errorf("encoded audio decodes to %d sample frames, the source has %d", info.Frames, frames)
	}
	return nil
}

func run(ctx context.Context, name string, args ...string) error {
	cmd := exec.CommandContext(ctx, name, args...)
	out, err := cmd.CombinedOutput()
	if err != nil {
		return fmt.Errorf("%s: %w: %s", name, err, trim(string(out)))
	}
	return nil
}

func trim(s string) string {
	s = strings.TrimSpace(s)
	if len(s) > maxStderr {
		s = s[:maxStderr] + "…"
	}
	return s
}
