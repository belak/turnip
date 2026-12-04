package cli

import (
	"context"
	"errors"
	"fmt"

	"github.com/peterbourgon/ff/v4"

	"github.com/belak/turnip/internal/art"
	"github.com/belak/turnip/internal/review"
	"github.com/belak/turnip/internal/tag"
)

func (a *app) artCommand(parent *ff.FlagSet) *ff.Command {
	flags := ff.NewFlagSet("art").SetParent(parent)
	var o artOpts
	flags.BoolVar(&o.refresh, 0, "refresh", "choose the cover again even though a cover file exists")
	flags.BoolVar(&o.dryRun, 'n', "dry-run", "show the change screen and stop; exit 3 when there are changes")
	return &ff.Command{
		Name:      "art",
		Usage:     "turnip art [--refresh] [-n] DIR",
		ShortHelp: "choose the cover file and embed it in the album's files",
		LongHelp: "cover.jpg or cover.png in the album directory is the cover. It is\n" +
			"embedded in every file as a baseline JPEG of at most art.embed_max on\n" +
			"a side, replacing every other picture. With no cover file, the\n" +
			"largest of the art.cover_names images, the files' embedded fronts,\n" +
			"and the Cover Art Archive's front becomes cover.jpg or cover.png.\n" +
			"With art = \"track\" in turnip.toml, each file keeps its own front.",
		Flags: flags,
		Exec: func(ctx context.Context, args []string) error {
			if len(args) != 1 {
				return usageErr(errors.New("art needs one DIR"))
			}
			return a.art(ctx, args[0], o)
		},
	}
}

// albumRelease is the release art uses: turnip.toml's, else the one every
// file's tags name.
func (s *session) albumRelease() string {
	if s.cur != nil {
		return s.cur.Release
	}
	return tag.ReleaseInTags(s.album)
}

type artOpts struct {
	refresh bool
	dryRun  bool
}

func (a *app) art(ctx context.Context, arg string, o artOpts) error {
	s, err := a.open(ctx, arg)
	if err != nil {
		return err
	}
	in := art.Input{Album: s.album, Policy: art.FromConfig(s.cfg.Art), Release: s.albumRelease(), Refresh: o.refresh}
	if s.cur != nil {
		in.Mode = s.cur.Art
	}
	if in, err = art.Load(ctx, s.cache, s.mb, in); err != nil {
		return failureErr(err)
	}
	p := art.Make(in)
	return a.runReview(ctx, &reviewLoop{
		plan: func() (*review.Album, bool) { return &p.Screen, p.Changes() },
		apply: func(ctx context.Context) error {
			var n int
			err := a.withProgress(func(pr *progress) (err error) {
				n, err = (&art.Executor{Writer: a.writer(s, pr)}).Apply(ctx, p)
				return err
			})
			if err != nil {
				return err
			}
			if p.Cover != nil {
				fmt.Fprintf(a.stdout, "%s: %s written\n", p.Dir, p.Cover.Name)
			}
			fmt.Fprintf(a.stdout, "%s: %s written\n", p.Dir, plural(n, "file", "files"))
			return nil
		},
	}, o.dryRun)
}
