package cli

import (
	"context"

	"github.com/peterbourgon/ff/v4"

	"github.com/belak/turnip/internal/art"
	"github.com/belak/turnip/internal/fix"
	"github.com/belak/turnip/internal/paths"
	"github.com/belak/turnip/internal/rsgain"
)

type fixOpts struct {
	tagOpts
	root       string
	noCompress bool
}

// compressFlag adds --no-compress, for import.
func (o *fixOpts) compressFlag(flags *ff.FlagSet) {
	flags.BoolVar(&o.noCompress, 0, "no-compress", "leave the files compressed as they are, rather than with helpers.flac_args")
}

// compress is the flac arguments fix compresses with, nil for none.
func (o fixOpts) compress(s *session) []string {
	if o.noCompress {
		return nil
	}
	return s.cfg.Helpers.FLACArgs
}

func (a *app) fixCommand(parent *ff.FlagSet) *ff.Command {
	flags := ff.NewFlagSet("fix").SetParent(parent)
	var o fixLibOpts
	flags.StringVar(&o.root, 0, "root", "", "the library `root` (default paths.root)")
	flags.BoolVar(&o.dryRun, 'n', "dry-run", "show the change screen and stop; exit 3 when there are changes")
	flags.BoolVar(&o.yes, 'y', "yes", "apply without asking, on a terminal or not")
	flags.BoolVar(&o.refresh, 0, "refresh", "fetch each release again and show what MusicBrainz changed")
	flags.BoolVar(&o.full, 0, "full", "read every album, even those unchanged since the last fix")
	flags.BoolVar(&o.noCompress, 0, "no-compress", "leave the files compressed as they are, rather than with helpers.flac_args")
	flags.IntVar(&o.jobs, 0, "jobs", 0, "compress `N` files at once (default one per CPU)")
	return &ff.Command{
		Name:      "fix",
		Usage:     "turnip fix [-n] [-y] [--refresh] [--full] [--no-compress] [--jobs N] [--root R] [PATH...]",
		ShortHelp: "bring albums in the library up to date",
		LongHelp: "Brings albums up to date by running tag, art, gain, compress, and\n" +
			"rename on each, with one change screen for all of them. With no PATH\n" +
			"it covers every album under the root; each PATH is an album directory\n" +
			"or a directory of albums. An album outside the root is moved into it.\n" +
			"\n" +
			"fix uses the release an album's turnip.toml or tags name. An album\n" +
			"with none is left out; run turnip tag on it to choose one. Albums\n" +
			"unchanged since the last fix are not read again; --full reads them\n" +
			"all.",
		Flags: flags,
		Exec: func(ctx context.Context, args []string) error {
			return a.fixLibrary(ctx, args, o)
		},
	}
}

// fixPlanner plans fix for one album, again after each edit.
type fixPlanner struct {
	s    *session
	tp   *tagPlanner
	env  fix.Env
	plan *fix.Plan
}

// fixEnv is what fix reads besides the album.
func (s *session) fixEnv(root string, phase fix.Phase, compress []string) (fix.Env, error) {
	r, err := paths.New(s.cfg.Paths)
	if err != nil {
		return fix.Env{}, usageErr(err)
	}
	return fix.Env{Cache: s.cache, CoverArt: s.mb, Paths: r, Policy: art.FromConfig(s.cfg.Art), Root: root, Phase: phase, Compress: compress}, nil
}

// newFixPlanner plans fix after tp's tag plan, compressing with the flac
// arguments compress, nil for none.
func (s *session) newFixPlanner(ctx context.Context, tp *tagPlanner, root string, phase fix.Phase, compress []string) (*fixPlanner, error) {
	env, err := s.fixEnv(root, phase, compress)
	if err != nil {
		return nil, err
	}
	fp := &fixPlanner{s: s, tp: tp, env: env}
	return fp, fp.compose(ctx)
}

// compose plans rename, gain, and art from the current tag plan.
func (fp *fixPlanner) compose(ctx context.Context) error {
	in, err := fix.Load(ctx, fp.env, fp.s.album, fp.tp.plan)
	if err != nil {
		return failureErr(err)
	}
	fp.plan = fix.Make(fp.tp.plan, in)
	return nil
}

// replan plans tag from text saved in the editor, then the rest.
func (fp *fixPlanner) replan(ctx context.Context, text []byte) error {
	if err := fp.tp.replan(ctx, text); err != nil {
		return err
	}
	return fp.compose(ctx)
}

// chooseAgainFix reopens the release prompt, then plans the rest.
func (a *app) chooseAgainFix(ctx context.Context, fp *fixPlanner) error {
	if err := a.chooseAgain(ctx, fp.tp); err != nil {
		return err
	}
	return fp.compose(ctx)
}

func (a *app) fixExecutor(s *session, p *progress) *fix.Executor {
	return &fix.Executor{
		Writer: a.writer(s, p),
		Cache:  s.cache,
		RSGain: rsgain.Helper{Path: s.cfg.Helpers.RSGain},
	}
}
