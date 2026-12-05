package cli

import (
	"context"

	"github.com/peterbourgon/ff/v4"

	"github.com/belak/turnip/internal/art"
	"github.com/belak/turnip/internal/fix"
	"github.com/belak/turnip/internal/paths"
	"github.com/belak/turnip/internal/review"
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
		ShortHelp: "bring albums up to date: tag, art, gain, compress, and rename, with one approval",
		LongHelp: "Fixes every album under the root, or under the PATHs: each PATH is an\n" +
			"album directory, or a directory whose albums are all fixed. An album\n" +
			"outside the root is moved into it.\n\n" +
			"Each album is planned as tag, rename, gain, art, and compress\n" +
			"together, against the release its turnip.toml or tags name; an album\n" +
			"with none is left out, for turnip tag to choose one. One screen lists\n" +
			"every album with changes, and v shows each album's own. On approval\n" +
			"each album is planned again and, if its plan is the one shown,\n" +
			"applied: turnip.toml, ReplayGain measured if the cache lacks it, each\n" +
			"file written once with its text tags, pictures, and gain tags,\n" +
			"compression with helpers.flac_args unless --no-compress, and the\n" +
			"renames last.\n\n" +
			"An album whose files have the same size, mtime, ctime, and inode as\n" +
			"when fix last left it is not read again; --full reads every album.",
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

// fixAlbum is fix on one album, with tag's release prompt and editor, as
// import finishes an album already at its target.
func (a *app) fixAlbum(ctx context.Context, arg string, o fixOpts) error {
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
	tp, err := a.newTagPlanner(ctx, s, req, o.refresh)
	if err != nil {
		return err
	}
	fp, err := s.newFixPlanner(ctx, tp, root, fix.Standalone, o.compress(s))
	if err != nil {
		return err
	}
	return a.runReview(ctx, &reviewLoop{
		plan:      func() (*review.Album, bool) { return &fp.plan.Screen, fp.plan.Changes() },
		proposed:  func() []byte { return fp.tp.plan.Proposed },
		replan:    fp.replan,
		choose:    func(ctx context.Context) error { return a.chooseAgainFix(ctx, fp) },
		canChoose: tp.canChoose,
		apply: func(ctx context.Context) error {
			var n int
			err := a.withProgress(func(p *progress) (err error) {
				n, err = a.fixExecutor(s, p).Apply(ctx, fp.plan)
				return err
			})
			if err != nil {
				return err
			}
			a.applied(fp.plan.Tag.Dir, fp.plan.Tag.Intent != nil, n)
			a.renamed(fp.plan.Rename)
			return nil
		},
	}, o.dryRun)
}

func (a *app) fixExecutor(s *session, p *progress) *fix.Executor {
	return &fix.Executor{
		Writer: a.writer(s, p),
		Cache:  s.cache,
		RSGain: rsgain.Helper{Path: s.cfg.Helpers.RSGain},
	}
}
