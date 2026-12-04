package cli

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/peterbourgon/ff/v4"

	"github.com/belak/turnip/internal/fsafe"
	"github.com/belak/turnip/internal/importer"
	"github.com/belak/turnip/internal/inspect"
	"github.com/belak/turnip/internal/intent"
	"github.com/belak/turnip/internal/review"
)

type importOpts struct {
	fixOpts
	move bool
}

func (a *app) importCommand(parent *ff.FlagSet) *ff.Command {
	flags := ff.NewFlagSet("import").SetParent(parent)
	var o importOpts
	o.flags(flags, true)
	flags.StringVar(&o.root, 0, "root", "", "the library `root` (default paths.root)")
	flags.BoolVar(&o.move, 0, "move", "remove the source's copied files once the import is done")
	return &ff.Command{
		Name:      "import",
		Usage:     "turnip import [--release ID] [--local] [--keep FIELDS] [--move] [--root R] [-n] SRC",
		ShortHelp: "copy an album into the root and fix the copy",
		LongHelp: "Plans fix on SRC, which is only read, and shows the change screen.\n" +
			"On approval SRC is copied through verified copies into a staging\n" +
			"directory under the root ([sidecars] filters the non-audio files;\n" +
			"turnip.toml and the cover file always travel), planned again from\n" +
			"the copy, fixed there, and moved to its template path. --move then\n" +
			"removes what was copied from SRC. An album already at its target is\n" +
			"finished in place.",
		Flags: flags,
		Exec: func(ctx context.Context, args []string) error {
			if len(args) != 1 {
				return usageErr(errors.New("import needs one SRC"))
			}
			return a.importAlbum(ctx, args[0], o)
		},
	}
}

func (a *app) importAlbum(ctx context.Context, arg string, o importOpts) error {
	req, err := o.request()
	if err != nil {
		return err
	}
	s, err := a.open(ctx, arg)
	if err != nil {
		return err
	}
	root, err := s.root(o.root)
	if err != nil {
		return err
	}
	src := s.album.Dir
	if importer.Under(root, src) {
		return usageErr(fmt.Errorf("%s is already under the root %s; run turnip fix", src, root))
	}
	staging := importer.Staging(root, src)

	tp, ok, err := a.newTagPlanner(ctx, s, req, o.refresh)
	if err != nil || !ok {
		return err
	}
	fp := &fixPlanner{a: a, s: s, tp: tp, root: root, copy: true}
	if err := fp.compose(ctx); err != nil {
		return err
	}

	target := fp.plan.Rename.Target
	if exists, err := fsafe.Exists(target); err != nil {
		return failureErr(err)
	} else if exists && target != src {
		return a.alreadyImported(ctx, s, target, o)
	}

	copied, left := importer.Select(s.album, s.cfg.Sidecars)
	staged, applied := false, false
	loop := &reviewLoop{
		screen:    func() *review.Album { return &fp.plan.Screen },
		changes:   func() bool { return true },
		hasErrors: func() bool { return len(fp.plan.Errors) > 0 },
		proposed:  func() []byte { return fp.tp.plan.Proposed },
		replan: func(ctx context.Context, text []byte) error {
			if err := fp.tp.replan(ctx, text); err != nil {
				return err
			}
			return fp.compose(ctx)
		},
	}
	loop.apply = func(ctx context.Context) error {
		if !staged {
			if err := importer.Copy(ctx, src, staging, copied, s.album, s.flac); err != nil {
				return err
			}
			staged = true
			onCopy, err := a.planCopy(ctx, fp, staging)
			if err != nil {
				return err
			}
			if !importer.Same(fp.plan, onCopy.plan) {
				fmt.Fprintln(a.stderr, "the copy plans differently from the source; nothing is applied yet, review it again")
				fp = onCopy
				return errShowAgain
			}
			fp = onCopy
		}
		ex := fp.executor()
		p, err := ex.Apply(ctx, fp.plan, fp.gin)
		if err != nil {
			return err
		}
		applied = true
		fmt.Fprintf(a.stdout, "%s: imported to %s/\n", src, p.Rename.To)
		return a.moveSource(src, copied, left, o.move)
	}
	err = a.runReview(ctx, loop, o.dryRun)
	// Quit after the copy was staged: nothing was applied, so the copy
	// goes too.
	if err == nil && staged && !applied {
		if rmErr := importer.RemoveStaging(root, staging); rmErr != nil {
			return failureErr(rmErr)
		}
	}
	return err
}

// planCopy plans fix again on the staged copy, as the source's plan was
// made: the same target, release, and turnip.toml text.
func (a *app) planCopy(ctx context.Context, fp *fixPlanner, staging string) (*fixPlanner, error) {
	s := *fp.s
	if err := s.read(ctx, staging, true); err != nil {
		return nil, err
	}
	tp := &tagPlanner{s: &s, in: fp.tp.in}
	tp.in.Album, tp.in.Disk, tp.in.Cur = s.album, s.cur, s.cur
	if src := fp.tp.in; src.Cur != src.Disk {
		// Edited in the editor: plan from the same text, matched to the
		// copy's files.
		cur, err := intent.Parse(src.Cur.Text, intent.Files(s.album), s.cfg.Tags.Fields)
		if err != nil {
			return nil, failureErr(err)
		}
		tp.in.Cur = cur
	}
	if err := tp.make(ctx, fp.tp.plan.Target); err != nil {
		return nil, failureErr(err)
	}
	onCopy := &fixPlanner{a: a, s: &s, tp: tp, root: fp.root}
	if err := onCopy.compose(ctx); err != nil {
		return nil, err
	}
	return onCopy, nil
}

// alreadyImported finishes an import whose album is already at its
// target: fix runs there, then --move.
func (a *app) alreadyImported(ctx context.Context, s *session, target string, o importOpts) error {
	t, err := inspect.Read(ctx, target, inspect.Options{FLAC: s.flac})
	if err != nil {
		return failureErr(err)
	}
	if !importer.Imported(t, s.album) {
		return failureErr(fmt.Errorf("%s/ already exists and holds other audio than %s/", target, s.album.Dir))
	}
	fmt.Fprintf(a.stdout, "%s: already imported to %s/; finishing there\n", s.album.Dir, target)
	fo := o.fixOpts
	fo.keep = ""
	if err := a.fix(ctx, target, fo); err != nil {
		return err
	}
	if o.dryRun {
		return nil
	}
	copied, left := importer.Select(s.album, s.cfg.Sidecars)
	return a.moveSource(s.album.Dir, copied, left, o.move)
}

func (a *app) moveSource(src string, copied, left []string, move bool) error {
	if !move {
		return nil
	}
	if err := importer.RemoveSource(src, copied); err != nil {
		return fmt.Errorf("remove the source: %w", err)
	}
	fmt.Fprintf(a.stdout, "%s: copied files removed\n", src)
	if len(left) > 0 {
		fmt.Fprintf(a.stdout, "%s: left in place, not imported: %s\n", src, strings.Join(left, ", "))
	}
	return nil
}
