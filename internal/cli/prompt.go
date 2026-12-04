package cli

import (
	"bufio"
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
// cancelled.
func (a *app) ask(ctx context.Context, choices []choice) string {
	var opts []string
	for _, c := range choices {
		opts = append(opts, fmt.Sprintf("[%s] %s", c.key, c.label))
	}
	for {
		fmt.Fprintf(a.stderr, "%s: ", strings.Join(opts, "  "))
		line, err := a.stdin.readLine(ctx)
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

// lineReader reads stdin a line at a time for the prompts.
type lineReader struct {
	in    *bufio.Reader
	lines chan lineResult
	wants chan struct{}
	// reading is set while a line has been asked for and not yet
	// returned, as after a cancelled read; eof once stdin has ended.
	reading bool
	eof     bool
}

func newLineReader(in io.Reader) *lineReader {
	return &lineReader{in: bufio.NewReader(in)}
}

// readLine reads one line, returning early with context.Canceled when
// ctx is cancelled (Ctrl-C at a prompt). A goroutine reads one line per
// request, so nothing is read from stdin between prompts, while an editor
// owns the terminal. It lives until the process exits or stdin ends.
func (r *lineReader) readLine(ctx context.Context) (string, error) {
	if r.eof {
		return "", io.EOF
	}
	if r.lines == nil {
		r.lines = make(chan lineResult, 1)
		r.wants = make(chan struct{})
		go func() {
			for range r.wants {
				line, err := r.in.ReadString('\n')
				r.lines <- lineResult{line, err}
				if err != nil {
					return
				}
			}
		}()
	}
	if !r.reading {
		r.wants <- struct{}{}
		r.reading = true
	}
	select {
	case res := <-r.lines:
		r.reading = false
		if res.err != nil {
			r.eof = true
		}
		return res.line, res.err
	case <-ctx.Done():
		return "", errors.Join(context.Canceled, ctx.Err())
	}
}

// prompt asks for a line of free text on stderr. It returns false at end
// of input or when cancelled.
func (a *app) prompt(ctx context.Context, question string) (string, bool) {
	fmt.Fprintf(a.stderr, "%s ", question)
	line, err := a.stdin.readLine(ctx)
	line = strings.TrimSpace(line)
	if err != nil && line == "" {
		fmt.Fprintln(a.stderr)
		return "", false
	}
	return line, true
}
