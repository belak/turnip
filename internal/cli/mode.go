package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strings"

	"github.com/peterbourgon/ff/v4"
)

// mode is a writing command's execution mode.
type mode uint8

const (
	interactive mode = iota
	dryRun
	applyMode
)

// modeFlags adds --dry-run and --apply to a flag set.
type modeFlags struct {
	dryRun bool
	apply  bool
}

func (m *modeFlags) register(fs *ff.FlagSet) {
	fs.BoolVar(&m.dryRun, 0, "dry-run", "show the proposal and change nothing")
	fs.BoolVar(&m.apply, 0, "apply", "apply resolvable work without asking; decisions are skipped")
}

// resolve picks the mode: the flags are exclusive, and with neither a
// terminal is required.
func (a *app) resolve(m modeFlags) (mode, error) {
	switch {
	case m.dryRun && m.apply:
		return 0, usageErr(errors.New("--dry-run and --apply are mutually exclusive"))
	case m.dryRun:
		return dryRun, nil
	case m.apply:
		return applyMode, nil
	case !a.tty:
		return 0, usageErr(errors.New("not a terminal; pass --dry-run to preview or --apply to apply"))
	default:
		return interactive, nil
	}
}

// choice is one answer to a prompt, chosen by its key.
type choice struct {
	key   string
	label string
}

// ask prompts on stderr and reads one line from stdin. An empty answer
// picks def; end of input picks def too.
func (a *app) ask(question string, choices []choice, def string) string {
	var opts []string
	for _, c := range choices {
		label := fmt.Sprintf("[%s]%s", c.key, strings.TrimPrefix(c.label, c.key))
		if c.key == def {
			label += " (default)"
		}
		opts = append(opts, label)
	}
	for {
		fmt.Fprintf(a.stderr, "%s %s: ", question, strings.Join(opts, " / "))
		line, err := a.readLine()
		if errors.Is(err, context.Canceled) {
			fmt.Fprintln(a.stderr)
			return def
		}
		answer := strings.ToLower(strings.TrimSpace(line))
		if answer == "" {
			if err != nil {
				fmt.Fprintln(a.stderr)
			}
			return def
		}
		for _, c := range choices {
			if answer == c.key || answer == strings.ToLower(c.label) {
				return c.key
			}
		}
		if err != nil {
			return def
		}
		fmt.Fprintf(a.stderr, "turnip: answer one of: %s\n", strings.Join(opts, ", "))
	}
}

// confirm asks a yes/no question that defaults to No.
func (a *app) confirm(question string) bool {
	return a.ask(question, []choice{{"y", "yes"}, {"n", "no"}}, "n") == "y"
}

type lineResult struct {
	line string
	err  error
}

// readLine reads one line from stdin, returning early with
// context.Canceled when the command's context is cancelled (Ctrl-C at a
// prompt). A goroutine reads one line per request, so nothing is read
// from stdin between prompts, while an editor owns the terminal. It
// lives until the process exits or stdin ends.
func (a *app) readLine() (string, error) {
	if a.eof {
		return "", io.EOF
	}
	if a.lines == nil {
		a.lines = make(chan lineResult, 1)
		a.wants = make(chan struct{})
		go func() {
			for range a.wants {
				line, err := a.stdin.ReadString('\n')
				a.lines <- lineResult{line, err}
				if err != nil {
					return
				}
			}
		}()
	}
	if !a.reading {
		a.wants <- struct{}{}
		a.reading = true
	}
	select {
	case r := <-a.lines:
		a.reading = false
		if r.err != nil {
			a.eof = true
		}
		return r.line, r.err
	case <-a.ctx.Done():
		return "", context.Canceled
	}
}

// prompt asks for a line of free text on stderr. It returns "" and false
// at end of input or when cancelled.
func (a *app) prompt(question string) (string, bool) {
	fmt.Fprintf(a.stderr, "%s ", question)
	line, err := a.readLine()
	if errors.Is(err, context.Canceled) {
		fmt.Fprintln(a.stderr)
		return "", false
	}
	line = strings.TrimSpace(line)
	if err != nil && line == "" {
		fmt.Fprintln(a.stderr)
		return "", false
	}
	return line, true
}
