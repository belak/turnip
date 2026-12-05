// Package paths renders root-relative paths from desired metadata using the
// configured Expr components, then sanitizes and checks them.
package paths

import (
	"errors"
	"fmt"
	"path/filepath"
	"reflect"
	"regexp"
	"strings"
	"unicode/utf8"

	anyascii "github.com/anyascii/go"
	"github.com/expr-lang/expr"
	"github.com/expr-lang/expr/vm"
	"golang.org/x/text/cases"
	"golang.org/x/text/unicode/norm"

	"github.com/belak/turnip/internal/config"
	"github.com/belak/turnip/internal/meta"
)

// Length limits. MaxComponentBytes is from beets' max_filename_length and
// counts UTF-8 bytes, extension included. MaxPathChars is the full
// root-relative path budget in code points, extension included.
const (
	MaxComponentBytes = 200
	MaxPathChars      = 240
)

// Env is the typed environment each path component is evaluated in.
type Env struct {
	Album            string   `expr:"album"`
	AlbumArtist      string   `expr:"albumartist"`
	AlbumArtistSort  string   `expr:"albumartist_sort"`
	Genre            string   `expr:"genre"`
	Date             string   `expr:"date"`
	Year             int      `expr:"year"`
	OriginalDate     string   `expr:"original_date"`
	Compilation      bool     `expr:"compilation"`
	Discs            int      `expr:"discs"`
	MBAlbumID        string   `expr:"mb_albumid"`
	MBAlbumArtistID  []string `expr:"mb_albumartistid"`
	MBReleaseGroupID string   `expr:"mb_releasegroupid"`

	Title        string `expr:"title"`
	Artist       string `expr:"artist"`
	Composer     string `expr:"composer"`
	ComposerSort string `expr:"composer_sort"`
	Disc         int    `expr:"disc"`
	Number       int    `expr:"number"`
	// HasNumber tells a track with no number from track 0, a pregap.
	HasNumber        bool     `expr:"has_number"`
	DiscTracks       int      `expr:"disc_tracks"`
	Lyrics           string   `expr:"lyrics"`
	MBTrackID        string   `expr:"mb_trackid"`
	MBReleaseTrackID string   `expr:"mb_releasetrackid"`
	MBArtistID       []string `expr:"mb_artistid"`
}

var padFunc = expr.Function("pad",
	func(params ...any) (any, error) {
		return fmt.Sprintf("%0*d", params[1].(int), params[0].(int)), nil
	},
	new(func(int, int) string),
)

type replacement struct {
	re   *regexp.Regexp
	with string
}

// Renderer turns desired metadata into sanitized relative paths.
type Renderer struct {
	components []*vm.Program
	replace    []replacement
	ascii      bool
}

// New compiles the path configuration. Errors name the offending key.
func New(cfg config.Paths) (*Renderer, error) {
	r := Renderer{ascii: cfg.ASCII}
	var errs []error
	for i, src := range cfg.Album {
		prog, err := expr.Compile(src, expr.Env(Env{}), expr.AsKind(reflect.String), padFunc)
		if err != nil {
			errs = append(errs, fmt.Errorf("paths.album[%d]: %w", i, err))
			continue
		}
		r.components = append(r.components, prog)
	}
	for i, rule := range cfg.Replace {
		re, err := rule.Regexp()
		if err != nil {
			errs = append(errs, fmt.Errorf("paths.replace[%d].pattern: %w", i, err))
			continue
		}
		r.replace = append(r.replace, replacement{re: re, with: rule.With})
	}
	if len(cfg.Album) == 0 {
		errs = append(errs, errors.New("paths.album: needs at least one component"))
	}
	if err := errors.Join(errs...); err != nil {
		return nil, err
	}
	return &r, nil
}

// Error is a path that cannot be rendered or fails a check.
type Error struct {
	// Path is what was rendered so far, for the message.
	Path   string
	Reason string
}

func (e *Error) Error() string {
	if e.Path == "" {
		return e.Reason
	}
	return fmt.Sprintf("%s: %s", e.Path, e.Reason)
}

