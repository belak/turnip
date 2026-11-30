package intent

import (
	"fmt"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/belak/turnip/internal/meta"
)

// Doc is a turnip.toml to write.
type Doc struct {
	// Release is the MusicBrainz release ID, or "" for a local album.
	Release string
	// Gain and Art are written when set.
	Gain Mode
	Art  Mode
	// Fields is tags.fields. Lines follow its order, and only its
	// editable fields are written.
	Fields []string
	// Album holds the values set under [album].
	Album meta.Layer
	// Base holds every track's release values, for the commented lines
	// under [album]. It is nil on a local album.
	Base []meta.Values
	// Tables are the [track] tables, in order.
	Tables []Table
}

// Table is one [track] table to write.
type Table struct {
	Key string
	// Comment names the file, after the heading.
	Comment string
	// Set holds the values set in the table.
	Set meta.Layer
	// Base is the release's values for the file's track, written as
	// commented lines. It is nil on a local album.
	Base meta.Values
}

const releasedHeader = `# turnip: edit a value to override MusicBrainz, delete the line to drop it.
# turnip rewrites this file on creation, refresh, and --release, and keeps
# overrides but not other comments. Change the release with tag --release.
`

const localHeader = `# turnip: this file holds every tag value; delete a line to clear that tag.
# turnip rewrites this file when it adds a track or changes the release, and
# keeps the values but not other comments.
`

// Released returns the document for a new turnip.toml on a released
// album: a table for every file, in order, with its track's release values
// (base, aligned with files) as commented lines and nothing set.
func Released(release string, files []File, base []meta.Values, fields []string) Doc {
	d := Doc{Release: release, Fields: fields, Album: meta.Layer{}, Base: base}
	for i, key := range Keys(files) {
		d.Tables = append(d.Tables, Table{Key: key, Comment: files[i].Name, Set: meta.Layer{}, Base: base[i]})
	}
	return d
}

// Local returns the document for a new turnip.toml on a local album, from
// each file's current values (aligned with files): every editable field in
// fields that has a value. An album-level field equal on every track goes
// under [album]; any other goes under each track.
func Local(files []File, values []meta.Values, fields []string) Doc {
	d := Doc{Fields: fields, Album: meta.Layer{}}
	for i, key := range Keys(files) {
		d.Tables = append(d.Tables, Table{Key: key, Comment: files[i].Name, Set: meta.Layer{}})
	}
	for _, f := range editable(fields) {
		shared := f.Album && len(values) > 0 && !slices.ContainsFunc(values, func(v meta.Values) bool {
			return !meta.Equal(v[f.Name], values[0][f.Name])
		})
		if shared {
			if v := values[0][f.Name]; len(v) > 0 {
				d.Album[f.Name] = slices.Clone(v)
			}
			continue
		}
		for i, v := range values {
			if len(v[f.Name]) > 0 {
				d.Tables[i].Set[f.Name] = slices.Clone(v[f.Name])
			}
		}
	}
	return d
}

func editable(fields []string) []meta.Field {
	var out []meta.Field
	for _, name := range fields {
		if f, ok := meta.Lookup(name); ok && f.Editable {
			out = append(out, f)
		}
	}
	return out
}

// Render writes the document as TOML.
func Render(d Doc) []byte {
	var b strings.Builder
	local := d.Release == ""
	if local {
		b.WriteString(localHeader)
	} else {
		b.WriteString(releasedHeader)
	}
	top := []line{{key: keyRelease, value: quote(d.Release)}}
	if d.Gain != "" {
		top = append(top, line{key: keyGain, value: quote(string(d.Gain))})
	}
	if d.Art != "" {
		top = append(top, line{key: keyArt, value: quote(string(d.Art))})
	}
	writeLines(&b, top)

	fields := editable(d.Fields)
	b.WriteString("\n[album]\n")
	var lines []line
	for _, f := range fields {
		if v, ok := d.Album.Lookup(f.Name); ok {
			l := line{key: f.Name, value: value(f, v)}
			if !local {
				l.note = "MB: " + commonNote(f, d.Base)
			}
			lines = append(lines, l)
			continue
		}
		if local || !f.Album {
			continue
		}
		if v, ok := common(f, d.Base); ok {
			lines = append(lines, baseLine(f, v))
		}
	}
	writeLines(&b, lines)

	for _, t := range d.Tables {
		heading := "[track." + quote(t.Key) + "]"
		if c := oneLine(t.Comment); c != "" {
			heading += "   # " + c
		}
		b.WriteString("\n" + heading + "\n")
		lines = lines[:0]
		for _, f := range fields {
			if v, ok := t.Set.Lookup(f.Name); ok {
				l := line{key: f.Name, value: value(f, v)}
				if !local {
					l.note = "MB: " + note(f, t.Base[f.Name])
				}
				lines = append(lines, l)
				continue
			}
			if !local && !f.Album {
				lines = append(lines, baseLine(f, t.Base[f.Name]))
			}
		}
		writeLines(&b, lines)
	}
	return []byte(b.String())
}

