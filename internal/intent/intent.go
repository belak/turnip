// Package intent reads and writes turnip.toml, an album's intent file: the
// release, the gain and art modes, and the field values set for the album
// and for each track, keyed by audio identity.
package intent

import (
	"fmt"
	"regexp"
	"strings"

	"github.com/belak/turnip/internal/meta"
)

// FileName is the intent file's name in the album directory.
const FileName = "turnip.toml"

// Mode is a gain or art mode.
type Mode string

// Modes. An unset mode is ModeAlbum.
const (
	ModeAlbum Mode = "album"
	ModeTrack Mode = "track"
)

// Intent is a parsed turnip.toml.
type Intent struct {
	// Release is the MusicBrainz release ID, or "" for a local album.
	Release string
	// Gain and Art are the modes as set, or "" when the key is absent,
	// which means ModeAlbum.
	Gain Mode
	Art  Mode
	// Album holds the values set under [album].
	Album meta.Layer
	// Entries are the [track] tables, sorted by key.
	Entries []Entry
	// Warnings are dead but harmless entries, to show above the change
	// screen.
	Warnings []string
}

// Local reports whether the album has no release.
func (in *Intent) Local() bool { return in.Release == "" }

// Entry is one [track] table.
type Entry struct {
	// Key is the table key as written: an audio identity, or
	// "<audio-id>:<filename>" for audio that two files share.
	Key     string
	AudioID string
	// Name is the file name of a qualified key, else "".
	Name string
	// Comment is the comment after the table heading, which names the
	// file when turnip wrote it.
	Comment string
	Fields  meta.Layer
	// File is the index of the album file the entry matches, or -1 when
	// its audio matches no file (only possible for an empty table).
	File int
}

// Entry returns the entry matching album file i.
func (in *Intent) Entry(i int) (Entry, bool) {
	for _, e := range in.Entries {
		if e.File == i {
			return e, true
		}
	}
	return Entry{}, false
}

// Track returns the values set for album file i, or nil.
func (in *Intent) Track(i int) meta.Layer {
	e, _ := in.Entry(i)
	return e.Fields
}

// Effective returns album file i's effective values over base: its own
// table, else [album], else base. A local album's base is nil.
func (in *Intent) Effective(i int, base meta.Values) meta.Values {
	return meta.Resolve(base, in.Track(i), in.Album)
}

// File is an album file as Parse matches entries to it.
type File struct {
	Name    string
	AudioID string
}

// Error lists what is wrong with a turnip.toml, one problem per line.
type Error struct {
	Problems []string
}

func (e *Error) Error() string {
	return FileName + ": " + strings.Join(e.Problems, "; ")
}

var audioIDRe = regexp.MustCompile(`^[0-9a-f]{32}$`)

// IsAudioID reports whether s is an audio identity: 32 lowercase hex
// digits.
func IsAudioID(s string) bool { return audioIDRe.MatchString(s) }

// Keys returns the table key for each file: its audio identity, or
// "<audio-id>:<filename>" when another file has the same audio.
func Keys(files []File) []string {
	count := map[string]int{}
	for _, f := range files {
		count[f.AudioID]++
	}
	out := make([]string, len(files))
	for i, f := range files {
		out[i] = f.AudioID
		if count[f.AudioID] > 1 {
			out[i] = f.AudioID + ":" + f.Name
		}
	}
	return out
}

// splitKey reads a table key into its audio identity and file name.
func splitKey(key string) (id, name string, err error) {
	id, name, qualified := strings.Cut(key, ":")
	if !IsAudioID(id) {
		return "", "", fmt.Errorf("%q is not an audio identity (32 lowercase hex digits, optionally followed by :<filename>)", key)
	}
	if qualified && name == "" {
		return "", "", fmt.Errorf("%q has an empty file name after the colon", key)
	}
	return id, name, nil
}
