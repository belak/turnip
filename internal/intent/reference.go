package intent

import (
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/pelletier/go-toml/v2/unstable"

	"github.com/belak/turnip/internal/meta"
)

// Reference block lines start with refPrefix. The block opens with
// refMarker, and StripReference removes it from there to the end.
const (
	refPrefix = "#="
	refMarker = "#= [turnip: removed on save]"
)

// RefTable is one table in the editor's reference block: [album] when Key
// is "", else a [track] table.
type RefTable struct {
	Key string
	// Label follows the heading: the album's directory, or the file's
	// name after fix.
	Label  string
	Fields []RefField
	// Also lists the fields the table could set that have no value.
	Also []string
}

// RefField is one field's value in the reference block. Name is a
// registry field, or path. and one.
type RefField struct {
	Name  string
	Value []string
	// Set is set when turnip.toml sets the field, and Base is then the
	// value without it (HasBase when that is known).
	Set     bool
	Base    []string
	HasBase bool
}

// Reference renders the block the editor appends to turnip.toml: what
// each field resolves to now, as lines to copy into the tables above.
func Reference(tables []RefTable) []byte {
	var b strings.Builder
	line := func(s string) {
		b.WriteString(strings.TrimRight(refPrefix+" "+s, " ") + "\n")
	}
	b.WriteString(refMarker + "\n")
	b.WriteString(refPrefix + "\n")
	line("Copy a line into the matching table above to override it. path.FIELD")
	line("(such as path.title) changes only what the field gives the path.")
	for _, t := range tables {
		line("")
		heading := "[album]"
		if t.Key != "" {
			heading = "[track." + quote(t.Key) + "]"
		}
		if l := oneLine(t.Label); l != "" {
			heading += "   # " + l
		}
		line(heading)
		keyW, valW := 0, 0
		vals := make([]string, len(t.Fields))
		for i, f := range t.Fields {
			vals[i] = "= " + refValue(f.Name, f.Value)
			if multi(f.Value) {
				vals[i] = refValue(f.Name, f.Value)
			}
			keyW = max(keyW, len(f.Name))
			valW = max(valW, utf8.RuneCountInString(vals[i]))
		}
		for i, f := range t.Fields {
			s := f.Name + strings.Repeat(" ", keyW-len(f.Name)) + " " + vals[i]
			if note := refNote(f); note != "" {
				s += strings.Repeat(" ", valW-utf8.RuneCountInString(vals[i])) + "   # " + note
			}
			line(s)
		}
		if len(t.Also) > 0 {
			line("also: " + strings.Join(t.Also, ", "))
		}
	}
	return []byte(b.String())
}

// refValue is a field's value as TOML, or how many lines a multi-line
// value has, in parentheses.
func refValue(name string, v []string) string {
	if multi(v) {
		n := strings.Count(strings.TrimRight(v[0], "\n"), "\n") + 1
		if n == 1 {
			return "(1 line)"
		}
		return "(" + strconv.Itoa(n) + " lines)"
	}
	f, _ := meta.Lookup(strings.TrimPrefix(name, "path."))
	return value(f, v)
}

// multi reports whether a value spans lines.
func multi(v []string) bool {
	return len(v) == 1 && strings.ContainsAny(v[0], "\n\r")
}

// refNote says a field is set above, and what it would be without it.
func refNote(f RefField) string {
	switch {
	case !f.Set:
		return ""
	case !f.HasBase || slices.Equal(f.Base, f.Value):
		return "set above"
	case len(f.Base) == 0:
		return "set above; MusicBrainz has none"
	default:
		return "set above; MusicBrainz " + refValue(f.Name, f.Base)
	}
}

// WithReference appends the reference block to text.
func WithReference(text, ref []byte) []byte {
	if len(ref) == 0 {
		return text
	}
	out := slices.Clone(text)
	if len(out) > 0 && !strings.HasSuffix(string(out), "\n") {
		out = append(out, '\n')
	}
	out = append(out, '\n')
	return append(out, ref...)
}

// StripReference removes the reference block WithReference added: its
// marker, the #= lines after it, and the blank line before it. Lines
// typed after the marker without #= are kept.
func StripReference(text []byte) []byte {
	lines := strings.SplitAfter(string(text), "\n")
	at := slices.IndexFunc(lines, func(l string) bool { return strings.TrimRight(l, " \t\r\n") == refMarker })
	if at < 0 {
		return text
	}
	before := lines[:at]
	if n := len(before); n > 0 && strings.TrimSpace(before[n-1]) == "" {
		before = before[:n-1]
	}
	var b strings.Builder
	for _, l := range before {
		b.WriteString(l)
	}
	for _, l := range lines[at+1:] {
		if !strings.HasPrefix(l, refPrefix) {
			b.WriteString(l)
		}
	}
	return []byte(b.String())
}

// Relabel sets the comment after each [track] heading whose key labels
// has to that label, replacing any comment there: the heading's comment
// is turnip's. Everything else is left as it is, and so is text that
// does not parse.
func Relabel(text []byte, labels map[string]string) []byte {
	type span struct {
		from, to int
		label    string
	}
	var spans []span
	var p unstable.Parser
	p.Reset(text)
	for p.NextExpression() {
		e := p.Expression()
		if e.Kind != unstable.Table {
			continue
		}
		var parts []string
		var last *unstable.Node
		for it := e.Key(); it.Next(); {
			last = it.Node()
			parts = append(parts, string(last.Data))
		}
		if len(parts) != 2 || parts[0] != keyTrack {
			continue
		}
		label, ok := labels[parts[1]]
		if !ok || last == nil {
			continue
		}
		from := int(last.Raw.Offset + last.Raw.Length)
		for from < len(text) && text[from] != ']' {
			from++
		}
		if from == len(text) {
			continue
		}
		from++
		to := from
		for to < len(text) && text[to] != '\n' && text[to] != '\r' {
			to++
		}
		spans = append(spans, span{from, to, label})
	}
	if p.Error() != nil {
		return text
	}
	out := slices.Clone(text)
	for i := len(spans) - 1; i >= 0; i-- {
		s := spans[i]
		c := ""
		if l := oneLine(s.label); l != "" {
			c = "   # " + l
		}
		out = slices.Concat(out[:s.from], []byte(c), out[s.to:])
	}
	return out
}
