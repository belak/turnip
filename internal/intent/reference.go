package intent

import (
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/pelletier/go-toml/v2/unstable"

	"github.com/belak/turnip/internal/meta"
)

// hintPrefix starts every line WithHints adds. StripHints removes every
// line starting with it, outside a multi-line value.
const hintPrefix = "#="

// hintIntro opens the editor's text.
var hintIntro = []string{
	"turnip: #= lines show what each field resolves to now. Uncomment one",
	"(delete the \"#= \") to override it; path.FIELD, such as path.title,",
	"changes only what the field gives the path. Every #= line is removed",
	"when you save.",
	"",
}

// RefTable is one table's hints: [album] when Key is "", else a [track]
// table.
type RefTable struct {
	Key string
	// Label names where the table's files go: the album's directory, or
	// the file's name after fix.
	Label  string
	Fields []RefField
	// Also lists the fields the table could set that have no value.
	Also []string
}

// RefField is one field's value. Name is a registry field, or path. and
// one.
type RefField struct {
	Name  string
	Value []string
	// Set is set when turnip.toml sets the field, and Base is then the
	// value without it (HasBase when that is known).
	Set     bool
	Base    []string
	HasBase bool
}

// hint is a field's line, and the note after it.
type hint struct{ line, note string }

// hints are a table's lines: each field turnip.toml does not set, with its
// value, and each it sets to other than MusicBrainz's, with MusicBrainz's.
func (t RefTable) hints() []hint {
	var out []hint
	for _, f := range t.Fields {
		switch {
		case !f.Set:
			out = append(out, hint{line: refLine(f.Name, f.Value)})
		case f.HasBase && len(f.Base) > 0 && !slices.Equal(f.Base, f.Value):
			out = append(out, hint{line: refLine(f.Name, f.Base), note: "MusicBrainz"})
		}
	}
	return out
}

// lines writes a table's hints, aligned, each line starting with
// hintPrefix: where its files go, its fields, and what else it could set.
func (t RefTable) lines(b *strings.Builder) {
	if t.Key == "" && t.Label != "" {
		hintLine(b, "-> "+t.Label)
	}
	hs := t.hints()
	keyW, lineW := 0, 0
	for _, h := range hs {
		name, _, _ := strings.Cut(h.line, " ")
		keyW = max(keyW, len(name))
	}
	aligned := make([]string, len(hs))
	for i, h := range hs {
		name, rest, _ := strings.Cut(h.line, " ")
		aligned[i] = name + strings.Repeat(" ", keyW-len(name)) + " " + rest
		lineW = max(lineW, utf8.RuneCountInString(aligned[i]))
	}
	for i, h := range hs {
		s := aligned[i]
		if h.note != "" {
			s += strings.Repeat(" ", lineW-utf8.RuneCountInString(s)) + "   # " + h.note
		}
		hintLine(b, s)
	}
	if len(t.Also) > 0 {
		hintLine(b, "also: "+strings.Join(t.Also, ", "))
	}
}

func hintLine(b *strings.Builder, s string) {
	b.WriteString(strings.TrimRight(hintPrefix+" "+s, " ") + "\n")
}

// refLine is "name = value", or for a multi-line value, how many lines it
// has.
func refLine(name string, v []string) string {
	if len(v) == 1 && strings.ContainsAny(v[0], "\n\r") {
		n := strings.Count(strings.TrimRight(v[0], "\n"), "\n") + 1
		if n == 1 {
			return name + " (1 line)"
		}
		return name + " (" + strconv.Itoa(n) + " lines)"
	}
	f, _ := meta.Lookup(strings.TrimPrefix(name, "path."))
	return name + " = " + value(f, v)
}

