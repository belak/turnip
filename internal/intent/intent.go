// Package intent reads and writes turnip.toml, an album's intent file: the
// release, the per-album settings (gain and art modes, featured artists,
// duration tolerance), and the field values set for the album and for
// each track, keyed by audio identity. Turnip writes the file only when it
// creates it; after that it is the user's.
package intent

import (
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/belak/turnip/internal/inspect"
	"github.com/belak/turnip/internal/meta"
)

// FileName is the intent file's name in the album directory.
const FileName = inspect.IntentFile

// Mode is a gain or art mode.
type Mode string

// Modes. An unset mode is ModeAlbum.
const (
	ModeAlbum Mode = "album"
	ModeTrack Mode = "track"
)

// Intent is a parsed turnip.toml. Track tables are keyed by audio
// identity, so renames and retags need no bookkeeping, and files that
// share audio share a table.
type Intent struct {
	// Release is the MusicBrainz release ID, or "" for a local album.
	Release string
	// Gain and Art are the modes as set, or "" when the key is absent,
	// which means ModeAlbum.
	Gain Mode
	Art  Mode
	// FeaturedArtists overrides tags.featured_artists, or is "" when the
	// key is absent.
	FeaturedArtists string
	// Tolerance overrides musicbrainz.duration_tolerance, or is nil when
	// the key is absent.
	Tolerance *time.Duration
	// Album holds the values set under [album], and AlbumPath those under
	// its path table.
	Album     meta.Layer
	AlbumPath meta.Layer
	// Entries are the [track] tables, sorted by key.
	Entries []Entry
	// Warnings are dead but harmless entries, to show above the change
	// screen.
	Warnings []string
	// Text is the file as parsed, written back verbatim when the user
	// edits it.
	Text []byte
}

// Local reports whether the album has no release.
func (in *Intent) Local() bool { return in.Release == "" }

// Entry is one [track] table.
type Entry struct {
	// Key is the table key: an audio identity.
	Key    string
	Fields meta.Layer
	// Path holds the values set under the table's path table: what the
	// path template sees instead of Fields' for this track.
	Path meta.Layer
	// Files are the album files with this audio, by index: one, or more
	// when files share audio. None for a table whose audio matches no
	// file, which is possible only for an empty table.
	Files []int
}

// Entry returns the entry for album file i.
func (in *Intent) Entry(i int) (Entry, bool) {
	for _, e := range in.Entries {
		if slices.Contains(e.Files, i) {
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

// PathLayers returns the path overrides for each of n album files: its
// table's path values over [album]'s. Nil when in is nil.
func (in *Intent) PathLayers(n int) []meta.Layer {
	if in == nil {
		return nil
	}
	out := make([]meta.Layer, n)
	for i := range out {
		e, _ := in.Entry(i)
		out[i] = in.AlbumPath.Clone()
		if out[i] == nil {
			out[i] = meta.Layer{}
		}
		for k, v := range e.Path {
			out[i][k] = v
		}
	}
	return out
}

// File is an album file as Parse matches entries to it.
type File struct {
	Name    string
	AudioID string
}

// Files returns an album's files as Parse matches entries to them.
func Files(a *inspect.Album) []File {
	out := make([]File, len(a.Files))
	for i, f := range a.Files {
		out[i] = File{Name: f.Name, AudioID: f.AudioID}
	}
	return out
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
