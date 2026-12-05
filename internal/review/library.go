package review

import (
	"fmt"
	"strings"
)

// Library is the screen over many albums that mirror and fix show: a line
// for each album with work, the albums' problems, the steps, and how many
// albums are up to date. With Options.All, each album's own screen
// replaces its line.
type Library struct {
	// Header names the command, From the library root, and To where it
	// goes, From when it stays.
	Header   string
	From, To string
	Lines    []string
	// Albums are the albums with work or errors, in order.
	Albums []LibraryAlbum
	// Warnings do not stop anything.
	Warnings []string
	Steps    []Step
	// UpToDate counts the albums with nothing to do.
	UpToDate int
}

// LibraryAlbum is one album's line, or its screen when it is the only
// album to change.
type LibraryAlbum struct {
	Name string
	// Summary counts its work: "encode 12, move 1".
	Summary string
	// Errors leave the album out; the others go on.
	Errors []string
	Screen *Album
}

// RenderLibrary writes the library screen, ending with its summary.
func RenderLibrary(b *strings.Builder, l *Library, o Options) {
	if l.Header != "" {
		b.WriteString(l.Header + "\n")
	}
	if l.From == l.To {
		fmt.Fprintf(b, "%s/\n", l.From)
	} else {
		fmt.Fprintf(b, "%s/ -> %s/\n", l.From, l.To)
	}
	for _, line := range l.Lines {
		b.WriteString(line + "\n")
	}
	b.WriteString("\n")

	skipped := 0
	for _, a := range l.Albums {
		if len(a.Errors) > 0 {
			skipped++
		}
		for _, e := range a.Errors {
			b.WriteString(o.paint(red, "error: "+a.Name+": "+e) + "\n")
		}
	}
	for _, w := range l.Warnings {
		b.WriteString(o.Warning(w) + "\n")
	}
	if skipped+len(l.Warnings) > 0 {
		b.WriteString("\n")
	}

	// One album to change shows its own screen, as many do with All.
	one := len(l.Albums)-skipped == 1
	if o.All || one {
		for _, a := range l.Albums {
			if a.Screen != nil && len(a.Errors) == 0 {
				Render(b, a.Screen, o)
				b.WriteString("\n")
			}
		}
	} else if len(l.Albums) > skipped {
		b.WriteString(o.paint(bold, "ALBUMS") + "\n")
		for _, a := range l.Albums {
			if len(a.Errors) == 0 {
				fmt.Fprintf(b, "  %s: %s\n", a.Name, a.Summary)
			}
		}
		b.WriteString("\n")
	}

	if len(l.Steps) > 0 && !one {
		b.WriteString(o.paint(bold, "STEPS") + "\n")
		for _, st := range l.Steps {
			fmt.Fprintf(b, "  %-7s  %s\n", st.Phase, st.Action)
		}
		b.WriteString("\n")
	}

	parts := []string{plural(len(l.Albums)-skipped, "album to change", "albums to change"), fmt.Sprintf("%d up to date", l.UpToDate)}
	if skipped > 0 {
		parts = append(parts, fmt.Sprintf("%d skipped", skipped))
	}
	b.WriteString(strings.Join(parts, ", ") + "\n")
}
