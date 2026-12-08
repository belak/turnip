package intent

import (
	"bytes"
	"errors"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/pelletier/go-toml/v2"

	"github.com/belak/turnip/internal/mb"
	"github.com/belak/turnip/internal/meta"
)

// Top-level keys.
const (
	keyRelease = "mb_release"
	keyGain    = "gain"
	keyArt     = "art"

	keyFeatured  = "featured_artists"
	keyTolerance = "duration_tolerance"
	keyAlbum     = "album"
	keyTrack     = "track"
	// keyPath is the path table inside [album] and [track] tables.
	keyPath = "path"
)

// Parse reads a turnip.toml for an album's files. fields is tags.fields,
// the fields turnip writes; only editable fields in it may be set. Every
// problem the file has is returned in one *Error.
func Parse(data []byte, files []File, fields []string) (*Intent, error) {
	var raw map[string]any
	if err := toml.NewDecoder(bytes.NewReader(data)).Decode(&raw); err != nil {
		var de *toml.DecodeError
		if errors.As(err, &de) {
			row, col := de.Position()
			return nil, &Error{Problems: []string{fmt.Sprintf("line %d, column %d: %s", row, col, de.Error())}}
		}
		return nil, &Error{Problems: []string{err.Error()}}
	}

	p := parser{allowed: map[string]bool{}}
	for _, name := range fields {
		p.allowed[name] = true
	}
	in := &Intent{Text: data}

	for _, k := range slices.Sorted(maps.Keys(raw)) {
		switch k {
		case keyRelease, keyGain, keyArt, keyFeatured, keyTolerance, keyAlbum, keyTrack:
		default:
			p.fail("unknown key %q", k)
		}
	}

	switch v, ok := raw[keyRelease]; {
	case !ok:
		p.fail("mb_release is missing; set mb_release, or run turnip tag --local")
	default:
		s, isStr := v.(string)
		switch {
		case !isStr:
			p.fail("mb_release must be a string")
		case s != "" && !mb.IsMBID(s):
			p.fail("mb_release %q is not a MusicBrainz release ID", s)
		default:
			in.Release = s
		}
	}
	in.Gain = p.mode(raw, keyGain)
	in.Art = p.mode(raw, keyArt)
	in.FeaturedArtists = p.featured(raw)
	in.Tolerance = p.tolerance(raw)

	if v, ok := raw[keyAlbum]; ok {
		t, isTable := v.(map[string]any)
		if !isTable {
			p.fail("album must be a table")
		}
		in.Album, in.AlbumPath = p.tables("[album]", t)
		p.perTrack(in.Album, "")
		p.perTrack(in.AlbumPath, "path.")
	}

	names := map[string][]string{}
	for _, f := range files {
		names[f.AudioID] = append(names[f.AudioID], f.Name)
	}
	if v, ok := raw[keyTrack]; ok {
		t, isTable := v.(map[string]any)
		if !isTable {
			p.fail("track must be a table of [track.\"<audio-id>\"] tables")
		}
		for _, key := range slices.Sorted(maps.Keys(t)) {
			e := Entry{Key: key}
			where := fmt.Sprintf("[track.%s]", quote(key))
			if n := names[key]; len(n) > 0 {
				where += " (" + strings.Join(n, ", ") + ")"
			}
			if !IsAudioID(key) {
				p.fail("%s: %q is not an audio identity (32 lowercase hex digits)", where, key)
				continue
			}
			tt, isTable := t[key].(map[string]any)
			if !isTable {
				p.fail("%s must be a table", where)
				continue
			}
			e.Fields, e.Path = p.tables(where, tt)
			in.Entries = append(in.Entries, e)
		}
	}

	p.match(in, files)
	in.Warnings = warnings(in, files)

	if len(p.problems) > 0 {
		return nil, &Error{Problems: p.problems}
	}
	return in, nil
}

type parser struct {
	allowed  map[string]bool
	problems []string
}

func (p *parser) fail(format string, args ...any) {
	p.problems = append(p.problems, fmt.Sprintf(format, args...))
}

func (p *parser) mode(raw map[string]any, key string) Mode {
	v, ok := raw[key]
	if !ok {
		return ""
	}
	s, _ := v.(string)
	switch m := Mode(s); m {
	case ModeAlbum, ModeTrack:
		return m
	}
	p.fail("%s must be %q or %q", key, ModeAlbum, ModeTrack)
	return ""
}

func (p *parser) featured(raw map[string]any) string {
	v, ok := raw[keyFeatured]
	if !ok {
		return ""
	}
	if s, _ := v.(string); meta.ValidFeatured(s) {
		return s
	}
	p.fail("%s must be %q, %q, or %q", keyFeatured, meta.FeaturedInArtist, meta.FeaturedInTitle, meta.FeaturedNone)
	return ""
}

func (p *parser) tolerance(raw map[string]any) *time.Duration {
	v, ok := raw[keyTolerance]
	if !ok {
		return nil
	}
	s, _ := v.(string)
	d, err := time.ParseDuration(s)
	switch {
	case err != nil:
		p.fail("%s must be a duration such as \"3s\"", keyTolerance)
	case d < 0:
		p.fail("%s must not be negative", keyTolerance)
	default:
		return &d
	}
	return nil
}

// tables reads an [album] or [track] table's field values, and those of
// its path table.
func (p *parser) tables(where string, t map[string]any) (fields, path meta.Layer) {
	v, ok := t[keyPath]
	if !ok {
		return p.layer(where, t), nil
	}
	pt, isTable := v.(map[string]any)
	rest := maps.Clone(t)
	delete(rest, keyPath)
	if !isTable {
		p.fail("%s: path must be a table, such as path.title = \"...\"", where)
		return p.layer(where, rest), nil
	}
	return p.layer(where, rest), p.pathLayer(where, pt)
}

