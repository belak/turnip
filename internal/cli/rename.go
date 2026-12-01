package cli

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/peterbourgon/ff/v4"

	"github.com/belak/turnip/internal/meta"
	"github.com/belak/turnip/internal/paths"
	"github.com/belak/turnip/internal/rename"
	"github.com/belak/turnip/internal/review"
)

type renameOpts struct {
	root   string
	dryRun bool
}

func (a *app) renameCommand(parent *ff.FlagSet) *ff.Command {
	flags := ff.NewFlagSet("rename").SetParent(parent)
	var o renameOpts
	flags.StringVar(&o.root, 0, "root", "", "the library `root` (default paths.root)")
	flags.BoolVar(&o.dryRun, 'n', "dry-run", "show the change screen and stop; exit 3 when there are changes")
	return &ff.Command{
		Name:      "rename",
		Usage:     "turnip rename [--root R] [-n] DIR",
		ShortHelp: "rename an album's files and move it to its template path",
		LongHelp: "Renames the audio files to the track template and moves the album\n" +
			"directory to its template path under the root, from the tags as\n" +
			"they are. Other files travel with the directory. Nothing is ever\n" +
			"replaced: any conflict is an error before anything moves.",
		Flags: flags,
		Exec: func(ctx context.Context, args []string) error {
			if len(args) != 1 {
				return usageErr(errors.New("rename needs one DIR"))
			}
			return a.rename(ctx, args[0], o)
		},
	}
}

// root resolves --root, else paths.root.
func (s *session) root(flag string) (string, error) {
	path := flag
	if path == "" {
		path = s.cfg.Paths.Root
	}
	if path == "" {
		return "", usageErr(errors.New("no root: pass --root or set paths.root"))
	}
	abs, err := filepath.Abs(path)
	if err == nil {
		abs, err = filepath.EvalSymlinks(abs)
	}
	if err != nil {
		return "", usageErr(fmt.Errorf("root: %w", err))
	}
	if info, err := os.Stat(abs); err != nil || !info.IsDir() {
		return "", usageErr(fmt.Errorf("root: %s is not a directory", abs))
	}
	return abs, nil
}

// renamePlan plans an album's renames from values.
func (s *session) renamePlan(root string, values []meta.Values) (*rename.Plan, error) {
	r, err := paths.New(s.cfg.Paths)
	if err != nil {
		return nil, usageErr(err)
	}
	in := rename.Input{Album: s.album, Values: values, Root: root, Paths: r, Intent: s.disk}
	if in.Facts, err = rename.Gather(rename.Needs(in)); err != nil {
		return nil, failureErr(err)
	}
	return rename.Make(in), nil
}

func (a *app) rename(ctx context.Context, arg string, o renameOpts) error {
	s, err := a.openAlbum(ctx, arg, false)
	if err != nil {
		return err
	}
	root, err := s.root(o.root)
	if err != nil {
		return err
	}
	p, err := s.renamePlan(root, rename.FromTags(s.album))
	if err != nil {
		return err
	}
	if !p.Changes() && len(p.Errors) == 0 {
		fmt.Fprintf(a.stdout, "%s: up to date\n", p.From)
		return nil
	}
	return a.runReview(ctx, &reviewLoop{
		screen:    func() *review.Album { return &p.Screen },
		changes:   p.Changes,
		hasErrors: func() bool { return len(p.Errors) > 0 },
		apply: func(ctx context.Context) error {
			if err := rename.Apply(ctx, p); err != nil {
				return err
			}
			a.renamed(p)
			return nil
		},
	}, o.dryRun)
}

func (a *app) renamed(p *rename.Plan) {
	if p.From != p.To {
		fmt.Fprintf(a.stdout, "%s/ moved to %s/\n", p.From, p.To)
	}
	n := 0
	for _, m := range p.Moves {
		if !isAside(m.To) {
			n++
		}
	}
	if n > 0 {
		fmt.Fprintf(a.stdout, "%s: %s renamed\n", p.To, plural(n, "file", "files"))
	}
}

func isAside(name string) bool { return strings.HasPrefix(name, rename.AsidePrefix) }
