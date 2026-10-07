// Package scan finds album directories under a path.
package scan

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	"github.com/belak/turnip/internal/roots"
)

// StateDir is the per-root directory Turnip owns. Walks never enter it.
const StateDir = roots.StateDir

// discDir matches multi-disc rip subdirectories such as "CD1" or "Disc 2".
var discDir = regexp.MustCompile(`(?i)^(cd|disc|disk)\s*(\d+)`)

// Album is one album directory and its audio files.
type Album struct {
	// Dir is the album directory.
	Dir string
	// Tracks are the audio files, in directory order.
	Tracks []Track
	// Other lists non-audio files directly in Dir, relative to it.
	Other []string
}

// Track is one audio file of an album.
type Track struct {
	Path string
	// Disc is the disc number from a CD1/CD2-style subdirectory, or 0.
	Disc int
}

// Result is everything a walk found.
type Result struct {
	Albums []Album
	// Nested lists directories holding audio below an album directory.
	// They are reported, not treated as albums.
	Nested []string
	// Unsupported lists directories laid out partly like a multi-disc rip
	// (some CD1/Disc 2-style subdirectories with audio, plus others). They
	// are reported, not guessed at.
	Unsupported []string
	// Deep lists directories holding audio more than one level below a
	// copying import's PATH, which WalkOne does not look into.
	Deep []string
	// Errs are directories that could not be read.
	Errs []error
}

// IsAudio reports whether a file name is an audio file Turnip manages.
func IsAudio(name string) bool {
	return strings.EqualFold(filepath.Ext(name), ".flac")
}

// Walk finds album directories under root. Descent stops at the first
// directory with audio. A directory with no audio of its own whose
// subdirectories all match CD1/Disc 2-style names and hold audio is one
// multi-disc album.
func Walk(root string) *Result {
	var res Result
	res.walk(root)
	return &res
}

func (r *Result) walk(dir string) {
	audio, other, subdirs, err := list(dir)
	if err != nil {
		r.Errs = append(r.Errs, err)
		return
	}
	if r.album(dir, audio, other, subdirs) {
		return
	}
	for _, sub := range subdirs {
		r.walk(filepath.Join(dir, sub))
	}
}

// WalkOne finds album directories for a copying import: root itself, or
// each directory directly inside it. Audio deeper than that is reported
// in Deep, not imported.
func WalkOne(root string) *Result {
	var r Result
	audio, other, subdirs, err := list(root)
	if err != nil {
		r.Errs = append(r.Errs, err)
		return &r
	}
	if r.album(root, audio, other, subdirs) {
		return &r
	}
	for _, sub := range subdirs {
		dir := filepath.Join(root, sub)
		audio, other, subsub, err := list(dir)
		if err != nil {
			r.Errs = append(r.Errs, err)
			continue
		}
		if r.album(dir, audio, other, subsub) {
			continue
		}
		for _, s := range subsub {
			r.deep(filepath.Join(dir, s))
		}
	}
	return &r
}

// album records dir as an album, a multi-disc album, or an unsupported
// layout, and reports whether it did.
func (r *Result) album(dir string, audio, other, subdirs []string) bool {
	if len(audio) > 0 {
		album := Album{Dir: dir, Other: other}
		for _, name := range audio {
			album.Tracks = append(album.Tracks, Track{Path: filepath.Join(dir, name)})
		}
		r.Albums = append(r.Albums, album)
		for _, sub := range subdirs {
			r.nested(filepath.Join(dir, sub))
		}
		return true
	}
	if album, ok := r.multiDisc(dir, other, subdirs); ok {
		r.Albums = append(r.Albums, album)
		return true
	}
	if r.partlyDiscs(dir, subdirs) {
		r.Unsupported = append(r.Unsupported, dir)
		return true
	}
	return false
}

// deep records the first directory with audio on each branch below dir.
func (r *Result) deep(dir string) {
	audio, _, subdirs, err := list(dir)
	if err != nil {
		r.Errs = append(r.Errs, err)
		return
	}
	if len(audio) > 0 {
		r.Deep = append(r.Deep, dir)
		return
	}
	for _, sub := range subdirs {
		r.deep(filepath.Join(dir, sub))
	}
}

// multiDisc builds a multi-disc album when every subdirectory is a disc
// directory holding audio.
func (r *Result) multiDisc(dir string, other, subdirs []string) (Album, bool) {
	if len(subdirs) == 0 {
		return Album{}, false
	}

	album := Album{Dir: dir, Other: other}
	var deeper []string
	for _, sub := range subdirs {
		m := discDir.FindStringSubmatch(sub)
		if m == nil {
			return Album{}, false
		}
		disc, err := strconv.Atoi(m[2])
		if err != nil {
			return Album{}, false
		}

		path := filepath.Join(dir, sub)
		audio, subOther, subSubdirs, err := list(path)
		if err != nil || len(audio) == 0 {
			return Album{}, false
		}
		for _, name := range audio {
			album.Tracks = append(album.Tracks, Track{Path: filepath.Join(path, name), Disc: disc})
		}
		for _, name := range subOther {
			album.Other = append(album.Other, filepath.Join(sub, name))
		}
		for _, s := range subSubdirs {
			deeper = append(deeper, filepath.Join(path, s))
		}
	}

	for _, d := range deeper {
		r.nested(d)
	}
	return album, true
}

// partlyDiscs reports whether some subdirectory is a disc directory
// holding audio, when multiDisc did not accept the layout.
func (r *Result) partlyDiscs(dir string, subdirs []string) bool {
	for _, sub := range subdirs {
		if !discDir.MatchString(sub) {
			continue
		}
		if audio, _, _, err := list(filepath.Join(dir, sub)); err == nil && len(audio) > 0 {
			return true
		}
	}
	return false
}

// nested records every directory at or below dir that holds audio.
func (r *Result) nested(dir string) {
	audio, _, subdirs, err := list(dir)
	if err != nil {
		r.Errs = append(r.Errs, err)
		return
	}
	if len(audio) > 0 {
		r.Nested = append(r.Nested, dir)
	}
	for _, sub := range subdirs {
		r.nested(filepath.Join(dir, sub))
	}
}

// list splits a directory's entries into audio files, other files, and
// subdirectories, skipping StateDir and anything that is not a regular
// file or directory.
func list(dir string) (audio, other, subdirs []string, err error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, nil, nil, fmt.Errorf("read %s: %w", dir, err)
	}
	for _, e := range entries {
		name := e.Name()
		switch {
		case e.IsDir():
			if name != StateDir {
				subdirs = append(subdirs, name)
			}
		case e.Type().IsRegular():
			if IsAudio(name) {
				audio = append(audio, name)
			} else {
				other = append(other, name)
			}
		}
	}
	return audio, other, subdirs, nil
}
