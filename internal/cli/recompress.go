package cli

import (
	"context"
	"errors"
	"fmt"

	"github.com/peterbourgon/ff/v4"

	"github.com/belak/turnip/internal/recompress"
	"github.com/belak/turnip/internal/review"
)

type recompressOpts struct {
	dryRun, yes bool
	jobs        int
}

func (a *app) recompressCommand(parent *ff.FlagSet) *ff.Command {
	flags := ff.NewFlagSet("recompress").SetParent(parent)
	var o recompressOpts
	flags.BoolVar(&o.dryRun, 'n', "dry-run", "show the change screen and stop; exit 3 when there are changes")
	flags.BoolVar(&o.yes, 'y', "yes", "apply without asking, on a terminal or not")
	flags.IntVar(&o.jobs, 0, "jobs", 0, "encode `N` files at once (default one per CPU)")
	return &ff.Command{
		Name:      "recompress",
		Usage:     "turnip recompress [-n] [-y] [--jobs N] DIR",
		ShortHelp: "encode an album's FLAC files again with helpers.flac_args",
		LongHelp: "Encodes each file again with flac and helpers.flac_args (default\n" +
			"-8), verifies the copy has the same audio, tags, and pictures, and\n" +
			"keeps it only if its audio is smaller. FLAC does not record how it\n" +
			"was compressed, so the size each file settles on is cached by its\n" +
			"audio: a file is encoded again only when its audio, or its audio's\n" +
			"size, changes. A retag never costs an encode. -y applies without\n" +
			"asking, for a loop over the library.",
		Flags: flags,
		Exec: func(ctx context.Context, args []string) error {
			if len(args) != 1 {
				return usageErr(errors.New("recompress needs one DIR"))
			}
			return a.recompress(ctx, args[0], o)
		},
	}
}

func (a *app) recompress(ctx context.Context, arg string, o recompressOpts) error {
	s, err := a.openAlbum(ctx, arg)
	if err != nil {
		return err
	}
	in, err := recompress.Load(s.cache, recompress.Input{Album: s.album, Args: s.cfg.Helpers.FLACArgs})
	if err != nil {
		return failureErr(err)
	}
	p := recompress.Make(in)
	return a.runReview(ctx, &reviewLoop{
		plan:    func() (*review.Album, bool) { return &p.Screen, p.Changes() },
		yes:     o.yes,
		yesFlag: true,
		apply: func(ctx context.Context) error {
			var res recompress.Result
			err := a.withProgress(func(pr *progress) (err error) {
				ex := &recompress.Executor{FLAC: s.flac, Cache: s.cache, Progress: pr, Jobs: o.jobs}
				res, err = ex.Apply(ctx, p)
				return err
			})
			fmt.Fprintf(a.stdout, "%s: %s checked, %d replaced, %s smaller\n",
				p.Dir, plural(res.Checked, "file", "files"), res.Replaced, recompress.Bytes(res.Saved))
			return err
		},
	}, o.dryRun)
}
