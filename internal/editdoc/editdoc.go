// Package editdoc renders albums as the TOML document turnip edit opens,
// and reads the edited document back into each track's wanted values.
package editdoc

import (
	"bytes"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/pelletier/go-toml/v2"

	"github.com/belak/turnip/internal/meta"
)

// Album is one album as the document shows it.
type Album struct {
	// Path names the album; it is read-only.
	Path    string
	Release string
	Tracks  []Track
}

// Track is one track as the document shows it.
type Track struct {
	// File identifies the track; it is read-only.
	File string
	// Values are its effective stored values.
	Values meta.Values
	// MB are its MusicBrainz values, empty for a local album.
	MB meta.Values
	// Rip holds values the rip has that the library is about to lose, to
	// offer as commented-out lines during import.
	Rip meta.Values
}

// Result is one album as edited.
type Result struct {
	Release string
	// Want holds each track's wanted values, aligned with the album's
	// tracks: a field set on the track or the album, else the MusicBrainz
	// value. Fields the document does not show keep their values.
	Want []meta.Values
}

// Fields lists the fields the document shows: the editable ones, except
// lyrics, which are multi-line.
func Fields() []meta.Field {
	var out []meta.Field
	for _, f := range meta.Fields() {
		if f.Editable && f.Name != "lyrics" {
			out = append(out, f)
		}
	}
	return out
}

// Render writes the document for albums, with errs as comments at the top.
func Render(albums []Album, errs []string) string {
	return WithErrors(render(albums), errs)
}

// WithErrors puts errs as comments at the top of a document, replacing any
// errors already there.
func WithErrors(doc string, errs []string) string {
	var b strings.Builder
	for _, e := range errs {
		fmt.Fprintf(&b, "# error: %s\n", strings.ReplaceAll(e, "\n", " "))
	}
	if len(errs) > 0 {
		b.WriteString("# Fix the errors above and save again; the lines starting with \"# error:\" can stay.\n\n")
	}
	return b.String() + StripErrors(doc)
}

func render(albums []Album) string {
	var b strings.Builder
	n := "1 album"
	if len(albums) != 1 {
		n = fmt.Sprintf("%d albums", len(albums))
	}
	b.WriteString("# turnip edit — " + n + "\n")
	b.WriteString("# \"# MB:\" after a field is the MusicBrainz value it overrides.\n")
	b.WriteString("# Delete the field, or set it back, to drop the override.\n")
	b.WriteString("# Album fields apply to every track; tracks list only what varies.\n")
	b.WriteString("# release = \"\" makes an album local; a release ID or URL matches it.\n")
	for _, a := range albums {
		b.WriteString("\n[[album]]\n")
		renderAlbum(&b, a)
	}
	return b.String()
}

type line struct {
	// key is empty for a note: a comment on its own line.
	key, value, comment string
	// commented is a line offered as a comment, to uncomment.
	commented bool
}

func renderAlbum(b *strings.Builder, a Album) {
	lines := []line{
		{key: "path", value: quote(a.Path), comment: "read-only"},
		{key: "release", value: quote(a.Release)},
	}
	if a.Release == "" {
		lines[1].comment = "local"
	}
	shared := map[string]bool{}
	ripShared := map[string]bool{}
	for _, f := range Fields() {
		v, ok := common(a.Tracks, func(t Track) []string { return t.Values[f.Name] })
		if !ok {
			continue
		}
		shared[f.Name] = true
		override := slices.ContainsFunc(a.Tracks, func(t Track) bool { return !meta.Equal(t.Values[f.Name], t.MB[f.Name]) })
		shown := len(v) > 0 || override
		if shown {
			l := line{key: f.Name, value: value(f, v)}
			if override {
				l.comment = "MB: " + mbComment(f, a.Tracks)
			}
			lines = append(lines, l)
		}
		// A rip value goes on the album only when the tracks do not list
		// the field, so keeping it is not undone by a track line.
		if rip, ok := common(a.Tracks, func(t Track) []string { return t.Rip[f.Name] }); ok && len(rip) > 0 {
			ripShared[f.Name] = true
			lines = append(lines, ripLine(f, rip, shown))
		}
	}
	writeLines(b, lines)

	for _, t := range a.Tracks {
		b.WriteString("\n[[album.track]]\n")
		tl := []line{{key: "file", value: quote(t.File), comment: "read-only"}}
		for _, f := range Fields() {
			v := t.Values[f.Name]
			override := !meta.Equal(v, t.MB[f.Name])
			shown := !shared[f.Name] && (len(v) > 0 || override)
			if shown {
				l := line{key: f.Name, value: value(f, v)}
				if override {
					l.comment = "MB: " + mbValue(f, t.MB[f.Name])
				}
				tl = append(tl, l)
			}
			if rip := t.Rip[f.Name]; len(rip) > 0 && !ripShared[f.Name] {
				tl = append(tl, ripLine(f, rip, shown))
			}
		}
		writeLines(b, tl)
	}
}

