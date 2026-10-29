// Package scan finds album directories under a path.
package scan

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/belak/turnip/internal/fsafe"
)

// StateDir is the per-root directory Turnip owns. Walks never enter it.
const StateDir = fsafe.StateDir

// Album is one album directory: a directory holding audio files.
type Album struct {
	Dir string
	// Tracks are the audio files directly in Dir, in directory order.
	Tracks []string
	// Other lists every other file in Dir and its subdirectories,
	// relative to Dir.
	Other []string
	// Nested lists subdirectories of Dir that hold audio. An album with
	// any is not one directory, so it cannot be imported as is.
	Nested []string
}

// Result is everything a walk found.
type Result struct {
	Albums []Album
	// Errs are directories that could not be read.
	Errs []error
}

// IsAudio reports whether a file name is an audio file Turnip manages.
func IsAudio(name string) bool {
	return strings.EqualFold(filepath.Ext(name), ".flac")
}

// Walk finds album directories at or under root. Descent stops at the
// first directory with audio.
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
	if len(audio) == 0 {
		for _, sub := range subdirs {
			r.walk(filepath.Join(dir, sub))
		}
		return
	}
	a := Album{Dir: dir, Other: other}
	for _, name := range audio {
		a.Tracks = append(a.Tracks, filepath.Join(dir, name))
	}
	for _, sub := range subdirs {
		r.contents(&a, sub)
	}
	r.Albums = append(r.Albums, a)
}

// contents adds the files of an album subdirectory, rel to the album,
// recording it as nested when it holds audio.
func (r *Result) contents(a *Album, rel string) {
	audio, other, subdirs, err := list(filepath.Join(a.Dir, rel))
	if err != nil {
		r.Errs = append(r.Errs, err)
		return
	}
	if len(audio) > 0 {
		a.Nested = append(a.Nested, rel)
	}
	for _, name := range other {
		a.Other = append(a.Other, filepath.Join(rel, name))
	}
	for _, sub := range subdirs {
		r.contents(a, filepath.Join(rel, sub))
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
