package cli

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/peterbourgon/ff/v4"

	"github.com/belak/turnip/internal/catalog"
	"github.com/belak/turnip/internal/fix"
	"github.com/belak/turnip/internal/importer"
	"github.com/belak/turnip/internal/review"
)

func (a *app) fixCommand(parent *ff.FlagSet) *ff.Command {
	flags := ff.NewFlagSet("fix").SetParent(parent)
	dryRun := flags.Bool('n', "dry-run", "show the change screen and stop")
	var refresh refreshFlag
	flags.Value(0, "refresh", &refresh, "refetch releases older than musicbrainz.refresh_after first (--refresh=all: every release)")
	return &ff.Command{
		Name:      "fix",
		Usage:     "turnip fix [-n] [--refresh[=all]] [PATH ...]",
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
			"waits for [a] apply, [e] edit (as turnip edit), [q] quit, or [v]\n" +
			"show all, so fix needs a terminal; -n shows the screens and changes\n" +
			"nothing.\n\n" +
			"--refresh first refetches each selected album's release, one request\n" +
			"a second, skipping releases fetched within musicbrainz.refresh_after;\n" +
			"--refresh=all refetches every one. The change screen then shows what\n" +
			"MusicBrainz changed. Overrides stay. The new release data and values\n" +
			"are recorded only when the album is applied.",
		Flags: flags,
		Exec: func(ctx context.Context, args []string) error {
			return a.fix(ctx, args, *dryRun, refresh)
		},
	}
}

// refreshFlag is --refresh: off, stale releases only, or all.
type refreshFlag string

const (
	refreshStale = "stale"
	refreshAll   = "all"
)

func (f *refreshFlag) String() string { return string(*f) }

// IsBoolFlag lets --refresh stand alone.
func (f *refreshFlag) IsBoolFlag() bool { return true }

func (f *refreshFlag) Set(s string) error {
	switch s {
	case "true":
		*f = refreshStale
	case "false":
		*f = ""
	case refreshAll:
		*f = refreshAll
	default:
		return errors.New(`want --refresh or --refresh=all`)
	}
	return nil
}

// due reports whether an album's release is refetched.
func (f refreshFlag) due(al *catalog.Album, after time.Duration) bool {
	if f == "" || al.Local() {
		return false
	}
	if f == refreshAll {
		return true
	}
	fetched, err := time.Parse(time.RFC3339Nano, al.FetchedAt)
	return err != nil || time.Since(fetched) >= after
}

func (a *app) fix(ctx context.Context, args []string, dryRun bool, refresh refreshFlag) error {
	if !dryRun && !a.tty {
		return usageErr(errors.New("not a terminal; fix shows each change for approval (-n previews)"))
	}
	s, err := a.openSession(ctx, dryRun)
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
	w := a.newWriters(s, all)
	pl, ex := w.pl, w.ex

	var fixed, unchanged, failed int
	quit := false
	for _, al := range selected {
		if ctx.Err() != nil {
			break
		}
		target := al
		var ed *importer.Edit
		if refresh.due(al, time.Duration(s.cfg.MB.RefreshAfter)) {
			if ed, err = w.im.Refresh(ctx, al); err != nil {
				failed++
				a.warn("%s: refresh: %v", al.Path, err)
				continue
			}
			if ed.Changed {
				target = ed.Album
			} else if !dryRun {
				// Nothing changed upstream: keep the new data, so the next
				// refresh skips it.
				if err := w.im.Record(ctx, ed); err != nil {
					return failureErr(err)
				}
				ed = nil
			}
		}
		p := pl.Plan(ctx, target)
		if len(p.Errs) > 0 {
			failed++
			for _, e := range p.Errs {
				a.warn("%s: %s", al.Path, e)
			}
			continue
		}
		if !p.HasWork() && (ed == nil || !ed.Changed) {
			unchanged++
			continue
		}
		if dryRun {
			a.screen(p.Review(), false)
			continue
		}
		switch a.approve(p.Review(), []choice{{"a", "apply"}, {"e", "edit"}, {"q", "quit"}}) {
		case "q", "":
			quit = true
		case "e":
			n, q, err := a.editLibrary(ctx, w, []*catalog.Album{al})
			if err != nil {
				failed++
				a.warn("%s: %v", al.Path, err)
			}
			fixed += n
			quit = q
		case "a":
			if ed != nil && ed.Changed {
				if err := w.im.Record(ctx, ed); err != nil {
					return failureErr(err)
				}
			}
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

func plural(n int, one, many string) string {
	if n == 1 {
		return "1 " + one
	}
	return fmt.Sprintf("%d %s", n, many)
}