// ripLine offers a rip value. When the table already has the field, the
// value goes in a note under that line, since uncommenting a second line
// for the same key would not parse.
func ripLine(f meta.Field, v []string, shown bool) line {
	if shown {
		return line{comment: "from the rip: " + value(f, v) + "; to keep it, replace the value above"}
	}
	return line{key: f.Name, value: value(f, v), comment: "from the rip; uncomment to keep", commented: true}
}

// common returns the value every track has for a field, and whether they
// agree.
func common(tracks []Track, get func(Track) []string) ([]string, bool) {
	if len(tracks) == 0 {
		return nil, false
	}
	v := get(tracks[0])
	for _, t := range tracks[1:] {
		if !meta.Equal(get(t), v) {
			return nil, false
		}
	}
	return v, true
}

func mbComment(f meta.Field, tracks []Track) string {
	v, ok := common(tracks, func(t Track) []string { return t.MB[f.Name] })
	if !ok {
		return "(varies)"
	}
	return mbValue(f, v)
}

func mbValue(f meta.Field, v []string) string {
	if len(v) == 0 {
		return "(none)"
	}
	return value(f, v)
}

func writeLines(b *strings.Builder, lines []line) {
	keyW, valW := 0, 0
	for _, l := range lines {
		keyW = max(keyW, len(l.key))
		valW = max(valW, min(utf8.RuneCountInString(l.value), 40))
	}
	for _, l := range lines {
		if l.key == "" {
			b.WriteString("# " + l.comment + "\n")
			continue
		}
		s := l.key + strings.Repeat(" ", keyW-len(l.key)) + " = " + l.value
		if l.commented {
			s = "# " + s
		}
		if l.comment != "" {
			col := keyW + 3 + valW
			if l.commented {
				col += 2
			}
			s += strings.Repeat(" ", max(0, col-utf8.RuneCountInString(s))) + "  # " + l.comment
		}
		b.WriteString(s + "\n")
	}
}

// value formats a field's value as TOML: integers and flags as such,
// multi-valued fields as arrays, and everything else as a string.
func value(f meta.Field, v []string) string {
	switch {
	case f.Multi():
		parts := make([]string, len(v))
		for i, s := range v {
			parts[i] = quote(s)
		}
		return "[" + strings.Join(parts, ", ") + "]"
	case len(v) == 0:
		return `""`
	case f.Type == meta.Int:
		if n, err := strconv.Atoi(v[0]); err == nil && n >= 0 {
			return strconv.Itoa(n)
		}
		return quote(v[0])
	case f.Type == meta.Bool:
		return strconv.FormatBool(meta.ParseBool(v[0]))
	default:
		return quote(v[0])
	}
}

// quote writes a TOML basic string.
func quote(s string) string {
	var b strings.Builder
	b.WriteByte('"')
	for _, r := range s {
		switch {
		case r == '"':
			b.WriteString(`\"`)
		case r == '\\':
			b.WriteString(`\\`)
		case r == '\n':
			b.WriteString(`\n`)
		case r == '\t':
			b.WriteString(`\t`)
		case r < 0x20 || r == 0x7f:
			fmt.Fprintf(&b, `\u%04X`, r)
		default:
			b.WriteRune(r)
		}
	}
	b.WriteByte('"')
	return b.String()
}

