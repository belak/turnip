package intent

import "strings"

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
