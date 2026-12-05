package mp3

import (
	"bytes"
	"encoding/binary"
	"os"
	"path/filepath"
	"testing"

	"github.com/alecthomas/assert/v2"

	"github.com/belak/turnip/internal/fixture"
)

// encodeMP3 writes a short MP3 and returns its bytes.
func encodeMP3(t *testing.T) []byte {
	t.Helper()
	out := filepath.Join(t.TempDir(), "a.mp3")
	fixture.FLAC{}.WriteMP3(t, out)
	data, err := os.ReadFile(out)
	assert.NoError(t, err)
	return data
}

func id3v2(body []byte, footer bool) []byte {
	size := len(body)
	flags := byte(0)
	if footer {
		flags = 0x10
	}
	h := []byte{'I', 'D', '3', 4, 0, flags, byte(size >> 21 & 0x7f), byte(size >> 14 & 0x7f), byte(size >> 7 & 0x7f), byte(size & 0x7f)}
	out := append(h, body...)
	if footer {
		f := append([]byte("3DI"), h[3:]...)
		out = append(out, f...)
	}
	return out
}

func ape(items []byte) []byte {
	footer := make([]byte, 32)
	copy(footer, "APETAGEX")
	binary.LittleEndian.PutUint32(footer[8:], 2000)
	binary.LittleEndian.PutUint32(footer[12:], uint32(len(items)+32))
	binary.LittleEndian.PutUint32(footer[20:], 1<<31)
	header := bytes.Clone(footer)
	return append(append(header, items...), footer...)
}

func id3v1() []byte {
	tag := make([]byte, 128)
	copy(tag, "TAGtitle")
	return tag
}

func TestFrameHashIgnoresTags(t *testing.T) {
	audio := encodeMP3(t)
	dir := t.TempDir()
	write := func(name string, parts ...[]byte) string {
		path := filepath.Join(dir, name)
		assert.NoError(t, os.WriteFile(path, bytes.Join(parts, nil), 0o644))
		return path
	}
	want, err := FrameHash(write("bare.mp3", audio))
	assert.NoError(t, err)

	tagged := []string{
		write("id3v2.mp3", id3v2([]byte("TIT2 body"), false), audio),
		write("two-id3v2.mp3", id3v2([]byte("a"), false), id3v2([]byte("bb"), true), audio),
		write("all.mp3", id3v2([]byte("x"), false), audio, ape([]byte("items")), id3v1()),
		write("appended.mp3", audio, id3v2([]byte("tail"), true), id3v1()),
	}
	for _, path := range tagged {
		got, err := FrameHash(path)
		assert.NoError(t, err, path)
		assert.Equal(t, want, got, path)
	}

	// The Xing/LAME frame is part of the hash.
	changed := bytes.Clone(audio)
	i := bytes.Index(changed, []byte("LAME"))
	assert.True(t, i > 0)
	changed[i+20] ^= 0xff
	got, err := FrameHash(write("changed.mp3", id3v2([]byte("x"), false), changed))
	assert.NoError(t, err)
	assert.NotEqual(t, want, got)

	assert.NoError(t, Verify(tagged[0], want))
	assert.Error(t, Verify(tagged[0], got))

	_, err = FrameHash(write("junk.mp3", id3v2([]byte("x"), false), []byte("not audio at all")))
	assert.Error(t, err)
	_, err = FrameHash(write("short.mp3", id3v2(make([]byte, 50), false)[:30]))
	assert.Error(t, err)
}