// Parse reads an edited document for albums, as Render wrote it. Errors
// are listed, one per problem.
func Parse(doc string, albums []Album) ([]Result, []string) {
	var raw map[string]any
	if err := toml.NewDecoder(bytes.NewReader([]byte(doc))).Decode(&raw); err != nil {
		var de *toml.DecodeError
		if errors.As(err, &de) {
			row, col := de.Position()
			return nil, []string{fmt.Sprintf("line %d, column %d: %s", row, col, de.Error())}
		}
		return nil, []string{err.Error()}
	}
	var errs []string
	fail := func(format string, args ...any) { errs = append(errs, fmt.Sprintf(format, args...)) }
	for k := range raw {
		if k != "album" {
			fail("unknown key %q", k)
		}
	}
	tables, ok := raw["album"].([]any)
	if !ok && raw["album"] != nil {
		fail("album must be [[album]] tables")
	}
	if len(tables) != len(albums) {
		fail("the document has %d albums, not %d; albums cannot be added or removed", len(tables), len(albums))
		return nil, errs
	}

	byName := map[string]meta.Field{}
	for _, f := range Fields() {
		byName[f.Name] = f
	}
	out := make([]Result, len(albums))
	for i, a := range albums {
		at, ok := tables[i].(map[string]any)
		if !ok {
			fail("album %d is not a table", i+1)
			continue
		}
		name := a.Path
		if p, _ := at["path"].(string); p != a.Path {
			fail("%s: path is read-only (album %d)", name, i+1)
			continue
		}
		res := Result{Release: a.Release}
		if r, ok := at["release"]; ok {
			s, isStr := r.(string)
			if !isStr {
				fail("%s: release must be a string", name)
			}
			res.Release = strings.TrimSpace(s)
		} else {
			res.Release = ""
		}

		albumVals := map[string][]string{}
		for k, v := range at {
			switch k {
			case "path", "release", "track":
				continue
			}
			f, ok := byName[k]
			if !ok {
				fail("%s: unknown field %q", name, k)
				continue
			}
			vals, err := convert(f, v)
			if err != nil {
				fail("%s: %s: %v", name, k, err)
				continue
			}
			albumVals[k] = vals
		}

		trackTables, _ := at["track"].([]any)
		byFile := map[string]map[string]any{}
		for _, tt := range trackTables {
			m, ok := tt.(map[string]any)
			if !ok {
				fail("%s: a track is not a table", name)
				continue
			}
			file, _ := m["file"].(string)
			if !slices.ContainsFunc(a.Tracks, func(t Track) bool { return t.File == file }) {
				fail("%s: no track %q; file is read-only and tracks cannot be added", name, file)
				continue
			}
			if _, dup := byFile[file]; dup {
				fail("%s: track %q is listed twice", name, file)
			}
			byFile[file] = m
		}

		for _, t := range a.Tracks {
			want := t.Values.Clone()
			for _, f := range Fields() {
				want.Set(f.Name, t.MB[f.Name]...)
				if v, ok := albumVals[f.Name]; ok {
					want.Set(f.Name, v...)
				}
			}
			m, ok := byFile[t.File]
			if !ok {
				fail("%s: track %q is missing; tracks cannot be removed", name, t.File)
			}
			for k, v := range m {
				if k == "file" {
					continue
				}
				f, ok := byName[k]
				if !ok {
					fail("%s: %s: unknown field %q", name, t.File, k)
					continue
				}
				vals, err := convert(f, v)
				if err != nil {
					fail("%s: %s: %s: %v", name, t.File, k, err)
					continue
				}
				want.Set(k, vals...)
			}
			res.Want = append(res.Want, want)
		}
		out[i] = res
	}
	if len(errs) > 0 {
		return nil, errs
	}
	return out, nil
}

// convert reads a field's TOML value into its stored strings.
func convert(f meta.Field, v any) ([]string, error) {
	if f.Multi() {
		arr, ok := v.([]any)
		if !ok {
			if s, ok := v.(string); ok {
				arr = []any{s}
			} else {
				return nil, errors.New("want an array of strings")
			}
		}
		var out []string
		for _, x := range arr {
			s, ok := x.(string)
			if !ok {
				return nil, errors.New("want an array of strings")
			}
			out = append(out, s)
		}
		return out, nil
	}
	switch f.Type {
	case meta.Int:
		switch x := v.(type) {
		case int64:
			if x < 0 {
				return nil, errors.New("must not be negative")
			}
			if x == 0 {
				return nil, nil
			}
			return []string{strconv.FormatInt(x, 10)}, nil
		case string:
			if x == "" {
				return nil, nil
			}
			if n, err := strconv.Atoi(x); err == nil && n >= 0 {
				return []string{strconv.Itoa(n)}, nil
			}
		}
		return nil, errors.New("want a number")
	case meta.Bool:
		switch x := v.(type) {
		case bool:
			if x {
				return []string{"1"}, nil
			}
			return nil, nil
		case string:
			if x == "" {
				return nil, nil
			}
		}
		return nil, errors.New("want true or false")
	default:
		switch x := v.(type) {
		case string:
			if strings.ContainsAny(x, "\n\r") {
				return nil, errors.New("must be one line")
			}
			if x == "" {
				return nil, nil
			}
			return []string{x}, nil
		case toml.LocalDate:
			return []string{x.String()}, nil
		case int64:
			if f.Type == meta.Date {
				return []string{strconv.FormatInt(x, 10)}, nil
			}
		}
		return nil, errors.New("want a string")
	}
}

// StripErrors removes the error comments Render put at the top, so a
// reopened document does not pile them up.
func StripErrors(doc string) string {
	lines := strings.SplitAfter(doc, "\n")
	i := 0
	for i < len(lines) && (strings.HasPrefix(lines[i], "# error: ") ||
		strings.HasPrefix(lines[i], "# Fix the errors above") || (i > 0 && strings.TrimSpace(lines[i]) == "" && strings.HasPrefix(lines[i-1], "# Fix the errors"))) {
		i++
	}
	return strings.Join(lines[i:], "")
}
