// Package paths renders root-relative paths from desired metadata using the
// configured Expr components, then sanitizes and checks them.
package paths

import (
	"errors"
	"fmt"
	"path/filepath"
	"reflect"
	"regexp"
	"strconv"
	"strings"
	"unicode"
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

// shorten ends a length error with how to resolve it.
const shorten = "; set a shorter path.title (or path.album, ...) in turnip.toml"

// Env is the typed environment each path component is evaluated in.
type Env struct {
	Album           string `expr:"album"`
	AlbumArtist     string `expr:"albumartist"`
	AlbumArtistSort string `expr:"albumartist_sort"`
	Genre           string `expr:"genre"`
	Date            string `expr:"date"`
	Year            int    `expr:"year"`
	OriginalDate    string `expr:"original_date"`
	// OriginalYear is the year of OriginalDate, 0 when unknown.
	OriginalYear     int      `expr:"original_year"`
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
	HasNumber bool `expr:"has_number"`
	// TrackNumber is the number zero-padded to two digits ("03"), ""
	// without one; DiscNumber is the disc ("2"), "" on a one-disc album.
	TrackNumber string `expr:"tracknumber"`
	DiscNumber  string `expr:"discnumber"`
	// TrackArtist is the artist when it is not the album artist, else "".
	TrackArtist      string   `expr:"track_artist"`
	DiscTracks       int      `expr:"disc_tracks"`
	Lyrics           string   `expr:"lyrics"`
	Comment          string   `expr:"comment"`
	MBTrackID        string   `expr:"mb_trackid"`
	MBReleaseTrackID string   `expr:"mb_releasetrackid"`
	MBArtistID       []string `expr:"mb_artistid"`
}

// The functions path components can call besides expr's own: pad(n,
// width) zero-pads a number; fallback(a, b, ...) is the first value that
// is not empty or zero; wrap(before, x, after) is x between before and
// after, or "" when x is empty or zero; paren(x) is wrap(" (", x, ")").
var functions = []expr.Option{
	expr.Function("pad",
		func(params ...any) (any, error) {
			return fmt.Sprintf("%0*d", params[1].(int), params[0].(int)), nil
		},
		new(func(int, int) string),
	),
	expr.Function("fallback",
		func(params ...any) (any, error) {
			for _, p := range params {
				if !zero(p) {
					return p, nil
				}
			}
			return params[len(params)-1], nil
		},
		new(func(string, ...string) string),
		new(func(int, ...int) int),
	),
	expr.Function("wrap",
		func(params ...any) (any, error) { return wrap(params[0].(string), params[1], params[2].(string)), nil },
		new(func(string, string, string) string),
		new(func(string, int, string) string),
	),
	expr.Function("paren",
		func(params ...any) (any, error) { return wrap(" (", params[0], ")"), nil },
		new(func(string) string),
		new(func(int) string),
	),
}

// zero reports whether a function argument is empty or zero.
func zero(v any) bool {
	switch v := v.(type) {
	case string:
		return v == ""
	case int:
		return v == 0
	}
	return v == nil
}

func wrap(before string, x any, after string) string {
	if zero(x) {
		return ""
	}
	return before + fmt.Sprint(x) + after
}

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
		prog, err := expr.Compile(src, append([]expr.Option{expr.Env(Env{}), expr.AsKind(reflect.String)}, functions...)...)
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
				Reason: fmt.Sprintf("component %d is %d bytes (limit %d)%s", i+1, n, MaxComponentBytes, shorten),
			}
		}
		parts = append(parts, comp)
	}

	rel := filepath.Join(parts...)
	if n := utf8.RuneCountInString(rel); n > MaxPathChars {
		return "", &Error{Path: rel, Reason: fmt.Sprintf("path is %d characters (limit %d)%s", n, MaxPathChars, shorten)}
	}
	return rel, nil
}

// Sanitize post-processes one rendered component: transliteration to ASCII
// when paths.ascii is set, the replace rules in order, then separator
// removal and Unicode NFC. A component they leave empty becomes "_". It
// does not check lengths or reject "." and "..".
func (r *Renderer) Sanitize(comp string) string {
	out := comp
	if r.ascii {
		out = ascii(out)
	}
	for _, rule := range r.replace {
		out = rule.re.ReplaceAllLiteralString(out, rule.with)
	}
	out = strings.Map(func(c rune) rune {
		if c == '/' || c == '\\' || c == 0 {
			return -1
		}
		return c
	}, out)
	if out == "" && comp != "" {
		return "_"
	}
	return norm.NFC.String(out)
}

// ascii transliterates s to ASCII. A symbol anyascii gives an emoji
// shortcode for (✝ is ":cross:") becomes its words capitalized ("Cross"),
// with a space between it and a letter or digit beside it.
func ascii(s string) string {
	var b strings.Builder
	runes := []rune(s)
	alnum := func(c rune) bool { return unicode.IsLetter(c) || unicode.IsDigit(c) }
	for i, c := range runes {
		t := anyascii.TransliterateRune(c)
		words, ok := shortcode(t)
		if !ok {
			b.WriteString(t)
			continue
		}
		if out := b.String(); out != "" && alnum(rune(out[len(out)-1])) {
			b.WriteByte(' ')
		}
		b.WriteString(words)
		if i+1 < len(runes) && alnum(runes[i+1]) {
			b.WriteByte(' ')
		}
	}
	return b.String()
}

// shortcode returns the words of an emoji shortcode (":black_heart:" is
// "Black Heart"), and whether t is one.
func shortcode(t string) (string, bool) {
	if len(t) < 3 || t[0] != ':' || t[len(t)-1] != ':' || strings.ContainsAny(t[1:len(t)-1], ": ") {
		return "", false
	}
	name := t[1 : len(t)-1]
	words := strings.Split(name, "_")
	for i, w := range words {
		if w != "" {
			words[i] = strings.ToUpper(w[:1]) + w[1:]
		}
	}
	return strings.Join(words, " "), true
}

func envOf(v meta.Values) Env {
	var track, disc, trackArtist string
	if v.Has("number") {
		track = fmt.Sprintf("%02d", v.Int("number"))
	}
	if v.Int("discs") > 1 {
		disc = strconv.Itoa(v.Int("disc"))
	}
	if a := v.Get("artist"); a != v.Get("albumartist") {
		trackArtist = a
	}
	return Env{
		OriginalYear:     yearOf(v.Get("original_date")),
		TrackNumber:      track,
		DiscNumber:       disc,
		TrackArtist:      trackArtist,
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
		Comment:          v.Get("comment"),
		MBTrackID:        v.Get("mb_trackid"),
		MBReleaseTrackID: v.Get("mb_releasetrackid"),
		MBArtistID:       v["mb_artistid"],
	}
}

// yearOf is a date's year: its leading four digits, 0 without them.
func yearOf(date string) int {
	if len(date) < 4 {
		return 0
	}
	y, err := strconv.Atoi(date[:4])
	if err != nil {
		return 0
	}
	return y
}

// Overlay returns the values the path template sees: each file's values
// with its path overrides (intent.PathLayers) over them.
func Overlay(values []meta.Values, overrides []meta.Layer) []meta.Values {
	if overrides == nil {
		return values
	}
	out := make([]meta.Values, len(values))
	for i, v := range values {
		out[i] = meta.Resolve(v, overrides[i])
	}
	return out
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