// Track renders one track's relative path from its values, derived fields
// included (see meta.Derive). ext is the file extension with its dot, such
// as ".flac".
func (r *Renderer) Track(v meta.Values, ext string) (string, error) {
	env := envOf(v)

	parts := make([]string, 0, len(r.components))
	for i, prog := range r.components {
		out, err := expr.Run(prog, env)
		if err != nil {
			return "", fmt.Errorf("paths.album[%d]: %w", i, err)
		}

		comp := r.Sanitize(out.(string))
		partial := filepath.Join(append(parts, comp)...)
		switch comp {
		case "":
			return "", &Error{Path: partial, Reason: fmt.Sprintf("component %d is empty", i+1)}
		case ".", "..":
			return "", &Error{Path: partial, Reason: fmt.Sprintf("component %d is %q", i+1, comp)}
		}
		if i == len(r.components)-1 {
			comp += ext
		}
		if n := len(comp); n > MaxComponentBytes {
			return "", &Error{
				Path:   filepath.Join(append(parts, comp)...),
				Reason: fmt.Sprintf("component %d is %d bytes (limit %d)", i+1, n, MaxComponentBytes),
			}
		}
		parts = append(parts, comp)
	}

	rel := filepath.Join(parts...)
	if n := utf8.RuneCountInString(rel); n > MaxPathChars {
		return "", &Error{Path: rel, Reason: fmt.Sprintf("path is %d characters (limit %d)", n, MaxPathChars)}
	}
	return rel, nil
}

// Sanitize post-processes one rendered component: transliteration to ASCII
// when paths.ascii is set, the replace rules in order, then separator
// removal and Unicode NFC. It does not check lengths or reject "." and "..".
func (r *Renderer) Sanitize(comp string) string {
	if r.ascii {
		comp = anyascii.Transliterate(comp)
	}
	for _, rule := range r.replace {
		comp = rule.re.ReplaceAllLiteralString(comp, rule.with)
	}
	comp = strings.Map(func(c rune) rune {
		if c == '/' || c == '\\' || c == 0 {
			return -1
		}
		return c
	}, comp)
	return norm.NFC.String(comp)
}

func envOf(v meta.Values) Env {
	return Env{
		Album:            v.Get("album"),
		AlbumArtist:      v.Get("albumartist"),
		AlbumArtistSort:  v.Get("albumartist_sort"),
		Genre:            v.Get("genre"),
		Date:             v.Get("date"),
		Year:             v.Int("year"),
		OriginalDate:     v.Get("original_date"),
		Compilation:      v.Bool("compilation"),
		Discs:            v.Int("discs"),
		MBAlbumID:        v.Get("mb_albumid"),
		MBAlbumArtistID:  v["mb_albumartistid"],
		MBReleaseGroupID: v.Get("mb_releasegroupid"),

		Title:            v.Get("title"),
		Artist:           v.Get("artist"),
		Composer:         v.Get("composer"),
		ComposerSort:     v.Get("composer_sort"),
		Disc:             v.Int("disc"),
		Number:           v.Int("number"),
		HasNumber:        v.Has("number"),
		DiscTracks:       v.Int("disc_tracks"),
		Lyrics:           v.Get("lyrics"),
		MBTrackID:        v.Get("mb_trackid"),
		MBReleaseTrackID: v.Get("mb_releasetrackid"),
		MBArtistID:       v["mb_artistid"],
	}
}

// AlbumPaths is the rendered layout of one album.
type AlbumPaths struct {
	// Dir is the album directory relative to the root, from the first
	// track that rendered.
	Dir string
	// Tracks holds each track's path, aligned with the input. A track
	// that failed has an empty path and an entry in TrackErrs.
	Tracks    []string
	TrackErrs []error
	// Errs are album-level problems: tracks in different directories, or
	// tracks whose paths collide after case folding.
	Errs []error
}

// Album renders every track of an album, with derived fields set, each
// with its own extension (".flac"), and checks the album as a whole.
func (r *Renderer) Album(tracks []meta.Values, exts []string) *AlbumPaths {
	out := &AlbumPaths{
		Tracks:    make([]string, len(tracks)),
		TrackErrs: make([]error, len(tracks)),
	}
	seen := map[string]string{}
	for i, v := range tracks {
		rel, err := r.Track(v, exts[i])
		if err != nil {
			out.TrackErrs[i] = err
			continue
		}
		out.Tracks[i] = rel

		dir := filepath.Dir(rel)
		if out.Dir == "" {
			out.Dir = dir
		} else if dir != out.Dir {
			out.Errs = append(out.Errs, &Error{
				Path:   rel,
				Reason: fmt.Sprintf("track is outside the album directory %s", out.Dir),
			})
		}

		key := Fold(rel)
		if prev, ok := seen[key]; ok {
			out.Errs = append(out.Errs, &Error{Path: rel, Reason: fmt.Sprintf("collides with %s", prev)})
			continue
		}
		seen[key] = rel
	}
	return out
}

// Fold returns the collision key for a path: NFC, then Unicode case
// folding.
func Fold(s string) string {
	return cases.Fold().String(norm.NFC.String(s))
}
