package cli

import (
	"context"
	"errors"
	"fmt"
	"slices"

	"github.com/peterbourgon/ff/v4"

	"github.com/belak/turnip/internal/art"
	"github.com/belak/turnip/internal/fix"
	"github.com/belak/turnip/internal/gain"
	"github.com/belak/turnip/internal/paths"
	"github.com/belak/turnip/internal/rename"
	"github.com/belak/turnip/internal/retag"
	"github.com/belak/turnip/internal/review"
)

type fixOpts struct {
	tagOpts
	root string
}

func (a *app) fixCommand(parent *ff.FlagSet) *ff.Command {
	flags := ff.NewFlagSet("fix").SetParent(parent)
	var o fixOpts
	o.flags(flags, false)
	flags.StringVar(&o.root, 0, "root", "", "the library `root` (default paths.root)")
	return &ff.Command{
		Name:      "fix",
		Usage:     "turnip fix [--release ID|URL] [--local] [--refresh] [--root R] [-n] DIR",
		ShortHelp: "run tag, art, gain, and rename on an album, with one approval",
		LongHelp: "Plans tag, rename, gain, and art together and shows one change\n" +
			"screen: the tag changes and renames, plus a line each for the cover\n" +
			"and ReplayGain. On approval it writes turnip.toml, measures\n" +
			"ReplayGain if the cache lacks it, writes each file once with its\n" +
			"text tags, pictures, and gain tags together, and renames last.",
		Flags: flags,
		Exec: func(ctx context.Context, args []string) error {
			if len(args) != 1 {
				return usageErr(errors.New("fix needs one DIR"))
			}
			return a.fix(ctx, args[0], o)
		},
	}
}

// fixPlanner plans fix for one album, again after each edit.
type fixPlanner struct {
	a    *app
	s    *session
	tp   *tagPlanner
	root string
	gin  gain.Input
	plan *fix.Plan
	// copy plans an import from its source, before the copy.
	copy bool
}

// compose plans rename, gain, and art from the current tag plan.
func (fp *fixPlanner) compose(ctx context.Context) error {
	s, t := fp.s, fp.tp.plan
	r, err := paths.New(s.cfg.Paths)
	if err != nil {
		return usageErr(err)
	}
	rin := fix.RenameInput(s.album, t)
	rin.Root, rin.Paths, rin.Copy = fp.root, r, fp.copy
	if rin.Facts, err = rename.Gather(rename.Needs(rin)); err != nil {
		return failureErr(err)
	}
	rp := rename.Make(rin)
	// turnip.toml names the files as they will be after the rename.
	if names := fix.Names(rp); !slices.Equal(names, fp.tp.in.Names) {
		if err := fp.tp.remake(names); err != nil {
			return failureErr(err)
		}
		t = fp.tp.plan
	}
	fp.gin = fix.GainInput(s.album, t)
	if fp.gin.Measured, err = gain.Load(s.cache, gain.Needs(fp.gin)); err != nil {
		return failureErr(err)
	}
	ain, err := fp.a.artInput(ctx, s, fix.ArtInput(s.album, t))
	if err != nil {
		return err
	}
	fp.plan = fix.Compose(t, rp, gain.Make(fp.gin), art.Make(ain))
	return nil
}

func (a *app) fix(ctx context.Context, arg string, o fixOpts) error {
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
	tp, ok, err := a.newTagPlanner(ctx, s, req, o.refresh)
	if err != nil || !ok {
		return err
	}
	fp := &fixPlanner{a: a, s: s, tp: tp, root: root}
	if err := fp.compose(ctx); err != nil {
		return err
	}
	return a.reviewFix(ctx, fp, o.dryRun)
}

// reviewFix shows a fix plan and applies it once approved.
func (a *app) reviewFix(ctx context.Context, fp *fixPlanner, dryRun bool) error {
	if !fp.plan.Changes() && len(fp.plan.Errors) == 0 {
		if !dryRun {
			if err := fp.tp.executor().WriteCache(fp.tp.plan); err != nil {
				return failureErr(err)
			}
		}
		fmt.Fprintf(a.stdout, "%s: up to date\n", fp.plan.Tag.Dir)
		return nil
	}
	return a.runReview(ctx, &reviewLoop{
		screen:    func() *review.Album { return &fp.plan.Screen },
		changes:   func() bool { return fp.plan.Changes() },
		hasErrors: func() bool { return len(fp.plan.Errors) > 0 },
		proposed:  func() []byte { return fp.tp.plan.Proposed },
		replan: func(ctx context.Context, text []byte) error {
			if err := fp.tp.replan(ctx, text); err != nil {
				return err
			}
			return fp.compose(ctx)
		},
		apply: func(ctx context.Context) error {
			ex := fp.executor()
			p, err := ex.Apply(ctx, fp.plan, fp.gin)
			if err != nil {
				return err
			}
			a.applied(p.Tag.Dir, p.Tag.Intent != nil, ex.Tag.Backup, ex.Writer.Done)
			a.renamed(p.Rename)
			return nil
		},
	}, dryRun)
}

func (fp *fixPlanner) executor() *fix.Executor {
	w := &retag.Writer{FLAC: fp.s.flac}
	te := fp.tp.executor()
	te.Writer = w
	return &fix.Executor{Tag: te, Gain: fp.s.gainExecutor(w), Writer: w}
}
