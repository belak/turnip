package cli

import (
	"context"
	"errors"
	"fmt"

	"github.com/peterbourgon/ff/v4"

	"github.com/belak/turnip/internal/art"
	"github.com/belak/turnip/internal/retag"
	"github.com/belak/turnip/internal/review"
	"github.com/belak/turnip/internal/tag"
)

func (a *app) artCommand(parent *ff.FlagSet) *ff.Command {
	flags := ff.NewFlagSet("art").SetParent(parent)
	var refresh, dryRun bool
	flags.BoolVar(&refresh, 0, "refresh", "choose the cover again even though a cover file exists")
	flags.BoolVar(&dryRun, 'n', "dry-run", "show the change screen and stop; exit 3 when there are changes")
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
			return a.art(ctx, args[0], refresh, dryRun)
		},
	}
}

// artInput reads what an art plan needs into in, which names the album,
// mode, and release; the Cover Art Archive is asked only when the plan
// needs it.
func (a *app) artInput(ctx context.Context, s *session, in art.Input) (art.Input, error) {
	in.Policy = art.FromConfig(s.cfg.Art)
	release, refresh := in.Release, in.Refresh
	var err error
	if in.Covers, in.Named, err = art.ReadLocal(s.album, in.Policy); err != nil {
		return in, failureErr(err)
	}
	if art.NeedsRemote(in) {
		remote := art.Remote{Cache: s.cache, Source: s.mb}
		if in.Remote, err = remote.Front(ctx, release, refresh); err != nil {
			a.warn("Cover Art Archive: %v; choosing from the local images", err)
		}
	}
	return in, nil
}

// albumRelease is the release art uses: turnip.toml's, else the one every
// file's tags name.
func (s *session) albumRelease() string {
	if s.cur != nil {
		return s.cur.Release
	}
	return tag.TagRelease(s.album)
}

func (a *app) art(ctx context.Context, arg string, refresh, dryRun bool) error {
	s, err := a.open(ctx, arg)
	if err != nil {
		return err
	}
	in := art.Input{Album: s.album, Release: s.albumRelease(), Refresh: refresh}
	if s.cur != nil {
		in.Mode = s.cur.Art
	}
	in, err = a.artInput(ctx, s, in)
	if err != nil {
		return err
	}
	p := art.Make(in)
	if !p.Changes() && len(p.Errors) == 0 {
		fmt.Fprintf(a.stdout, "%s: up to date\n", p.Dir)
		return nil
	}
	return a.runReview(ctx, &reviewLoop{
		screen:    func() *review.Album { return &p.Screen },
		changes:   p.Changes,
		hasErrors: func() bool { return len(p.Errors) > 0 },
		apply: func(ctx context.Context) error {
			w := &retag.Writer{FLAC: s.flac}
			if err := art.Apply(ctx, p, w); err != nil {
				return err
			}
			if p.Cover != nil {
				fmt.Fprintf(a.stdout, "%s: %s written\n", p.Dir, p.Cover.Name)
			}
			fmt.Fprintf(a.stdout, "%s: %s written\n", p.Dir, plural(w.Done, "file", "files"))
			return nil
		},
	}, dryRun)
}
