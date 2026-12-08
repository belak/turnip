package cli

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"slices"
	"strings"

	"github.com/peterbourgon/ff/v4"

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
	plan func() (screen *review.Album, changes bool)
	// view, when set, replaces plan with another screen, such as mirror's
	// over the library.
	view     func() (s screen, changes bool)
	proposed func() []byte
	// hints, when set, are shown under proposed's tables in the editor,
	// and removed from what is saved (intent.WithHints).
	hints func() []intent.RefTable
	// current, when set and not nil, is the text a save must differ from
	// to plan again, in place of proposed: proposed may add to it.
	current   func() []byte
	replan    func(ctx context.Context, text []byte) error
	choose    func(ctx context.Context) error
	canChoose func() bool
	apply     func(ctx context.Context) error
	// editFile is the editor's file, kept when the user quits.
	editFile string
}

// describedFlag adds a flag whose usage says what its default means, which
// ff would otherwise print as "(default: 0)".
func describedFlag(fs *ff.FlagSet, cfg ff.FlagConfig) {
	cfg.NoDefault = true
	if _, err := fs.AddFlag(cfg); err != nil {
		panic(err)
	}
}

// approval is -n and -y, which every command with a change screen takes.
type approval struct{ dryRun, yes bool }

func (o *approval) approvalFlags(fs *ff.FlagSet) {
	fs.BoolVar(&o.dryRun, 'n', "dry-run", "show the change screen and stop; exit 3 when there are changes")
	fs.BoolVar(&o.yes, 'y', "yes", "apply without asking, on a terminal or not")
}

// screen is what the review loop shows.
type screen interface {
	render(b *strings.Builder, o review.Options)
	// problems are the errors that stop the apply and the warnings that
	// do not.
	problems() (errors, warnings []string)
	// place names what is up to date when there is nothing to do.
	place() string
}

type albumScreen struct{ *review.Album }

func (s albumScreen) render(b *strings.Builder, o review.Options) { review.Render(b, s.Album, o) }
func (s albumScreen) problems() ([]string, []string)              { return s.Errors, s.Warnings }
func (s albumScreen) place() string                               { return s.From }

// libraryScreen is the screen over many albums. at names what is up to
// date, and left says what an album with errors is ("not synced").
type libraryScreen struct {
	lib      *review.Library
	at, left string
}

func (s libraryScreen) render(b *strings.Builder, o review.Options) {
	review.RenderLibrary(b, s.lib, o)
}

// problems has no errors: an album's leave it out, and are warnings when
// nothing else is to be done.
func (s libraryScreen) problems() ([]string, []string) {
	warnings := slices.Clone(s.lib.Warnings)
	for _, a := range s.lib.Albums {
		for _, e := range a.Errors {
			warnings = append(warnings, a.Name+": "+e+"; "+s.left)
		}
	}
	return nil, warnings
}

func (s libraryScreen) place() string { return s.at }

func (l *reviewLoop) screen() (screen, bool) {
	if l.view != nil {
		return l.view()
	}
	s, changes := l.plan()
	return albumScreen{s}, changes
}

// show prints the screen, with every field when all is set.
func (a *app) show(s screen, all bool) {
	var b strings.Builder
	s.render(&b, review.Options{All: all, Color: a.color})
	fmt.Fprint(a.stdout, b.String())
}

// runReview drives the loop: a plan with nothing to do is up to date,
// -n shows and stops, without a terminal nothing is applied, and on one
// the user picks apply, edit, release, quit (errQuit), or show all.
func (a *app) runReview(ctx context.Context, l *reviewLoop, ap approval) error {
	if s, changes := l.screen(); !changes {
		if errs, warnings := s.problems(); len(errs) == 0 {
			fmt.Fprintf(a.stdout, "%s: up to date\n", s.place())
			for _, w := range warnings {
				fmt.Fprintln(a.stdout, review.Options{Color: a.color}.Warning(w))
			}
			return nil
		}
	}
	defer func() {
		if l.editFile != "" && ctx.Err() == nil {
			_ = os.Remove(l.editFile)
		}
	}()
	all := false
	for {
		s, changes := l.screen()
		errs, _ := s.problems()
		hasErrors := len(errs) > 0
		a.show(s, all)
		switch {
		case hasErrors && (ap.dryRun || !a.tty || ap.yes):
			return errShown
		case ap.dryRun && changes:
			return errPending
		case ap.dryRun:
			return nil
		case ap.yes:
			if err := l.apply(ctx); err != nil {
				return failureErr(err)
			}
			return nil
		case !a.tty:
			return failureErr(errors.New("approving a change needs a terminal; use -n to preview, or -y to apply"))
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
	base := orig
	if l.current != nil {
		if c := l.current(); c != nil {
			base = c
		}
	}
	shown := func(text []byte) []byte {
		if l.hints == nil {
			return text
		}
		return intent.WithHints(text, l.hints())
	}
	text := orig
	for {
		out, err := a.runEditor(ctx, l.editFile, shown(text))
		if err != nil {
			return false, err
		}
		crash.Point(crash.EditorClosed)
		if ctx.Err() != nil {
			return false, ctx.Err()
		}
		out = intent.StripErrors(intent.StripHints(out))
		// Saved as the file already was, or as it was reopened with
		// errors: nothing to plan. Saved as first opened, with tables
		// proposed added, plans again to keep them.
		reopened := !bytes.Equal(text, orig)
		if bytes.Equal(out, intent.StripErrors(base)) || (reopened && bytes.Equal(out, intent.StripErrors(text))) {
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
