package intent

import (
	"regexp"
	"strings"
)

var (
	// baseLineRe matches a commented base line: "# field = value", with
	// an optional "# MB: (none)" note.
	baseLineRe = regexp.MustCompile(`^#\s*([a-z_]+)\s*=\s*(.*?)(?:\s+# MB: \(none\))?$`)
	// noteRe matches an override's note at the end of a value line.
	noteRe  = regexp.MustCompile(`\s+# MB: .*$`)
	spaceRe = regexp.MustCompile(`\s+`)
)

// section returns the section a heading line opens, or "" when the line
// is not a heading.
func section(line string) string {
	if strings.TrimSpace(line) == "[album]" {
		return "[album]"
	}
	if m := headingRe.FindStringSubmatch(line); m != nil {
		return "[track." + m[1] + "]"
	}
	return ""
}

// baseLines returns the commented base lines of a turnip.toml by section
// and field.
func baseLines(text []byte) map[string]string {
	out := map[string]string{}
	sec := ""
	for _, line := range strings.Split(string(text), "\n") {
		if s := section(line); s != "" {
			sec = s
			continue
		}
		if sec == "" {
			continue
		}
		if m := baseLineRe.FindStringSubmatch(strings.TrimSpace(line)); m != nil {
			out[sec+"\x00"+m[1]] = m[2]
		}
	}
	return out
}

// StaleBase reports whether a commented base line in old shows a value
// other than the one in new, for the same section and field. Lines that
// either text lacks do not count, so a file whose commented lines were
// deleted is not stale.
func StaleBase(old, new []byte) bool {
	want := baseLines(new)
	for k, v := range baseLines(old) {
		if w, ok := want[k]; ok && w != v {
			return true
		}
	}
	return false
}

// OnlyBaseChanged reports whether new differs from old in nothing but the
// lines turnip writes as comments: the header, the commented base lines,
// the notes after values, and the file names after table headings. A
// rewrite that changes more than that is backed up first.
func OnlyBaseChanged(old, new []byte) bool {
	a, b := significant(old), significant(new)
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

// isHeader reports whether a line is one of turnip's header lines.
func isHeader(line string) bool {
	return strings.HasPrefix(line, "#") &&
		(strings.Contains(releasedHeader, line+"\n") || strings.Contains(localHeader, line+"\n"))
}

// significant returns a document's lines with turnip's own comments
// removed and whitespace collapsed.
func significant(text []byte) []string {
	var out []string
	for _, line := range strings.Split(string(text), "\n") {
		t := strings.TrimSpace(line)
		switch {
		case t == "", isHeader(t), baseLineRe.MatchString(t):
			continue
		}
		if s := section(t); s != "" {
			out = append(out, s)
			continue
		}
		t = noteRe.ReplaceAllString(t, "")
		out = append(out, spaceRe.ReplaceAllString(t, " "))
	}
	return out
}

const (
	errorPrefix = "# error: "
	errorFooter = "# Fix the errors above and save again; the lines starting with \"# error:\" can stay."
)

// WithErrors puts problems as comments at the top of a document, in place
// of any put there before.
func WithErrors(text []byte, problems []string) []byte {
	var b strings.Builder
	for _, p := range problems {
		b.WriteString(errorPrefix + strings.ReplaceAll(p, "\n", " ") + "\n")
	}
	if len(problems) > 0 {
		b.WriteString(errorFooter + "\n\n")
	}
	return append([]byte(b.String()), StripErrors(text)...)
}

// StripErrors removes the comments WithErrors added.
func StripErrors(text []byte) []byte {
	lines := strings.SplitAfter(string(text), "\n")
	i := 0
	for i < len(lines) && strings.HasPrefix(lines[i], errorPrefix) {
		i++
	}
	if i < len(lines) && strings.HasPrefix(lines[i], errorFooter) {
		i++
		if i < len(lines) && strings.TrimSpace(lines[i]) == "" {
			i++
		}
	}
	return []byte(strings.Join(lines[i:], ""))
}
