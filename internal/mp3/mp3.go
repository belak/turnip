// Package mp3 hashes the MPEG audio frames of an MP3 file, its audio
// identity, so a retag can prove it left the audio alone.
package mp3

import (
	"bytes"
	"crypto/md5"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
)

// Tag sizes and signatures.
const (
	id3v2Header = 10
	id3v1Size   = 128
	apeFooter   = 32
)

// FrameHash returns the hex MD5 of a file's MPEG audio frames, its audio
// identity, in the same form as a FLAC's STREAMINFO MD5: the
// bytes between any leading ID3v2 tags and any trailing APE, ID3v1, or
// appended ID3v2 tags. The first frame, which holds LAME's Xing/LAME
// header, is included. The audio must start with an MPEG frame sync.
func FrameHash(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return "", err
	}
	start, end, err := Frames(f, info.Size())
	if err != nil {
		return "", fmt.Errorf("%s: %w", path, err)
	}
	h := md5.New()
	if _, err := io.Copy(h, io.NewSectionReader(f, start, end-start)); err != nil {
		return "", fmt.Errorf("hash %s: %w", path, err)
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// Verify checks that a written file's audio frames hash to want.
func Verify(path, want string) error {
	got, err := FrameHash(path)
	if err != nil {
		return err
	}
	if got != want {
		return errors.New("audio does not match its audio identity")
	}
	return nil
}

// Frames returns the byte range [start, end) of the MPEG audio frames in a
// file of the given size.
func Frames(r io.ReaderAt, size int64) (start, end int64, err error) {
	end = size
	// Leading ID3v2 tags; some files carry more than one.
	for {
		n, ok, err := id3v2At(r, start, end)
		if err != nil {
			return 0, 0, err
		}
		if !ok {
			break
		}
		start += n
	}
	// Trailing tags, in any order.
	for {
		n, err := trailing(r, start, end)
		if err != nil {
			return 0, 0, err
		}
		if n == 0 {
			break
		}
		end -= n
	}
	var sync [2]byte
	if end-start < 4 {
		return 0, 0, errors.New("no MPEG audio frames")
	}
	if _, err := r.ReadAt(sync[:], start); err != nil {
		return 0, 0, err
	}
	if sync[0] != 0xff || sync[1]&0xe0 != 0xe0 {
		return 0, 0, errors.New("audio does not start with an MPEG frame")
	}
	return start, end, nil
}

// id3v2At returns the size of an ID3v2 tag at off, including its footer.
func id3v2At(r io.ReaderAt, off, end int64) (int64, bool, error) {
	if end-off < id3v2Header {
		return 0, false, nil
	}
	var h [id3v2Header]byte
	if _, err := r.ReadAt(h[:], off); err != nil {
		return 0, false, err
	}
	if string(h[:3]) != "ID3" {
		return 0, false, nil
	}
	n := id3v2Header + syncsafe(h[6:10])
	if h[5]&0x10 != 0 {
		n += id3v2Header
	}
	if off+n > end {
		return 0, false, errors.New("truncated ID3v2 tag")
	}
	return n, true, nil
}

// trailing returns the size of the tag that ends at end, or 0.
func trailing(r io.ReaderAt, start, end int64) (int64, error) {
	if end-start >= id3v1Size {
		var b [3]byte
		if _, err := r.ReadAt(b[:], end-id3v1Size); err != nil {
			return 0, err
		}
		if string(b[:]) == "TAG" {
			return id3v1Size, nil
		}
	}
	if end-start >= apeFooter {
		var f [apeFooter]byte
		if _, err := r.ReadAt(f[:], end-apeFooter); err != nil {
			return 0, err
		}
		if string(f[:8]) == "APETAGEX" {
			// The size counts the items and the footer; a header, when
			// flagged, comes before them.
			n := int64(binary.LittleEndian.Uint32(f[12:16]))
			if binary.LittleEndian.Uint32(f[20:24])&(1<<31) != 0 {
				n += apeFooter
			}
			if n < apeFooter || n > end-start {
				return 0, errors.New("bad APE tag size")
			}
			return n, nil
		}
	}
	if end-start >= id3v2Header {
		var f [id3v2Header]byte
		if _, err := r.ReadAt(f[:], end-id3v2Header); err != nil {
			return 0, err
		}
		if bytes.Equal(f[:3], []byte("3DI")) {
			n := 2*id3v2Header + syncsafe(f[6:10])
			if n > end-start {
				return 0, errors.New("bad appended ID3v2 tag size")
			}
			return n, nil
		}
	}
	return 0, nil
}

func syncsafe(b []byte) int64 {
	return int64(b[0]&0x7f)<<21 | int64(b[1]&0x7f)<<14 | int64(b[2]&0x7f)<<7 | int64(b[3]&0x7f)
}