// WithHints returns text for the editor: an introduction, each table's
// hints under its heading, and the hints of tables text lacks at its end,
// under their headings. StripHints(WithHints(text, tables)) is text when
// text has no #= lines of its own.
func WithHints(text []byte, tables []RefTable) []byte {
	var intro strings.Builder
	for _, l := range hintIntro {
		hintLine(&intro, l)
	}
	under := map[int]string{}
	found := map[string]bool{}
	byKey := map[string]RefTable{}
	for _, t := range tables {
		byKey[t.Key] = t
	}
	for _, h := range headings(text) {
		t, ok := byKey[h.key]
		if !ok || found[h.key] {
			continue
		}
		found[h.key] = true
		var b strings.Builder
		t.lines(&b)
		under[h.lineEnd] = b.String()
	}

	var out strings.Builder
	out.WriteString(intro.String())
	for i := 0; i < len(text); {
		end := i
		for end < len(text) && text[end] != '\n' {
			end++
		}
		out.Write(text[i:end])
		if end < len(text) {
			out.WriteByte('\n')
		}
		if s, ok := under[end]; ok {
			if end == len(text) {
				out.WriteByte('\n')
			}
			out.WriteString(s)
		}
		i = end + 1
	}

	var rest strings.Builder
	for _, t := range tables {
		if found[t.Key] {
			continue
		}
		hintLine(&rest, "")
		heading := "[album]"
		if t.Key != "" {
			heading = "[track." + quote(t.Key) + "]"
			if l := oneLine(t.Label); l != "" {
				heading += "   # " + l
			}
		}
		hintLine(&rest, heading)
		t.lines(&rest)
	}
	if rest.Len() > 0 {
		if out.Len() > 0 && !strings.HasSuffix(out.String(), "\n") {
			out.WriteByte('\n')
		}
		out.WriteString(rest.String())
	}
	return []byte(out.String())
}

// StripHints removes every line starting with #= that is not inside a
// multi-line value, such as lyrics. Text that does not parse loses every
// such line.
func StripHints(text []byte) []byte {
	inside := valueLines(text)
	var out strings.Builder
	for i := 0; i < len(text); {
		end := i
		for end < len(text) && text[end] != '\n' {
			end++
		}
		if end < len(text) {
			end++
		}
		if !strings.HasPrefix(string(text[i:end]), hintPrefix) || inside(i) {
			out.Write(text[i:end])
		}
		i = end
	}
	return []byte(out.String())
}

// valueLines reports whether a line starting at an offset is inside a
// value that spans lines, past the line its key is on.
func valueLines(text []byte) func(int) bool {
	type span struct{ from, to int }
	var spans []span
	var p unstable.Parser
	p.Reset(text)
	for p.NextExpression() {
		e := p.Expression()
		if e.Kind != unstable.KeyValue {
			continue
		}
		from, to := int(e.Raw.Offset), int(e.Raw.Offset+e.Raw.Length)
		for from < to && text[from] != '\n' {
			from++
		}
		if from < to {
			spans = append(spans, span{from + 1, to})
		}
	}
	return func(at int) bool {
		return slices.ContainsFunc(spans, func(s span) bool { return at >= s.from && at < s.to })
	}
}

// header is an [album] or [track] heading as found in text: its key (""
// for [album]), where its closing bracket ends, and where its line ends.
type header struct {
	key            string
	after, lineEnd int
}

// headings finds the [album] and [track] headings in text with go-toml's
// parser, so a line inside a string is never taken for one. Text that
// does not parse has none.
func headings(text []byte) []header {
	var out []header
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
		var key string
		switch {
		case len(parts) == 1 && parts[0] == keyAlbum:
		case len(parts) == 2 && parts[0] == keyTrack:
			key = parts[1]
		default:
			continue
		}
		after := int(last.Raw.Offset + last.Raw.Length)
		for after < len(text) && text[after] != ']' {
			after++
		}
		if after == len(text) {
			continue
		}
		after++
		end := after
		for end < len(text) && text[end] != '\n' && text[end] != '\r' {
			end++
		}
		lineEnd := end
		for lineEnd < len(text) && text[lineEnd] != '\n' {
			lineEnd++
		}
		out = append(out, header{key: key, after: after, lineEnd: lineEnd})
	}
	if p.Error() != nil {
		return nil
	}
	return out
}

// Relabel sets the comment after each [track] heading whose key labels
// has to that label, replacing any comment there: the heading's comment
// is turnip's. Everything else is left as it is, and so is text that
// does not parse.
func Relabel(text []byte, labels map[string]string) []byte {
	out := slices.Clone(text)
	hs := headings(text)
	for i := len(hs) - 1; i >= 0; i-- {
		h := hs[i]
		label, ok := labels[h.key]
		if h.key == "" || !ok {
			continue
		}
		end := h.after
		for end < len(text) && text[end] != '\n' && text[end] != '\r' {
			end++
		}
		c := ""
		if l := oneLine(label); l != "" {
			c = "   # " + l
		}
		out = slices.Concat(out[:h.after], []byte(c), out[end:])
	}
	return out
}
