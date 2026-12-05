package cli

import (
	"context"
	"errors"
	"fmt"

	"github.com/peterbourgon/ff/v4"
	"github.com/peterbourgon/ff/v4/ffval"

	"github.com/belak/turnip/internal/compress"
	"github.com/belak/turnip/internal/review"
)

type compressOpts struct {
	approval
	jobs int
}

func (a *app) compressCommand(parent *ff.FlagSet) *ff.Command {
	flags := ff.NewFlagSet("compress").SetParent(parent)
	var o compressOpts
	o.approvalFlags(flags)
	describedFlag(flags, ff.FlagConfig{LongName: "jobs", Placeholder: "N", Value: ffval.NewValue(&o.jobs), Usage: "encode N files at once (default one per CPU)"})
	return &ff.Command{
		Name:      "compress",
		Usage:     "turnip compress [FLAGS] DIR",
		ShortHelp: "encode an album's FLAC files again, smaller",
		LongHelp: "Encodes each FLAC file again with helpers.flac_args (default -8) and\n" +
			"keeps the result only if it is smaller and holds the same audio, tags,\n" +
			"and pictures. The result is cached by the audio, so a file is encoded\n" +
			"again only when its audio or its size changes, never for a retag.",
		Flags: flags,
		Exec: func(ctx context.Context, args []string) error {
			if len(args) != 1 {
				return usageErr(errors.New("compress needs one DIR"))
			}
			return a.compress(ctx, args[0], o)
		},
	}
}

func (a *app) compress(ctx context.Context, arg string, o compressOpts) error {
	s, err := a.openAlbum(ctx, arg)
	if err != nil {
		return err
	}
	in, err := compress.Load(s.cache, compress.Input{Album: s.album, Args: s.cfg.Helpers.FLACArgs})
	if err != nil {
		return failureErr(err)
	}
	p := compress.Make(in)
	return a.runReview(ctx, &reviewLoop{
		plan: func() (*review.Album, bool) { return &p.Screen, p.Changes() },
		apply: func(ctx context.Context) error {
			var res compress.Result
			err := a.withProgress(func(pr *progress) (err error) {
				ex := &compress.Executor{FLAC: s.flac, Cache: s.cache, Progress: pr, Jobs: o.jobs}
				res, err = ex.Apply(ctx, p)
				return err
			})
			fmt.Fprintf(a.stdout, "%s: %s checked, %d replaced, %s smaller\n",
				p.Dir, plural(res.Checked, "file", "files"), res.Replaced, compress.Bytes(res.Saved))
			return err
		},
	}, o.approval)
}