type line struct {
	key, value, note string
	// commented is a base value, written as a comment to uncomment.
	commented bool
}

func baseLine(f meta.Field, v []string) line {
	l := line{key: f.Name, value: value(f, v), commented: true}
	if strings.Contains(l.value, "\n") {
		l.value = quote(v[0])
	}
	if len(v) == 0 {
		l.note = "MB: (none)"
	}
	return l
}

// common returns the base value every track has for a field.
func common(f meta.Field, base []meta.Values) ([]string, bool) {
	if len(base) == 0 {
		return nil, false
	}
	v := base[0][f.Name]
	for _, b := range base[1:] {
		if !meta.Equal(b[f.Name], v) {
			return nil, false
		}
	}
	return v, true
}

func commonNote(f meta.Field, base []meta.Values) string {
	v, ok := common(f, base)
	if !ok {
		return "(varies)"
	}
	return note(f, v)
}

func note(f meta.Field, v []string) string {
	if len(v) == 0 {
		return "(none)"
	}
	return oneLine(value(f, v))
}

// writeLines writes lines with their keys aligned, and their notes aligned
// after the longest value of up to 40 characters.
func writeLines(b *strings.Builder, lines []line) {
	keyW := 0
	for _, l := range lines {
		keyW = max(keyW, len(l.key))
	}
	text := make([]string, len(lines))
	col := 0
	for i, l := range lines {
		s := l.key + strings.Repeat(" ", keyW-len(l.key)) + " = " + l.value
		if l.commented {
			s = "# " + s
		}
		text[i] = s
		if l.note != "" && !strings.Contains(s, "\n") {
			col = max(col, min(utf8.RuneCountInString(s), keyW+5+40))
		}
	}
	for i, l := range lines {
		s := text[i]
		if l.note != "" && !strings.Contains(s, "\n") {
			s += strings.Repeat(" ", max(0, col-utf8.RuneCountInString(s))) + "  # " + l.note
		}
		b.WriteString(s + "\n")
	}
}

// value formats a field's value as TOML: integers and flags as such,
// multi-valued fields as arrays, lyrics with line breaks as a multi-line
// string, and everything else as a string.
func value(f meta.Field, v []string) string {
	switch {
	case f.Multi():
		parts := make([]string, len(v))
		for i, s := range v {
			parts[i] = quote(s)
		}
		return "[" + strings.Join(parts, ", ") + "]"
	case f.Type == meta.Bool:
		return strconv.FormatBool(len(v) > 0 && meta.ParseBool(v[0]))
	case len(v) == 0:
		return `""`
	case f.Type == meta.Int:
		if n, err := strconv.Atoi(v[0]); err == nil && n >= 0 {
			return strconv.Itoa(n)
		}
		return quote(v[0])
	case strings.ContainsAny(v[0], "\n\r"):
		return multiline(v[0])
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
		case r == '\r':
			b.WriteString(`\r`)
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

// multiline writes a TOML multi-line basic string. The newline after the
// opening quotes is not part of the value.
func multiline(s string) string {
	var b strings.Builder
	b.WriteString(`"""` + "\n")
	for _, r := range s {
		switch {
		case r == '"':
			b.WriteString(`\"`)
		case r == '\\':
			b.WriteString(`\\`)
		case r == '\n', r == '\t':
			b.WriteRune(r)
		case r == '\r':
			b.WriteString(`\r`)
		case r < 0x20 || r == 0x7f:
			fmt.Fprintf(&b, `\u%04X`, r)
		default:
			b.WriteRune(r)
		}
	}
	b.WriteString(`"""`)
	return b.String()
}

// oneLine keeps a comment on its line.
func oneLine(s string) string {
	return strings.NewReplacer("\n", " ", "\r", " ").Replace(s)
}
