package intent

import (
	"regexp"
	"slices"
	"strings"

	"github.com/belak/turnip/internal/meta"
)

// Edits are small changes to an existing turnip.toml, made in its text so
// everything else in it, comments included, stays as the user wrote it.
type Edits struct {
	// Release, when set, replaces mb_release.
	Release *string
	// Fields lists the fields in tags.fields, for the order of added
	// lines.
	Fields []string
	// Album holds lines to add under [album], which is added when missing.
	Album meta.Layer
	// Tables holds lines to add to [track] tables; a table that does not
	// exist is added at the end with its comment.
	Tables []Table
	// Rekey renames tables, and points their comment at the new file name
	// when it named the old one.
	Rekey []Rekey
}

// Rekey renames one [track] table. Each heading is renamed at most once,
// so two tables can trade keys.
type Rekey struct {
	Old, New         string
	OldName, NewName string
}

// Empty reports whether the edits change nothing.
func (e Edits) Empty() bool {
	return e.Release == nil && len(e.Album) == 0 && len(e.Tables) == 0 && len(e.Rekey) == 0
}

var (
	releaseLineRe = regexp.MustCompile(`^\s*mb_release\s*=`)
	albumRe       = regexp.MustCompile(`^\[\s*album\s*\](\s*#.*)?$`)
)

// Edit applies edits to a turnip.toml's text.
func Edit(text []byte, e Edits) []byte {
	lines := strings.SplitAfter(string(text), "\n")
	if len(lines) > 0 && lines[len(lines)-1] == "" {
		lines = lines[:len(lines)-1]
	}
	if n := len(lines); n > 0 && !strings.HasSuffix(lines[n-1], "\n") {
		lines[n-1] += "\n"
	}

	if e.Release != nil {
		for i, l := range lines {
			if releaseLineRe.MatchString(l) && !inSection(lines, i) {
				lines[i] = keyRelease + " = " + quote(*e.Release) + "\n"
				break
			}
		}
	}
	rekey := map[string]Rekey{}
	for _, r := range e.Rekey {
		rekey[r.Old] = r
	}
	for i, l := range lines {
		m := headingRe.FindStringSubmatch(strings.TrimRight(l, "\n"))
		if m == nil {
			continue
		}
		r, ok := rekey[unquoteKey(m[1])]
		if !ok {
			continue
		}
		comment := strings.TrimSpace(m[2])
		if comment == r.OldName {
			comment = r.NewName
		} else if r.New == r.Old {
			continue
		}
		lines[i] = heading(r.New, comment) + "\n"
	}
	if len(e.Album) > 0 {
		lines = addLines(lines, "[album]", "[album]", e.Fields, e.Album)
	}
	for _, t := range e.Tables {
		lines = addLines(lines, "[track."+t.Key+"]", heading(t.Key, t.Comment), e.Fields, t.Set)
	}
	return []byte(strings.Join(lines, ""))
}

// inSection reports whether line i is inside a table.
func inSection(lines []string, i int) bool {
	for _, l := range lines[:i] {
		if sectionKey(l) != "" {
			return true
		}
	}
	return false
}

// addLines adds a layer's lines at the end of the section named sec,
// adding the section, under head, when it is missing: [album] before the
// first table, a track table at the end.
func addLines(lines []string, sec, head string, fields []string, l meta.Layer) []string {
	var b strings.Builder
	writeLayer(&b, fields, l)
	add := strings.SplitAfter(b.String(), "\n")
	add = add[:len(add)-1]

	start, end := -1, len(lines)
	multi := false
	for i, line := range lines {
		if multiDelims(line)%2 == 1 {
			multi = !multi
			continue
		}
		if multi {
			continue
		}
		s := sectionKey(line)
		switch {
		case s == "":
		case start >= 0:
			end = i
		case s == sec:
			start = i
		}
		if start >= 0 && end < len(lines) {
			break
		}
	}
	if start < 0 {
		block := append([]string{"\n", head + "\n"}, add...)
		if sec == "[album]" {
			for i, line := range lines {
				if sectionKey(line) != "" {
					return slices.Insert(lines, i, append(block[1:], "\n")...)
				}
			}
		}
		if len(lines) > 0 && strings.TrimSpace(lines[len(lines)-1]) == "" {
			block = block[1:]
		}
		return append(lines, block...)
	}
	// After the section's last non-blank line.
	at := end
	for at > start+1 && strings.TrimSpace(lines[at-1]) == "" {
		at--
	}
	return slices.Insert(lines, at, add...)
}

// multiDelims counts the multi-line string delimiters on a line.
func multiDelims(line string) int {
	return strings.Count(line, `"""`) + strings.Count(line, `'''`)
}

// sectionKey names the section a heading line opens, with the track key
// unquoted ("[track.KEY]"), or "" for any other line.
func sectionKey(line string) string {
	t := strings.TrimSpace(line)
	if albumRe.MatchString(t) {
		return "[album]"
	}
	if m := headingRe.FindStringSubmatch(t); m != nil {
		return "[track." + unquoteKey(m[1]) + "]"
	}
	if strings.HasPrefix(t, "[") {
		return t
	}
	return ""
}
