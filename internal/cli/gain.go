package cli

import (
	"context"
	"errors"
	"fmt"

	"github.com/peterbourgon/ff/v4"

	"github.com/belak/turnip/internal/gain"
	"github.com/belak/turnip/internal/review"
	"github.com/belak/turnip/internal/rsgain"
)

func (a *app) gainCommand(parent *ff.FlagSet) *ff.Command {
	flags := ff.NewFlagSet("gain").SetParent(parent)
	var dryRun bool
	flags.BoolVar(&dryRun, 'n', "dry-run", "show the change screen and stop; exit 3 when there are changes")
	return &ff.Command{
		Name:      "gain",
		Usage:     "turnip gain [-n] DIR",
		ShortHelp: "measure ReplayGain with rsgain and write the REPLAYGAIN_* tags",
		LongHelp: "With gain = \"album\" in turnip.toml (the default), measures the\n" +
			"album and writes track and album gain; with gain = \"track\", each\n" +
			"file alone, and album tags are removed. Measurements are cached by\n" +
			"audio identity, so an album is measured again only when its audio\n" +
			"changes.",
		Flags: flags,
		Exec: func(ctx context.Context, args []string) error {
			if len(args) != 1 {
				return usageErr(errors.New("gain needs one DIR"))
			}
			return a.gain(ctx, args[0], dryRun)
		},
	}
}

func (a *app) gain(ctx context.Context, arg string, dryRun bool) error {
	s, err := a.open(ctx, arg)
	if err != nil {
		return err
	}
	in := gain.Input{Album: s.album}
	if s.cur != nil {
		in.Mode = s.cur.Gain
	}
	if in, err = gain.Load(s.cache, in); err != nil {
		return failureErr(err)
	}
	p := gain.Make(in)
	return a.runReview(ctx, &reviewLoop{
		plan: func() (*review.Album, bool) { return &p.Screen, p.Changes() },
		apply: func(ctx context.Context) error {
			var n int
			err := a.withProgress(func(pr *progress) (err error) {
				ex := &gain.Executor{Cache: s.cache, RSGain: rsgain.Helper{Path: s.cfg.Helpers.RSGain}, Writer: a.writer(s, pr)}
				n, err = ex.Apply(ctx, p)
				return err
			})
			if err != nil {
				return err
			}
			fmt.Fprintf(a.stdout, "%s: %s written\n", p.Dir, plural(n, "file", "files"))
			return nil
		},
	}, dryRun)
}
