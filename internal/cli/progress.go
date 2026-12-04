package cli

import (
	"fmt"
	"io"
	"strings"
)

// progress shows an apply's steps on stderr, one line each, under a
// status column as systemd prints one: "[ .... ]" while a step runs,
// "[  OK  ]" once it is done, "[FAILED]" with the item it stopped at; with
// color, the label is grey and what it acted on bold. On
// a terminal the running step updates in place with its item; elsewhere
// only the finished lines are printed. Verbose adds a line for every
// item, as a log. A blank line sets the steps apart from the
// prompt before them and the results after. It is a retag.Progress.
type progress struct {
	w       io.Writer
	live    bool
	verbose bool
	color   bool
	// width is the terminal's, which the live line is cut to; 0 when
	// unknown.
	width int

	// started is set once a step has been shown.
	started       bool
	open          bool
	label, detail string
	items, n      int
	item          string
}

func (a *app) newProgress() *progress {
	return &progress{w: a.stderr, live: a.tty && !a.verbose, verbose: a.verbose, color: a.tty && a.color, width: a.width}
}

// withProgress runs an apply with a progress display, ending its last
// step OK, or FAILED when the apply fails.
func (a *app) withProgress(apply func(p *progress) error) error {
	p := a.newProgress()
	err := apply(p)
	p.end(err == nil)
	if p.started {
		fmt.Fprintln(p.w)
	}
	return err
}

func (p *progress) Step(label, detail string, items int) {
	p.end(true)
	if !p.started {
		fmt.Fprintln(p.w)
		p.started = true
	}
	p.open, p.label, p.detail, p.items, p.n, p.item = true, label, detail, items, 0, ""
	p.draw()
}

func (p *progress) Item(name string) {
	p.n++
	p.item = name
	if p.verbose {
		fmt.Fprintf(p.w, "  %s %d/%d %s\n", p.label, p.n, p.items, name)
	}
	p.draw()
}

// status is where the step is: its detail, or the item it is on.
func (p *progress) status() string {
	if p.n == 0 {
		return p.detail
	}
	return fmt.Sprintf("%d/%d  %s", p.n, p.items, p.item)
}

// labelWidth fits the longest label, "clean up".
const labelWidth = 8

// line lays out a step: its status in brackets (word, centered in six
// columns, painted color), its label in grey, and s in bold, two spaces
// apart. With cut set, s is cut so the line fits the terminal.
func (p *progress) line(word, color, s string, cut bool) string {
	status := fmt.Sprintf("%*s", (6+len(word))/2, word)
	status += strings.Repeat(" ", 6-len(status))
	pad := strings.Repeat(" ", labelWidth-len(p.label))
	if r := []rune(s); cut && p.width > 0 {
		room := p.width - 1 - len("[      ]    ") - labelWidth
		s = string(r[:max(0, min(len(r), room))])
	}
	if color != "" {
		status = strings.Replace(status, word, p.paint(color, word), 1)
	}
	return "[" + status + "]  " + p.paint("90", p.label) + pad + "  " + p.paint("1", s)
}

// draw rewrites the live line.
func (p *progress) draw() {
	if !p.live {
		return
	}
	fmt.Fprint(p.w, "\r\x1b[K"+p.line("....", "", p.status(), true))
}

// end finishes the step under way, if any: OK with its detail, or FAILED
// with the item it stopped at.
func (p *progress) end(ok bool) {
	if !p.open {
		return
	}
	p.open = false
	line := p.line("OK", "32", p.detail, false)
	if !ok {
		line = p.line("FAILED", "31", p.status(), false)
	}
	if p.live {
		fmt.Fprint(p.w, "\r\x1b[K")
	}
	fmt.Fprintln(p.w, line)
}

func (p *progress) paint(color, s string) string {
	if !p.color {
		return s
	}
	return "\x1b[" + color + "m" + s + "\x1b[0m"
}
