package cli

import (
	"fmt"
	"io"
)

// progress shows an apply's steps on stderr, one line each, under a
// status column as systemd prints one: "[ .... ]" while a step runs,
// "[  OK  ]" once it is done, "[FAILED]" with the item it stopped at. On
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

func (p *progress) line(mark, s string) string {
	return fmt.Sprintf("%s %-8s %s", mark, p.label, s)
}

// draw rewrites the live line.
func (p *progress) draw() {
	if !p.live {
		return
	}
	s := p.line("[ .... ]", p.status())
	if r := []rune(s); p.width > 0 && len(r) >= p.width {
		s = string(r[:p.width-1])
	}
	fmt.Fprint(p.w, "\r\x1b[K"+s)
}

// end finishes the step under way, if any: OK with its detail, or FAILED
// with the item it stopped at.
func (p *progress) end(ok bool) {
	if !p.open {
		return
	}
	p.open = false
	mark, s := "[  "+p.paint("32", "OK")+"  ]", p.detail
	if !ok {
		mark, s = "["+p.paint("31", "FAILED")+"]", p.status()
	}
	if p.live {
		fmt.Fprint(p.w, "\r\x1b[K")
	}
	fmt.Fprintln(p.w, p.line(mark, s))
}

func (p *progress) paint(color, s string) string {
	if !p.color {
		return s
	}
	return "\x1b[" + color + "m" + s + "\x1b[0m"
}
