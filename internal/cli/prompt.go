package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
)

// choice is one answer to a prompt, chosen by its key.
type choice struct {
	key   string
	label string
}

// ask prints the choices as "[k] label" on stderr and reads one line from
// stdin until it names a choice. It returns "" at end of input or when
// cancelled; callers check ctx.Err() to tell a cancel, which must exit
// nonzero, from end of input.
func (a *app) ask(choices []choice) string {
	var opts []string
	for _, c := range choices {
		opts = append(opts, fmt.Sprintf("[%s] %s", c.key, c.label))
	}
	for {
		fmt.Fprintf(a.stderr, "%s: ", strings.Join(opts, "  "))
		line, err := a.readLine()
		answer := strings.ToLower(strings.TrimSpace(line))
		for _, c := range choices {
			if answer != "" && (answer == c.key || answer == c.label) {
				return c.key
			}
		}
		if err != nil {
			fmt.Fprintln(a.stderr)
			return ""
		}
		if answer != "" {
			fmt.Fprintf(a.stderr, "turnip: answer one of: %s\n", strings.Join(opts, ", "))
		}
	}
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
		return "", errors.Join(context.Canceled, a.ctx.Err())
	}
}

// prompt asks for a line of free text on stderr. It returns false at end
// of input or when cancelled.
func (a *app) prompt(question string) (string, bool) {
	fmt.Fprintf(a.stderr, "%s ", question)
	line, err := a.readLine()
	line = strings.TrimSpace(line)
	if err != nil && line == "" {
		fmt.Fprintln(a.stderr)
		return "", false
	}
	return line, true
}
