// Package inspect reads an album directory into an Album: its audio files
// with their tags, audio identity, durations, and pictures, and the other
// files beside them.
package inspect

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/belak/turnip/internal/flac"
	"github.com/belak/turnip/internal/meta"
	"github.com/belak/turnip/internal/mp3"
	"github.com/belak/turnip/internal/tags"
)

// Album is an album directory as read.
type Album struct {
	Dir string
	// Files holds the audio files directly in Dir, and with
	// Options.AnyDiscFolder those in the folders directly in it, sorted by
	// name.
	Files []File
	// Other lists every other file under Dir, relative to it with forward
	// slashes, sorted. Directories are not listed.
	Other []string
	// Discs maps each folder holding audio to its disc: its place in
	// name order, from 1.
	Discs map[string]int
}

// Disc returns the disc a file's folder gives, 0 for a file directly in
// the album directory.
func (a *Album) Disc(name string) int {
	dir, _, ok := strings.Cut(name, "/")
	if !ok {
		return 0
	}
	return a.Discs[dir]
}

// File is one audio file as read.
type File struct {
	// Name is the file's path within the album directory, with forward
	// slashes: a name, or a folder and a name ("CD1/01.flac").
	Name string
	// AudioID is the audio identity (see Options.Identity).
	AudioID string
	// Tags holds every tag TagLib reports, keyed by its property name.
	Tags map[string][]string
	// Values are the registry's stored fields as the tags give them.
	Values meta.Values
	Audio  tags.Audio
	// Images are the embedded pictures, in file order, and Front the data
	// of the first front cover, or nil.
	Images []tags.Image
	Front  []byte
	// Size and ModTime (in nanoseconds) are the file's stat when read, to
	// refuse a write to a file that changed since.
	Size    int64
	ModTime int64
}

// Path returns the full path of a file in the album.
func (a *Album) Path(f File) string { return filepath.Join(a.Dir, f.Name) }

// Names returns the files' names.
func (a *Album) Names() []string {
	out := make([]string, len(a.Files))
	for i, f := range a.Files {
		out[i] = f.Name
	}
	return out
}

// Values returns the files' values as their tags give them.
func (a *Album) Values() []meta.Values {
	out := make([]meta.Values, len(a.Files))
	for i, f := range a.Files {
		out[i] = f.Values
	}
	return out
}

// Options configures Read. The zero value runs flac from PATH.
type Options struct {
	// FLAC decodes files whose STREAMINFO has no MD5.
	FLAC flac.Helper
	// AnyDiscFolder reads the audio in every folder directly in the album
	// directory as a disc of it.
	AnyDiscFolder bool
}

// Identity returns an audio file's audio identity: for a FLAC, its
// STREAMINFO MD5 (see flac.Helper.AudioIdentity), and for an MP3, the
// MD5 of its MPEG frames (see mp3.FrameHash). It stays the same through
// renames and retags, and changes only with the audio.
func (o Options) Identity(ctx context.Context, path string) (string, error) {
	if IsLossy(filepath.Base(path)) {
		return mp3.FrameHash(path)
	}
	return o.FLAC.AudioIdentity(ctx, path)
}

// Verify checks a written copy of an audio file: its audio identity is
// want, and a FLAC passes flac -t.
func (o Options) Verify(ctx context.Context, path, want string) error {
	if IsLossy(filepath.Base(path)) {
		return mp3.Verify(path, want)
	}
	return o.FLAC.Verify(ctx, path, want)
}

// TempPrefix starts the names of the directories turnip stages writes in,
// inside the album directory. Read skips them; the next write removes
// any left by a crash.
const TempPrefix = ".turnip-tmp-"

// IsAudio reports whether a file name is an audio file turnip manages: a
// FLAC, or an MP3 for audio only available lossy.
func IsAudio(name string) bool {
	ext := filepath.Ext(name)
	return strings.EqualFold(ext, ".flac") || strings.EqualFold(ext, ".mp3")
}

// IsLossy reports whether an audio file name is a lossy one, an MP3.
func IsLossy(name string) bool { return strings.EqualFold(filepath.Ext(name), ".mp3") }

// Format names an audio file's format for a screen: "MP3" for a lossy
// file, "" for a FLAC.
func Format(name string) string {
	if IsLossy(name) {
		return "MP3"
	}
	return ""
}

// Dir returns the album directory a command argument selects: the path
// itself when it is a directory, else the directory holding the file. The
// result is absolute, clean, and free of symlinks.
func Dir(path string) (string, error) {
	abs, err := filepath.Abs(path)
	if err != nil {
		return "", err
	}
	resolved, err := filepath.EvalSymlinks(abs)
	if errors.Is(err, fs.ErrNotExist) {
		return "", fmt.Errorf("%s: no such file or directory", abs)
	}
	if err != nil {
		return "", err
	}
	abs = resolved
	info, err := os.Stat(abs)
	if err != nil {
		return "", err
	}
	if !info.IsDir() {
		abs = filepath.Dir(abs)
	}
	return abs, nil
}

