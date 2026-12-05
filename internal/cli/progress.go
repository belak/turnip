package cli

import (
	"fmt"
	"io"
	"strings"
)

// progress shows an apply's steps on stderr, one line each, under a
// status column as systemd prints one: "[ .... ]" while a step runs,
// "[  OK  ]" once it is done, "[FAILED]" with the item it stopped at; with
// color, the phase is light grey and its action bold. On
// a terminal the running step updates in place with its item; elsewhere
// only the finished lines are printed. Verbose adds a line for every
// item, as a log. A blank line sets the steps apart from the
// prompt before them, unless nothing comes before them, and the results
// after. It is a retag.Progress.
type progress struct {
	w       io.Writer
	live    bool
	verbose bool
	color   bool
	// width is the terminal's, which the live line is cut to; 0 when
	// unknown.
	width int

	// started is set once a step has been shown, and first when nothing
	// was printed before the steps.
	started, first bool
	open           bool
	phase, detail  string
	items, n       int
	item           string
}

func (a *app) newProgress() *progress {
	return &progress{w: a.stderr, live: a.tty && !a.verbose, verbose: a.verbose, color: a.tty && a.color, width: a.width}
}

// withProgress runs an apply with a progress display, ending its last
// step OK, or FAILED when the apply fails.
func (a *app) withProgress(apply func(p *progress) error) error {
	return a.runProgress(a.newProgress(), apply)
}

// withFirstProgress is withProgress for the first thing a command
// prints, which needs no blank line above it.
func (a *app) withFirstProgress(apply func(p *progress) error) error {
	p := a.newProgress()
	p.first = true
	return a.runProgress(p, apply)
}

func (a *app) runProgress(p *progress, apply func(p *progress) error) error {
	err := apply(p)
	p.end(err == nil)
	if p.started {
		fmt.Fprintln(p.w)
	}
	return err
}

func (p *progress) Step(phase, detail string, items int) {
	p.end(true)
	if !p.started && !p.first {
		fmt.Fprintln(p.w)
	}
	p.started = true
	p.open, p.phase, p.detail, p.items, p.n, p.item = true, phase, detail, items, 0, ""
	p.draw()
}

func (p *progress) Item(name string) {
	p.n++
	p.item = name
	if p.verbose {
		fmt.Fprintf(p.w, "  %s %d/%d %s\n", p.phase, p.n, p.items, name)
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

// phaseWidth fits the longest phases, "measure" and "cleanup".
const phaseWidth = 7

// line lays out a step in three columns, two spaces apart: its status in
// brackets (word, centered in six columns, painted color), its phase in
// light grey, and its action s in bold. With cut set, s is cut so the
// line fits the terminal.
func (p *progress) line(word, color, s string, cut bool) string {
	status := fmt.Sprintf("%*s", (6+len(word))/2, word)
	status += strings.Repeat(" ", 6-len(status))
	pad := strings.Repeat(" ", phaseWidth-len(p.phase))
	if r := []rune(s); cut && p.width > 0 {
		room := p.width - 1 - len("[      ]    ") - phaseWidth
		s = string(r[:max(0, min(len(r), room))])
	}
	if color != "" {
		status = strings.Replace(status, word, p.paint(color, word), 1)
	}
	return "[" + status + "]  " + p.paint("37", p.phase) + pad + "  " + p.paint("1", s)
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
