package encode

import (
	"bufio"
	"crypto/md5"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"hash"
	"io"
)

// WAV is what ReadWAV found in a WAV stream.
type WAV struct {
	Format Format
	// Frames is the number of sample frames in the data chunk.
	Frames int64
	// MD5 is the hex MD5 of the sample data, when asked for. For 16- and
	// 24-bit PCM it equals the FLAC STREAMINFO MD5 of the same audio.
	MD5 string
}

// ReadWAV reads a RIFF WAVE stream's format and counts its sample frames,
// hashing the samples when withMD5 is set. A data chunk whose declared size
// runs past the end of the stream, as lame writes to a pipe, ends at the
// end of the stream.
func ReadWAV(r io.Reader, withMD5 bool) (WAV, error) {
	br := bufio.NewReader(r)
	var riff [12]byte
	if _, err := io.ReadFull(br, riff[:]); err != nil {
		return WAV{}, fmt.Errorf("read WAV header: %w", err)
	}
	if string(riff[:4]) != "RIFF" || string(riff[8:]) != "WAVE" {
		return WAV{}, errors.New("not a WAV stream")
	}

	var w WAV
	var blockAlign int64
	for {
		var ch [8]byte
		if _, err := io.ReadFull(br, ch[:]); err != nil {
			return WAV{}, errors.New("WAV stream has no data chunk")
		}
		id, size := string(ch[:4]), int64(binary.LittleEndian.Uint32(ch[4:]))
		switch id {
		case "fmt ":
			if size < 16 {
				return WAV{}, errors.New("short WAV fmt chunk")
			}
			body := make([]byte, size+size%2)
			if _, err := io.ReadFull(br, body); err != nil {
				return WAV{}, fmt.Errorf("read WAV fmt chunk: %w", err)
			}
			tag := binary.LittleEndian.Uint16(body[0:2])
			if tag != 1 && tag != 0xfffe {
				return WAV{}, fmt.Errorf("WAV format %#x is not PCM", tag)
			}
			w.Format = Format{
				Channels:   int(binary.LittleEndian.Uint16(body[2:4])),
				SampleRate: int(binary.LittleEndian.Uint32(body[4:8])),
				BitDepth:   int(binary.LittleEndian.Uint16(body[14:16])),
			}
			blockAlign = int64(binary.LittleEndian.Uint16(body[12:14]))
		case "data":
			if blockAlign == 0 {
				return WAV{}, errors.New("WAV data chunk before its fmt chunk")
			}
			var h hash.Hash
			dst := io.Discard
			if withMD5 {
				h = md5.New()
				dst = h
			}
			n, err := io.Copy(dst, io.LimitReader(br, size))
			if err != nil {
				return WAV{}, fmt.Errorf("read WAV data: %w", err)
			}
			if n%blockAlign != 0 {
				return WAV{}, errors.New("WAV data ends inside a sample frame")
			}
			w.Frames = n / blockAlign
			if h != nil {
				w.MD5 = hex.EncodeToString(h.Sum(nil))
			}
			// Drain anything after the samples so a writer on a pipe is
			// not blocked.
			_, _ = io.Copy(io.Discard, br)
			return w, nil
		default:
			if _, err := io.CopyN(io.Discard, br, size+size%2); err != nil {
				return WAV{}, fmt.Errorf("skip WAV %q chunk: %w", id, err)
			}
		}
	}
}
