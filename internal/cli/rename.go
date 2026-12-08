package cli

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/peterbourgon/ff/v4"

	"github.com/belak/turnip/internal/marker"
	"github.com/belak/turnip/internal/paths"
	"github.com/belak/turnip/internal/rename"
	"github.com/belak/turnip/internal/review"
)

type renameOpts struct {
	root string
	approval
}

func (a *app) renameCommand(parent *ff.FlagSet) *ff.Command {
	flags := ff.NewFlagSet("rename").SetParent(parent)
	var o renameOpts
	flags.StringVar(&o.root, 0, "root", "", "use `ROOT` as the library root (default paths.root)")
	o.approvalFlags(flags)
	return &ff.Command{
		Name:      "rename",
		Usage:     "turnip rename [FLAGS] DIR",
		ShortHelp: "move an album and its files to their template paths",
		LongHelp: "Moves the album to its path under the root and renames its files, as\n" +
			"paths.album renders them from the tags as they are now, with the\n" +
			"path values in turnip.toml over them. Other files move with the\n" +
			"directory. Nothing is overwritten: any conflict stops the rename\n" +
			"before anything moves.",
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
func (s *session) root(flag string) (string, error) { return libraryRoot(flag, s.cfg.Paths.Root) }

// libraryRoot resolves --root, else paths.root, and checks that it is
// marked as the library.
func libraryRoot(flag, configured string) (string, error) {
	root, err := rootDir(flag, configured)
	if err != nil {
		return "", err
	}
	if err := marker.Check(root, marker.Library, marker.LibraryContent); err != nil {
		if errors.Is(err, marker.ErrMissing) {
			return "", failureErr(fmt.Errorf("no %s in %s; is it mounted? (turnip init --library marks a new library)", marker.Library, root))
		}
		return "", failureErr(err)
	}
	return root, nil
}

// rootDir resolves --root, else paths.root: an existing directory,
// absolute and free of symlinks.
func rootDir(flag, configured string) (string, error) {
	path := flag
	if path == "" {
		path = configured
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

func (a *app) rename(ctx context.Context, arg string, o renameOpts) error {
	s, err := a.open(ctx, arg)
	if err != nil {
		return err
	}
	root, err := s.root(o.root)
	if err != nil {
		return err
	}
	r, err := paths.New(s.cfg.Paths)
	if err != nil {
		return usageErr(err)
	}
	in, err := rename.Load(rename.Input{
		Album: s.album, Values: rename.FromTags(s.album), Overrides: s.cur.PathLayers(len(s.album.Files)),
		Root: root, Paths: r,
	})
	if err != nil {
		return failureErr(err)
	}
	p := rename.Make(in)
	return a.runReview(ctx, &reviewLoop{
		plan: func() (*review.Album, bool) { return &p.Screen, p.Changes() },
		apply: func(ctx context.Context) error {
			err := a.withProgress(func(pr *progress) error {
				return rename.Executor{Progress: pr}.Apply(ctx, p)
			})
			if err != nil {
				return err
			}
			a.renamed(p)
			return nil
		},
	}, o.approval)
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
