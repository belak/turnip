package intent

import (
	"fmt"
	"slices"
	"strconv"
	"strings"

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
}

const releasedHeader = `# turnip: set a field to override MusicBrainz, for the album under [album]
# or for one track under its table; delete it to follow MusicBrainz again.
`

const localHeader = `# turnip: this file holds every tag value; delete a line to clear that tag.
`

// Released returns the document for a new turnip.toml on a released
// album: an empty [album] and an empty table for every audio, so the keys
// are there to fill in. comments name each file's track, aligned with
// files; files that share audio share a table.
func Released(release string, files []File, comments []string, fields []string) Doc {
	d := Doc{Release: release, Fields: fields, Album: meta.Layer{}}
	for _, g := range groups(files, comments) {
		d.Tables = append(d.Tables, Table{Key: g.key, Comment: g.comment, Set: meta.Layer{}})
	}
	return d
}

// Local returns the document for a new turnip.toml on a local album, from
// each file's current values (aligned with files): every editable field in
// fields that has a value. An album-level field equal on every track goes
// under [album]; any other goes under each track. Files that share audio
// get no table, so each keeps its own tags.
func Local(files []File, values []meta.Values, comments []string, fields []string) Doc {
	d := Doc{Fields: fields, Album: meta.Layer{}}
	table := map[int]int{}
	for _, g := range groups(files, comments) {
		if len(g.files) == 1 {
			table[g.files[0]] = len(d.Tables)
			d.Tables = append(d.Tables, Table{Key: g.key, Comment: g.comment, Set: meta.Layer{}})
		}
	}
	shared := Shared(fields, values)
	for _, f := range editable(fields) {
		if v, ok := shared[f.Name]; ok {
			if len(v) > 0 {
				d.Album[f.Name] = v
			}
			continue
		}
		for i, v := range values {
			if t, ok := table[i]; ok && len(v[f.Name]) > 0 {
				d.Tables[t].Set[f.Name] = slices.Clone(v[f.Name])
			}
		}
	}
	return d
}

// Shared returns the album-level editable fields in fields that hold the
// same values on every file (aligned with values), empty ones included:
// the fields a local album's turnip.toml sets under [album].
func Shared(fields []string, values []meta.Values) meta.Layer {
	out := meta.Layer{}
	if len(values) == 0 {
		return out
	}
	for _, f := range editable(fields) {
		same := !slices.ContainsFunc(values, func(v meta.Values) bool {
			return !slices.Equal(v[f.Name], values[0][f.Name])
		})
		if f.Album && same {
			out[f.Name] = slices.Clone(values[0][f.Name])
		}
	}
	return out
}

type group struct {
	key, comment string
	files        []int
}

// groups gathers files by audio, in file order.
func groups(files []File, comments []string) []group {
	var out []group
	at := map[string]int{}
	for i, f := range files {
		j, ok := at[f.AudioID]
		if !ok {
			at[f.AudioID] = len(out)
			out = append(out, group{key: f.AudioID, comment: comments[i], files: []int{i}})
			continue
		}
		out[j].files = append(out[j].files, i)
		out[j].comment += ", " + comments[i]
	}
	return out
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
	if d.Release == "" {
		b.WriteString(localHeader)
	} else {
		b.WriteString(releasedHeader)
	}
	b.WriteString(keyRelease + " = " + quote(d.Release) + "\n")
	if d.Gain != "" {
		b.WriteString(keyGain + " = " + quote(string(d.Gain)) + "\n")
	}
	if d.Art != "" {
		b.WriteString(keyArt + " = " + quote(string(d.Art)) + "\n")
	}
	b.WriteString("\n[album]\n")
	writeLayer(&b, d.Fields, d.Album)
	for _, t := range d.Tables {
		b.WriteString("\n" + heading(t.Key, t.Comment) + "\n")
		writeLayer(&b, d.Fields, t.Set)
	}
	return []byte(b.String())
}

// Labels name each file's track for its table's heading comment: "3.
// Title", or "1-3. Title" on a multi-disc album, from values aligned
// with files, falling back to the file name without a title.
func Labels(files []File, values []meta.Values) []string {
	discs := 0
	for _, v := range values {
		discs = max(discs, v.Int("disc"))
	}
	out := make([]string, len(values))
	for i, v := range values {
		label := v.Get("title")
		if label == "" {
			label = files[i].Name
		}
		if v.Has("number") {
			pos := strconv.Itoa(v.Int("number"))
			if discs > 1 {
				pos = strconv.Itoa(v.Int("disc")) + "-" + pos
			}
			label = pos + ". " + label
		}
		out[i] = label
	}
	return out
}

// RenderAlbum writes an [album] table as Render does, to paste into a
// turnip.toml.
func RenderAlbum(fields []string, l meta.Layer) []byte {
	var b strings.Builder
	b.WriteString("[album]\n")
	writeLayer(&b, fields, l)
	return []byte(b.String())
}

// RenderTable writes one [track] table as Render does, to paste into a
// turnip.toml.
func RenderTable(fields []string, t Table) []byte {
	var b strings.Builder
	b.WriteString(heading(t.Key, t.Comment) + "\n")
	writeLayer(&b, fields, t.Set)
	return []byte(b.String())
}

// appendHeader introduces the tables Append adds.
const appendHeader = "# files with no table; delete any you don't want\n"

// Append returns text with tables added at its end, under a comment:
// the editor's offer of a table for each file that has none. It leaves
// text alone when there are no tables.
func Append(text []byte, fields []string, tables []Table) []byte {
	if len(tables) == 0 {
		return text
	}
	var b strings.Builder
	b.Write(text)
	if len(text) > 0 && !strings.HasSuffix(string(text), "\n") {
		b.WriteString("\n")
	}
	b.WriteString("\n" + appendHeader)
	for i, t := range tables {
		if i > 0 {
			b.WriteString("\n")
		}
		b.Write(RenderTable(fields, t))
	}
	return []byte(b.String())
}

// heading is a [track] table's heading, with the file name after it.
func heading(key, comment string) string {
	h := "[track." + quote(key) + "]"
	if c := oneLine(comment); c != "" {
		h += "   # " + c
	}
	return h
}

// writeLayer writes a layer's editable fields in fields' order, keys
// aligned.
func writeLayer(b *strings.Builder, fields []string, l meta.Layer) {
	var set []meta.Field
	keyW := 0
	for _, f := range editable(fields) {
		if _, ok := l.Lookup(f.Name); ok {
			set = append(set, f)
			keyW = max(keyW, len(f.Name))
		}
	}
	for _, f := range set {
		b.WriteString(f.Name + strings.Repeat(" ", keyW-len(f.Name)) + " = " + value(f, l[f.Name]) + "\n")
	}
}

// value formats a field's value as TOML: integers and flags as such,
// multi-valued fields as lists, lyrics with line breaks as a multi-line
// string, and everything else as a string. No value is [].
func value(f meta.Field, v []string) string {
	switch {
	case len(v) == 0 || (f.Type == meta.Bool && !meta.ParseBool(v[0])):
		return "[]"
	case f.Multi():
		parts := make([]string, len(v))
		for i, s := range v {
			parts[i] = quote(s)
		}
		return "[" + strings.Join(parts, ", ") + "]"
	case f.Type == meta.Int:
		if n, err := strconv.Atoi(v[0]); err == nil && n >= 0 {
			return strconv.Itoa(n)
		}
		return quote(v[0])
	case f.Type == meta.Bool:
		return "true"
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