// SubdirAudioError reports audio files below the album directory, usually
// a rip split into CD1/ and CD2/.
type SubdirAudioError struct {
	Dir   string
	Files []string
}

// Error lists the directories holding the files, one per line.
func (e *SubdirAudioError) Error() string {
	var dirs []string
	count := map[string]int{}
	for _, f := range e.Files {
		d := filepath.Dir(f)
		if count[d] == 0 {
			dirs = append(dirs, d)
		}
		count[d]++
	}
	var b strings.Builder
	fmt.Fprintf(&b, "%s: audio files below the album directory:\n", e.Dir)
	for _, d := range dirs {
		fmt.Fprintf(&b, "  %s/ (%s)\n", d, plural(count[d], "file", "files"))
	}
	b.WriteString("move them into the album directory, import with --disc-per-folder\n" +
		"to read each folder as a disc, or tag each folder as its own album")
	return b.String()
}

func plural(n int, one, many string) string {
	if n == 1 {
		return "1 " + one
	}
	return fmt.Sprintf("%d %s", n, many)
}

// Read reads the album directory dir. Audio files below dir are an error
// (SubdirAudioError) unless opts.AnyDiscFolder takes them, and so is an
// audio file that is a symlink or cannot be read.
func Read(ctx context.Context, dir string, opts Options) (*Album, error) {
	a := &Album{Dir: dir}
	var below []string
	err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if path == dir {
			return nil
		}
		if strings.HasPrefix(d.Name(), TempPrefix) && filepath.Dir(path) == dir {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if d.IsDir() {
			return nil
		}
		rel, err := filepath.Rel(dir, path)
		if err != nil {
			return err
		}
		rel = filepath.ToSlash(rel)
		switch {
		case !IsAudio(d.Name()):
			a.Other = append(a.Other, rel)
		case !inAlbum(rel, opts.AnyDiscFolder):
			below = append(below, rel)
		case d.Type()&fs.ModeSymlink != 0:
			return fmt.Errorf("%s: is a symlink; turnip does not follow symlinks", path)
		case !d.Type().IsRegular():
			return fmt.Errorf("%s: not a regular file", path)
		default:
			a.Files = append(a.Files, File{Name: rel})
		}
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", dir, err)
	}
	if len(below) > 0 {
		slices.Sort(below)
		return nil, &SubdirAudioError{Dir: dir, Files: below}
	}
	slices.Sort(a.Other)
	slices.SortFunc(a.Files, func(x, y File) int { return strings.Compare(x.Name, y.Name) })
	a.Discs = discs(a.Files)

	var errs []error
	for i := range a.Files {
		if err := readFile(ctx, a, &a.Files[i], opts); err != nil {
			errs = append(errs, err)
		}
	}
	if err := errors.Join(errs...); err != nil {
		return nil, err
	}
	return a, nil
}

// inAlbum reports whether a path relative to the album directory is
// directly in it or, with discs, directly in a folder in it.
func inAlbum(rel string, discs bool) bool {
	_, name, nested := strings.Cut(rel, "/")
	return !nested || discs && !strings.Contains(name, "/")
}

// discs numbers the folders holding the files in name order.
func discs(files []File) map[string]int {
	var dirs []string
	for _, f := range files {
		if dir, _, ok := strings.Cut(f.Name, "/"); ok {
			dirs = append(dirs, dir)
		}
	}
	slices.Sort(dirs)
	dirs = slices.Compact(dirs)
	if len(dirs) == 0 {
		return nil
	}
	out := make(map[string]int, len(dirs))
	for i, d := range dirs {
		out[d] = i + 1
	}
	return out
}

func readFile(ctx context.Context, a *Album, f *File, opts Options) error {
	path := a.Path(*f)
	info, err := os.Lstat(path)
	if err != nil {
		return err
	}
	f.Size, f.ModTime = info.Size(), info.ModTime().UnixNano()
	tf, err := tags.Read(path)
	if err != nil {
		return err
	}
	id, err := opts.Identity(ctx, path)
	if err != nil {
		return fmt.Errorf("audio identity of %s: %w", path, err)
	}
	f.AudioID = id
	f.Tags = tf.Tags
	f.Values = meta.FromTags(tf.Tags)
	f.Audio = tf.Audio
	f.Images = tf.Images
	f.Front = tf.Front
	return nil
}
