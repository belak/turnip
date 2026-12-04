package cli

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"

	"github.com/belak/turnip/internal/crash"
	"github.com/belak/turnip/internal/intent"
	"github.com/belak/turnip/internal/review"
)

// reviewLoop shows a change screen and asks until it is applied or quit.
// plan returns the current plan's screen, whose errors stop the apply,
// and whether applying it changes anything. replan takes the text saved
// in the editor; an editProblems from it reopens the editor with the
// problems on top. A loop without proposed has no editor. choose reopens
// the release prompt and plans again; it is offered while canChoose
// reports true.
type reviewLoop struct {
	plan      func() (screen *review.Album, changes bool)
	proposed  func() []byte
	replan    func(ctx context.Context, text []byte) error
	choose    func(ctx context.Context) error
	canChoose func() bool
	apply     func(ctx context.Context) error
	// editFile is the editor's file, kept when the user quits.
	editFile string
}

// show prints the screen, with every field when all is set.
func (a *app) show(s *review.Album, all bool) {
	var b strings.Builder
	review.Render(&b, s, review.Options{All: all, Color: a.color})
	fmt.Fprint(a.stdout, b.String())
}

// runReview drives the loop: a plan with nothing to do is up to date,
// -n shows and stops, without a terminal nothing is applied, and on one
// the user picks apply, edit, release, quit (errQuit), or show all.
func (a *app) runReview(ctx context.Context, l *reviewLoop, dryRun bool) error {
	if s, changes := l.plan(); !changes && len(s.Errors) == 0 {
		fmt.Fprintf(a.stdout, "%s: up to date\n", s.From)
		for _, w := range s.Warnings {
			fmt.Fprintln(a.stdout, review.Options{Color: a.color}.Warning(w))
		}
		return nil
	}
	defer func() {
		if l.editFile != "" && ctx.Err() == nil {
			_ = os.Remove(l.editFile)
		}
	}()
	all := false
	for {
		s, changes := l.plan()
		hasErrors := len(s.Errors) > 0
		a.show(s, all)
		switch {
		case hasErrors && (dryRun || !a.tty):
			return errShown
		case dryRun && changes:
			return errPending
		case dryRun:
			return nil
		case !a.tty:
			return failureErr(errors.New("approving a change needs a terminal; use -n to preview"))
		}
		var choices []choice
		if !hasErrors {
			choices = append(choices, choice{"a", "apply"})
		}
		if l.proposed != nil {
			choices = append(choices, choice{"e", "edit"})
		}
		if l.choose != nil && l.canChoose() {
			choices = append(choices, choice{"r", "release"})
		}
		choices = append(choices, choice{"q", "quit"}, choice{"v", "show all"})
		switch a.ask(ctx, choices) {
		case "r":
			if err := l.choose(ctx); err != nil {
				return err
			}
		case "a":
			if err := l.apply(ctx); err != nil {
				return failureErr(err)
			}
			return nil
		case "e":
			changed, err := a.edit(ctx, l)
			if err != nil {
				return err
			}
			if !changed {
				fmt.Fprintln(a.stderr, "no changes")
			}
		case "v":
			all = !all
		default:
			if l.editFile != "" {
				fmt.Fprintf(a.stderr, "nothing written; your edits are in %s\n", l.editFile)
				l.editFile = ""
				return errQuit
			}
			fmt.Fprintln(a.stderr, "nothing written")
			return errQuit
		}
	}
}

// editProblems are what is wrong with the text saved in the editor, which
// reopens with them on top.
type editProblems []string

func (e editProblems) Error() string { return strings.Join(e, "; ") }

// edit opens the proposed turnip.toml in $EDITOR and re-plans from what
// is saved, reopening the editor on errors. It reports false when the
// text came back unchanged.
func (a *app) edit(ctx context.Context, l *reviewLoop) (bool, error) {
	if l.editFile == "" {
		f, err := os.CreateTemp("", "turnip-*.toml")
		if err != nil {
			return false, err
		}
		l.editFile = f.Name()
		_ = f.Close()
	}
	orig := l.proposed()
	text := orig
	for {
		out, err := a.runEditor(ctx, l.editFile, text)
		if err != nil {
			return false, err
		}
		crash.Point(crash.EditorClosed)
		if ctx.Err() != nil {
			return false, ctx.Err()
		}
		out = intent.StripErrors(out)
		// Saved as it was opened: nothing to plan, even when the text
		// still has the errors it was reopened with.
		if bytes.Equal(out, intent.StripErrors(orig)) || bytes.Equal(out, intent.StripErrors(text)) {
			return false, nil
		}
		err = l.replan(ctx, out)
		if problems, ok := errors.AsType[editProblems](err); ok {
			for _, p := range problems {
				a.warn("%s", p)
			}
			text = intent.WithErrors(out, problems)
			continue
		}
		if err != nil {
			return false, err
		}
		return true, nil
	}
}

// runEditor writes text to file, runs $EDITOR on it, and reads it back.
func (a *app) runEditor(ctx context.Context, file string, text []byte) ([]byte, error) {
	if err := os.WriteFile(file, text, 0o600); err != nil {
		return nil, err
	}
	editor := os.Getenv("EDITOR")
	if editor == "" {
		editor = "vi"
	}
	// Not tied to ctx: an editor is left to exit on its own.
	cmd := exec.Command("sh", "-c", editor+` "$@"`, editor, file)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = a.editorIn, a.editorOut, a.stderr
	if err := cmd.Run(); err != nil {
		if ctx.Err() != nil {
			return text, nil
		}
		return nil, fmt.Errorf("editor %s: %w; nothing changed", editor, err)
	}
	return os.ReadFile(file)
}
