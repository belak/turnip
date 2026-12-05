// Package flac reads a FLAC file's audio identity and verifies files with
// the flac helper.
package flac

import (
	"bufio"
	"bytes"
	"context"
	"crypto/md5"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
)

// maxStderr bounds the helper output kept for error messages.
const maxStderr = 2000

// StreamMD5 returns the STREAMINFO MD5 of a FLAC file as hex. All zeros
// means the encoder did not record one.
func StreamMD5(path string) (string, error) {
	info, err := ReadStreamInfo(path)
	if err != nil {
		return "", err
	}
	return info.MD5, nil
}

// StreamInfo is a FLAC file's STREAMINFO: its stream format, length, and
// MD5.
type StreamInfo struct {
	SampleRate int
	Channels   int
	BitDepth   int
	// Samples is the length in sample frames, 0 when unknown.
	Samples int64
	// MD5 is the hex MD5 of the decoded audio, all zeros when unset.
	MD5 string
}

// ReadStreamInfo reads a FLAC file's STREAMINFO block.
func ReadStreamInfo(path string) (StreamInfo, error) {
	f, err := os.Open(path)
	if err != nil {
		return StreamInfo{}, err
	}
	defer f.Close()
	r := bufio.NewReader(f)

	magic := make([]byte, 4)
	if _, err := io.ReadFull(r, magic); err != nil {
		return StreamInfo{}, fmt.Errorf("%s: not a FLAC file", path)
	}
	// Some taggers prepend an ID3v2 tag; skip it.
	if string(magic[:3]) == "ID3" {
		rest := make([]byte, 6)
		if _, err := io.ReadFull(r, rest); err != nil {
			return StreamInfo{}, fmt.Errorf("%s: truncated ID3 header", path)
		}
		size := int64(rest[2])<<21 | int64(rest[3])<<14 | int64(rest[4])<<7 | int64(rest[5])
		if _, err := io.CopyN(io.Discard, r, size); err != nil {
			return StreamInfo{}, fmt.Errorf("%s: truncated ID3 tag", path)
		}
		if _, err := io.ReadFull(r, magic); err != nil {
			return StreamInfo{}, fmt.Errorf("%s: not a FLAC file", path)
		}
	}
	if string(magic) != "fLaC" {
		return StreamInfo{}, fmt.Errorf("%s: not a FLAC file", path)
	}

	var header [4]byte
	if _, err := io.ReadFull(r, header[:]); err != nil {
		return StreamInfo{}, fmt.Errorf("%s: truncated metadata", path)
	}
	if header[0]&0x7f != 0 {
		return StreamInfo{}, fmt.Errorf("%s: first metadata block is not STREAMINFO", path)
	}
	length := int(binary.BigEndian.Uint32([]byte{0, header[1], header[2], header[3]}))
	if length < 34 {
		return StreamInfo{}, fmt.Errorf("%s: short STREAMINFO", path)
	}
	info := make([]byte, length)
	if _, err := io.ReadFull(r, info); err != nil {
		return StreamInfo{}, fmt.Errorf("%s: truncated STREAMINFO", path)
	}
	// Bytes 10 to 17 pack the sample rate (20 bits), channels - 1 (3),
	// bits per sample - 1 (5), and total samples (36).
	packed := binary.BigEndian.Uint64(info[10:18])
	return StreamInfo{
		SampleRate: int(packed >> 44),
		Channels:   int(packed>>41&0x7) + 1,
		BitDepth:   int(packed>>36&0x1f) + 1,
		Samples:    int64(packed & (1<<36 - 1)),
		MD5:        hex.EncodeToString(info[18:34]),
	}, nil
}

// AudioOffset returns where a FLAC file's audio frames start: after any
// leading ID3v2 tag, the "fLaC" marker, and every metadata block. Only
// the block headers are read, so a large picture costs nothing.
func AudioOffset(path string) (int64, error) {
	f, err := os.Open(path)
	if err != nil {
		return 0, err
	}
	defer f.Close()
	var off int64
	var id3 [10]byte
	if _, err := f.ReadAt(id3[:], 0); err != nil {
		return 0, fmt.Errorf("%s: not a FLAC file", path)
	}
	if string(id3[:3]) == "ID3" {
		off = 10 + (int64(id3[6])<<21 | int64(id3[7])<<14 | int64(id3[8])<<7 | int64(id3[9]))
	}
	var magic [4]byte
	if _, err := f.ReadAt(magic[:], off); err != nil || string(magic[:]) != "fLaC" {
		return 0, fmt.Errorf("%s: not a FLAC file", path)
	}
	off += 4
	for {
		var h [4]byte
		if _, err := f.ReadAt(h[:], off); err != nil {
			return 0, fmt.Errorf("%s: truncated metadata", path)
		}
		off += 4 + (int64(h[1])<<16 | int64(h[2])<<8 | int64(h[3]))
		if h[0]&0x80 != 0 {
			return off, nil
		}
	}
}

