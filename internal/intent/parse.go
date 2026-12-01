package intent

import (
	"bufio"
	"bytes"
	"errors"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/pelletier/go-toml/v2"

	"github.com/belak/turnip/internal/mb"
	"github.com/belak/turnip/internal/meta"
)

// Top-level keys.
const (
	keyRelease = "mb_release"
	keyGain    = "gain"
	keyArt     = "art"
	keyAlbum   = "album"
	keyTrack   = "track"
)

// Parse reads a turnip.toml for an album's files. fields is tags.fields,
// the fields turnip writes; only editable fields in it may be set. Every
// problem the file has (section 3.5 of the spec) is returned in one
// *Error.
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
	in := &Intent{}

	for _, k := range slices.Sorted(maps.Keys(raw)) {
		switch k {
		case keyRelease, keyGain, keyArt, keyAlbum, keyTrack:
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

	if v, ok := raw[keyAlbum]; ok {
		t, isTable := v.(map[string]any)
		if !isTable {
			p.fail("album must be a table")
		}
		in.Album = p.layer("[album]", t)
	}

	headings := scanHeadings(data)
	if v, ok := raw[keyTrack]; ok {
		t, isTable := v.(map[string]any)
		if !isTable {
			p.fail("track must be a table of [track.\"<audio-id>\"] tables")
		}
		for _, key := range slices.Sorted(maps.Keys(t)) {
			e := Entry{Key: key, Comment: headings[key], File: -1}
			where := fmt.Sprintf("[track.%s]", quote(key))
			if e.Comment != "" {
				where += " (" + e.Comment + ")"
			}
			id, name, err := splitKey(key)
			if err != nil {
				p.fail("%s: %v", where, err)
				continue
			}
			e.AudioID, e.Name = id, name
			tt, isTable := t[key].(map[string]any)
			if !isTable {
				p.fail("%s must be a table", where)
				continue
			}
			e.Fields = p.layer(where, tt)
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

// ReleaseOf reads only the mb_release of a turnip.toml, reporting false
// when the text does not decode or has none.
func ReleaseOf(data []byte) (string, bool) {
	var raw struct {
		Release *string `toml:"mb_release"`
	}
	if err := toml.Unmarshal(data, &raw); err != nil || raw.Release == nil {
		return "", false
	}
	return *raw.Release, true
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

// match points each entry at the album file its key names.
func (p *parser) match(in *Intent, files []File) {
	byID := map[string][]int{}
	for i, f := range files {
		byID[f.AudioID] = append(byID[f.AudioID], i)
	}
	matchedBy := map[int]string{}
	for j := range in.Entries {
		e := &in.Entries[j]
		where := fmt.Sprintf("[track.%s]", quote(e.Key))
		cands := byID[e.AudioID]
		switch {
		case e.Name != "":
			for _, i := range cands {
				if files[i].Name == e.Name {
					e.File = i
				}
			}
		case len(cands) == 1:
			e.File = cands[0]
		case len(cands) > 1:
			var names, keys []string
			for _, i := range cands {
				names = append(names, files[i].Name)
				keys = append(keys, quote(e.AudioID+":"+files[i].Name))
			}
			p.fail("%s: %s share this audio; key their tables %s",
				where, strings.Join(names, " and "), strings.Join(keys, " and "))
			continue
		}
		if e.File < 0 {
			if len(e.Fields) > 0 {
				desc := e.Key
				if e.Comment != "" {
					desc += " (" + e.Comment + ")"
				}
				if e.Name != "" {
					p.fail("entry for audio %s matches no file; if the file was renamed, change its key, or run turnip rename again if one was interrupted", desc)
				} else {
					p.fail("entry for audio %s matches no file; was it re-ripped? Delete the entry or change its key", desc)
				}
			}
			continue
		}
		if other, dup := matchedBy[e.File]; dup {
			p.fail("[track.%s] and %s both match %s", quote(other), where, files[e.File].Name)
			continue
		}
		matchedBy[e.File] = e.Key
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

// headingRe matches a [track.KEY] heading and the comment after it.
var headingRe = regexp.MustCompile(`^\s*\[\s*track\s*\.\s*("(?:[^"\\]|\\.)*"|'[^']*'|[A-Za-z0-9_-]+)\s*\]\s*(?:#\s*(.*))?$`)

// scanHeadings returns the comment after each [track.KEY] heading, by
// key. TOML decoding drops comments, so the headings are read as lines.
func scanHeadings(data []byte) map[string]string {
	out := map[string]string{}
	sc := bufio.NewScanner(bytes.NewReader(data))
	sc.Buffer(nil, len(data)+1)
	for sc.Scan() {
		m := headingRe.FindStringSubmatch(sc.Text())
		if m == nil {
			continue
		}
		key := unquoteKey(m[1])
		out[key] = strings.TrimSpace(m[2])
	}
	return out
}

// unquoteKey reads a table key as written in a heading: bare, or a basic
// or literal string.
func unquoteKey(key string) string {
	if !strings.HasPrefix(key, `"`) && !strings.HasPrefix(key, `'`) {
		return key
	}
	var kv struct {
		K string `toml:"k"`
	}
	if err := toml.Unmarshal([]byte("k = "+key), &kv); err != nil {
		return key
	}
	return kv.K
}
