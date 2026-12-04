package cli

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/peterbourgon/ff/v4"

	"github.com/belak/turnip/internal/importer"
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
	fp, err := s.newFixPlanner(ctx, tp, root, true)
	if err != nil {
		return err
	}

	target := fp.plan.Rename.Target
	if already, err := importer.Existing(ctx, target, s.album, s.flac); err != nil {
		return failureErr(err)
	} else if already {
		return a.alreadyImported(ctx, s, target, o)
	}

	copied, left := importer.Select(s.album, s.cfg.Sidecars)
	staged, applied := false, false
	// The closures read fp, which becomes the copy's planner once staged.
	loop := &reviewLoop{
		plan: func() (*review.Album, bool) {
			screen := importer.Screen(fp.plan.Screen, src, fp.s.album, copied, left, o.move)
			return &screen, true
		},
		proposed: func() []byte { return fp.tp.plan.Proposed },
		replan:   func(ctx context.Context, text []byte) error { return fp.replan(ctx, text) },
	}
	loop.apply = func(ctx context.Context) error {
		if !staged {
			if err := importer.Copy(ctx, src, staging, copied, s.album, s.flac, a.progress); err != nil {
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
		if err := a.fixExecutor(fp.s).Apply(ctx, fp.plan); err != nil {
			return err
		}
		applied = true
		fmt.Fprintf(a.stdout, "%s: imported to %s/\n", src, fp.plan.Rename.To)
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

// planCopy plans fix again on the staged copy, as fp was planned on the
// source.
func (a *app) planCopy(ctx context.Context, fp *fixPlanner, staging string) (*fixPlanner, error) {
	s := *fp.s
	if err := s.read(ctx, staging, true); err != nil {
		return nil, err
	}
	env := fp.env
	env.Copy = false
	in, plan, err := importer.PlanCopy(ctx, env, s.album, s.cur, fp.tp.in)
	if err != nil {
		return nil, failureErr(err)
	}
	return &fixPlanner{s: &s, tp: &tagPlanner{s: &s, in: in, plan: plan.Tag}, env: env, plan: plan}, nil
}

// alreadyImported finishes an import whose album is already at its
// target: fix runs there, then --move.
func (a *app) alreadyImported(ctx context.Context, s *session, target string, o importOpts) error {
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