// perTrack refuses [album] values for fields that differ by track.
func (p *parser) perTrack(l meta.Layer, prefix string) {
	for _, name := range l.Names() {
		if f, _ := meta.Lookup(name); f.PerTrack {
			p.fail("[album]: %s%s differs by track; set it in each track's table", prefix, name)
		}
	}
}

// pathLayer reads a path table: text fields, each a non-empty string.
func (p *parser) pathLayer(where string, t map[string]any) meta.Layer {
	l := meta.Layer{}
	for _, name := range slices.Sorted(maps.Keys(t)) {
		f, ok := meta.Lookup(name)
		switch {
		case !ok:
			p.fail("%s: unknown field path.%s", where, name)
			continue
		case !f.Editable || f.Type != meta.String:
			p.fail("%s: path.%s cannot be set; path overrides text fields such as album and title", where, name)
			continue
		}
		s, isStr := t[name].(string)
		if !isStr || s == "" || strings.ContainsAny(s, "\n\r") {
			p.fail("%s: path.%s: want a non-empty string on one line", where, name)
			continue
		}
		l[name] = []string{s}
	}
	return l
}

// layer reads one table's field values.
func (p *parser) layer(where string, t map[string]any) meta.Layer {
	l := meta.Layer{}
	for _, name := range slices.Sorted(maps.Keys(t)) {
		f, ok := meta.Lookup(name)
		switch {
		case !ok:
			p.fail("%s: unknown field %q", where, name)
			continue
		case !f.Editable:
			p.fail("%s: %s cannot be set in %s", where, name, FileName)
			continue
		case !p.allowed[name]:
			p.fail("%s: %s is not in tags.fields, so turnip never writes it", where, name)
			continue
		}
		vals, err := convert(f, t[name])
		if err != nil {
			p.fail("%s: %s: %v", where, name, err)
			continue
		}
		if f.Required && len(vals) == 0 {
			p.fail("%s: %s cannot be empty", where, name)
			continue
		}
		l[name] = vals
	}
	return l
}

// match points each entry at the album files with its audio. An entry
// with values whose audio matches no file is an error.
func (p *parser) match(in *Intent, files []File) {
	byID := map[string][]int{}
	for i, f := range files {
		byID[f.AudioID] = append(byID[f.AudioID], i)
	}
	for j := range in.Entries {
		e := &in.Entries[j]
		e.Files = byID[e.Key]
		if len(e.Files) == 0 && (len(e.Fields) > 0 || len(e.Path) > 0) {
			p.fail("entry for audio %s matches no file; was it re-ripped? Delete the entry or change its key", e.Key)
		}
	}
}

func warnings(in *Intent, files []File) []string {
	if len(files) == 0 {
		return nil
	}
	var out []string
	for _, name := range in.Album.Names() {
		every := true
		for i := range files {
			if _, ok := in.Track(i).Lookup(name); !ok {
				every = false
				break
			}
		}
		if every {
			out = append(out, fmt.Sprintf("[album] %s is set on every track, so it applies to none", name))
		}
	}
	return out
}

var dateRe = regexp.MustCompile(`^\d{4}(-\d{2}(-\d{2})?)?$`)

// convert reads a field's TOML value. A field holds a list of values, so
// [] clears any field; a single value must be a real one.
func convert(f meta.Field, v any) ([]string, error) {
	if arr, ok := v.([]any); ok {
		if len(arr) == 0 {
			return []string{}, nil
		}
		if !f.Multi() {
			return nil, errors.New("holds one value, not a list; [] clears it")
		}
		out := make([]string, 0, len(arr))
		for _, x := range arr {
			s, ok := x.(string)
			if !ok || s == "" {
				return nil, errors.New("want a list of non-empty strings")
			}
			out = append(out, s)
		}
		return out, nil
	}
	switch {
	case f.Multi():
		return nil, errors.New("want a list of strings, or [] to clear")
	case f.Type == meta.Int && f.Zero:
		x, ok := v.(int64)
		if !ok || x < 0 {
			return nil, errors.New("want a number, or [] to clear")
		}
		return []string{strconv.FormatInt(x, 10)}, nil
	case f.Type == meta.Int:
		x, ok := v.(int64)
		if !ok || x <= 0 {
			return nil, errors.New("want a positive number, or [] to clear")
		}
		return []string{strconv.FormatInt(x, 10)}, nil
	case f.Type == meta.Bool:
		if x, ok := v.(bool); ok && x {
			return []string{"1"}, nil
		}
		return nil, errors.New("want true, or [] to clear")
	case f.Type == meta.Date:
		switch x := v.(type) {
		case string:
			if dateRe.MatchString(x) {
				return []string{x}, nil
			}
		case toml.LocalDate:
			return []string{x.String()}, nil
		case int64:
			if s := strconv.FormatInt(x, 10); dateRe.MatchString(s) {
				return []string{s}, nil
			}
		}
		return nil, errors.New(`want a date as "YYYY", "YYYY-MM", or "YYYY-MM-DD", or [] to clear`)
	default:
		s, ok := v.(string)
		if !ok || s == "" {
			return nil, errors.New("want a non-empty string, or [] to clear")
		}
		if f.Name != "lyrics" && strings.ContainsAny(s, "\n\r") {
			return nil, errors.New("must be one line")
		}
		return []string{s}, nil
	}
}