// zeroMD5 is an unset STREAMINFO MD5.
var zeroMD5 = strings.Repeat("0", 32)

// IsZero reports whether a hex MD5 is all zeros.
func IsZero(md5 string) bool { return md5 == zeroMD5 }

// Helper runs the flac helper. Its zero value runs flac from PATH.
type Helper struct {
	// Path is the flac binary: a name looked up on PATH, or a path.
	Path string
}

func (h Helper) bin() string {
	if h.Path == "" {
		return "flac"
	}
	return h.Path
}

// DecodedMD5 decodes the file and returns the MD5 of its PCM, in the same
// form STREAMINFO uses: little-endian signed samples, interleaved.
func (h Helper) DecodedMD5(ctx context.Context, path string) (string, error) {
	h5 := md5.New()
	if err := h.Decode(ctx, path, h5); err != nil {
		return "", err
	}
	return hex.EncodeToString(h5.Sum(nil)), nil
}

// Decode decodes the file to w as raw PCM: little-endian signed samples,
// interleaved, each in as many bytes as its bit depth needs.
func (h Helper) Decode(ctx context.Context, path string, w io.Writer) error {
	cmd := exec.CommandContext(ctx, h.bin(), "--decode", "--stdout", "--silent",
		"--force-raw-format", "--endian=little", "--sign=signed", "--", path)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("run flac: %w", err)
	}
	_, copyErr := io.Copy(w, out)
	if copyErr != nil {
		// Stop flac rather than leave it blocked on a full pipe.
		_ = cmd.Process.Kill()
	}
	if err := cmd.Wait(); err != nil && copyErr == nil {
		return fmt.Errorf("flac --decode %s: %w: %s", path, err, trim(stderr.String()))
	}
	if copyErr != nil {
		return fmt.Errorf("flac --decode %s: %w", path, copyErr)
	}
	return nil
}

// Encode encodes the FLAC file src again to a new file dst with the
// encoder arguments args, such as ["-8"]. flac keeps the tags and
// pictures, and the audio is the same.
func (h Helper) Encode(ctx context.Context, src, dst string, args []string) error {
	cmdArgs := append(append([]string{"--silent"}, args...), "-o", dst, "--", src)
	cmd := exec.CommandContext(ctx, h.bin(), cmdArgs...)
	out, err := cmd.CombinedOutput()
	if err != nil {
		return fmt.Errorf("flac %s: %w: %s", strings.Join(args, " "), err, trim(string(out)))
	}
	return nil
}

// owned are the flac options Encode sets itself or that would change what
// it encodes: decoding, testing, where the output goes, and part of the
// input.
var owned = map[string]bool{
	"-d": true, "--decode": true, "-t": true, "--test": true, "-a": true, "--analyze": true,
	"-c": true, "--stdout": true, "-o": true, "--output-name": true, "--output-prefix": true,
	"--delete-input-file": true, "--skip": true, "--until": true,
}

// CheckArgs rejects encoder arguments that set what Encode sets.
func CheckArgs(args []string) error {
	var bad []string
	for _, a := range args {
		name, _, _ := strings.Cut(a, "=")
		if strings.HasPrefix(a, "-o") && !strings.HasPrefix(a, "--") {
			name = "-o"
		}
		if owned[name] {
			bad = append(bad, a)
		}
	}
	if len(bad) > 0 {
		return fmt.Errorf("%s: turnip sets what flac encodes, and where to", strings.Join(bad, ", "))
	}
	return nil
}

// AudioIdentity returns the file's audio identity: its STREAMINFO MD5 as
// hex, or its decoded-audio MD5 when STREAMINFO has none. It is the same
// for a file that is renamed, retagged, re-padded, or re-encoded
// losslessly, and changes only when the decoded samples do.
func (h Helper) AudioIdentity(ctx context.Context, path string) (string, error) {
	sum, err := StreamMD5(path)
	if err != nil {
		return "", err
	}
	if !IsZero(sum) {
		return sum, nil
	}
	return h.DecodedMD5(ctx, path)
}

// Test runs flac -t, which decodes the file and checks the STREAMINFO MD5
// when one is set.
func (h Helper) Test(ctx context.Context, path string) error {
	cmd := exec.CommandContext(ctx, h.bin(), "--test", "--silent", "--", path)
	out, err := cmd.CombinedOutput()
	if err != nil {
		return fmt.Errorf("flac --test %s: %w: %s", path, err, trim(string(out)))
	}
	return nil
}

// Verify checks a staged file: flac -t passes and its audio identity
// equals want.
func (h Helper) Verify(ctx context.Context, path, want string) error {
	if err := h.Test(ctx, path); err != nil {
		return err
	}
	got, err := h.AudioIdentity(ctx, path)
	if err != nil {
		return err
	}
	if got != want {
		return errors.New("audio does not match its audio identity")
	}
	return nil
}

func trim(s string) string {
	s = strings.TrimSpace(s)
	if len(s) > maxStderr {
		s = s[:maxStderr] + "..."
	}
	return s
}
