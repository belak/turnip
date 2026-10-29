package cli

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/peterbourgon/ff/v4"

	"github.com/belak/turnip/internal/art"
	"github.com/belak/turnip/internal/catalog"
	"github.com/belak/turnip/internal/fix"
	"github.com/belak/turnip/internal/paths"
	"github.com/belak/turnip/internal/review"
)

func (a *app) fixCommand(parent *ff.FlagSet) *ff.Command {
	flags := ff.NewFlagSet("fix").SetParent(parent)
	dryRun := flags.Bool('n', "dry-run", "show the change screen and stop")
	return &ff.Command{
		Name:      "fix",
		Usage:     "turnip fix [-n] [PATH ...]",
		ShortHelp: "make master files match the library",
		LongHelp: "Makes each selected album's files match the database: tags are\n" +
			"written exactly as the library has them, with every other tag\n" +
			"removed; files and the album directory are renamed to the path\n" +
			"template; the front cover is embedded from cover.jpg or cover.png;\n" +
			"and ReplayGain is measured for tracks without it. Other files in the\n" +
			"album directory move with it. An album whose files are gone is\n" +
			"shown as missing, and applying drops it from the library.\n\n" +
			"A PATH is an album directory or any file in it; no PATH means the\n" +
			"whole library. Each album with changes shows the change screen and\n" +
			"waits for approval, so fix needs a terminal; -n shows the screens\n" +
			"and changes nothing.",
		Flags: flags,
		Exec: func(ctx context.Context, args []string) error {
			return a.fix(ctx, args, *dryRun)
		},
	}
}

func (a *app) fix(ctx context.Context, args []string, dryRun bool) error {
	if !dryRun && !a.tty {
		return usageErr(errors.New("not a terminal; fix shows each change for approval (-n previews)"))
	}
	s, err := a.openWriter(ctx)
	if err != nil {
		return err
	}
	defer s.Close()

	all, err := catalog.Load(ctx, s.db.Q)
	if err != nil {
		return failureErr(err)
	}
	selected, err := s.selectAlbums(all, args)
	if err != nil {
		return err
	}
	others := map[string]int64{}
	for _, al := range all {
		others[paths.Fold(al.Path)] = al.ID
	}
	pl := &fix.Planner{
		Root: s.master, Renderer: s.renderer, Art: art.FromConfig(s.cfg.Art),
		ReplayGain: s.cfg.Analysis.ReplayGain, Others: others,
	}
	ex := &fix.Executor{Root: s.master, DB: s.db}

	var fixed, unchanged, failed int
	quit := false
	for _, al := range selected {
		if ctx.Err() != nil {
			break
		}
		p := pl.Plan(ctx, al)
		if len(p.Errs) > 0 {
			failed++
			for _, e := range p.Errs {
				a.warn("%s: %s", al.Path, e)
			}
			continue
		}
		if !p.HasWork() {
			unchanged++
			continue
		}
		if dryRun {
			a.screen(p.Review(), false)
			continue
		}
		switch a.approve(p.Review()) {
		case "q", "":
			quit = true
		case "a":
			if err := ex.Apply(ctx, p); err != nil {
				failed++
				a.warn("%s: %v", al.Path, err)
				if errors.Is(err, fix.ErrInterrupted) {
					quit = true
				}
				continue
			}
			fixed++
		}
		if quit {
			break
		}
	}

	if !dryRun && !quit && ctx.Err() == nil {
		if _, err := s.db.Q.DeleteUnusedReleases(context.WithoutCancel(ctx)); err != nil {
			return failureErr(err)
		}
	}
	parts := []string{plural(unchanged, "album unchanged", "albums unchanged")}
	if !dryRun {
		parts = append([]string{plural(fixed, "album fixed", "albums fixed")}, parts...)
	}
	if failed > 0 {
		parts = append(parts, plural(failed, "album with errors", "albums with errors"))
	}
	fmt.Fprintln(a.stdout, strings.Join(parts, ", "))
	if failed > 0 {
		return failureErr(errPartial)
	}
	if ctx.Err() != nil {
		return failureErr(fix.ErrInterrupted)
	}
	return nil
}

// screen prints one album's change screen.
func (a *app) screen(ra *review.Album, all bool) {
	var b strings.Builder
	review.Render(&b, ra, review.Options{All: all, Color: a.color})
	fmt.Fprint(a.stdout, b.String()+"\n")
}

// approve shows the change screen and asks what to do: "a" to apply, "q"
// or "" to stop. v shows every field and asks again.
func (a *app) approve(ra *review.Album) string {
	all := false
	for {
		a.screen(ra, all)
		key := a.ask([]choice{{"a", "apply"}, {"q", "quit"}, {"v", "show all"}})
		if key != "v" {
			return key
		}
		all = !all
	}
}

func plural(n int, one, many string) string {
	if n == 1 {
		return "1 " + one
	}
	return fmt.Sprintf("%d %s", n, many)
}
