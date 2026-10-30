package cli

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"os/exec"
	"slices"
	"strings"
	"text/tabwriter"

	"github.com/peterbourgon/ff/v4"

	"github.com/belak/turnip/internal/catalog"
	"github.com/belak/turnip/internal/config"
	"github.com/belak/turnip/internal/helper"
	"github.com/belak/turnip/internal/mirror"
)

func (a *app) mirrorCommand(parent *ff.FlagSet) *ff.Command {
	flags := ff.NewFlagSet("mirror").SetParent(parent)
	dryRun := flags.Bool('n', "dry-run", "show the summary and stop")
	return &ff.Command{
		Name:      "mirror",
		Usage:     "turnip mirror [-n] [NAME]",
		ShortHelp: "list mirrors, or bring one up to date",
		LongHelp: "With no NAME, lists each [mirrors.NAME] and how far behind it is.\n\n" +
			"With NAME, brings that mirror in line with the library: tags come\n" +
			"from the database, audio and the cover from the master. Each track\n" +
			"gets the cheapest operation: encode (or, with format = \"flac\",\n" +
			"copy) when its audio or encoder settings changed, retag when only\n" +
			"tags or art did, move when only its path did, delete when it left\n" +
			"the library or the include/exclude filter. Paths follow the\n" +
			"library's template. ReplayGain is measured on the mirror's files.\n" +
			"The mirror root is managed whole: any other file in it is deleted.\n\n" +
			"The summary waits for [a] apply, [v] show every file, or [q] quit,\n" +
			"so mirror NAME needs a terminal; -n shows the summary only. An\n" +
			"interrupted run resumes where it stopped.",
		Flags: flags,
		Exec: func(ctx context.Context, args []string) error {
			switch len(args) {
			case 0:
				return a.listMirrors(ctx)
			case 1:
				return a.mirror(ctx, args[0], *dryRun)
			default:
				return usageErr(errors.New("mirror takes at most one NAME"))
			}
		},
	}
}

// mirrorPlanner opens the named mirror and plans it.
func (a *app) planMirror(ctx context.Context, s *session, name string, albums []*catalog.Album) (*mirror.Planner, *mirror.Plan, error) {
	c, ok := s.cfg.Mirrors[name]
	if !ok {
		return nil, nil, usageErr(fmt.Errorf("no mirror %q in the config", name))
	}
	m, err := mirror.FromConfig(name, c, s.cfg.Art.JPEGQuality, s.cfg.Analysis.ReplayGain)
	if err != nil {
		return nil, nil, usageErr(err)
	}
	versions := helper.NewVersions(ctx)
	pl := &mirror.Planner{
		Mirror: m, Master: s.master, Renderer: s.renderer,
		Versions: func(h string) string {
			v, _ := versions.Get(h)
			return v
		},
	}
	rows, err := s.db.Q.ListMirrorFiles(ctx, name)
	if err != nil {
		return nil, nil, failureErr(err)
	}
	gains, err := s.db.Q.ListMirrorGain(ctx, name)
	if err != nil {
		return nil, nil, failureErr(err)
	}
	plan, err := pl.Plan(albums, rows, gains)
	if err != nil {
		return nil, nil, failureErr(err)
	}
	return pl, plan, nil
}

func (a *app) listMirrors(ctx context.Context) error {
	s, err := a.openSession(ctx, true)
	if err != nil {
		return err
	}
	defer s.Close()
	if len(s.cfg.Mirrors) == 0 {
		fmt.Fprintln(a.stdout, "no mirrors configured; add a [mirrors.NAME] table")
		return nil
	}
	albums, err := catalog.Load(ctx, s.db.Q)
	if err != nil {
		return failureErr(err)
	}
	w := tabwriter.NewWriter(a.stdout, 0, 0, 2, ' ', 0)
	for _, name := range slices.Sorted(maps.Keys(s.cfg.Mirrors)) {
		_, plan, err := a.planMirror(ctx, s, name, albums)
		if err != nil {
			return err
		}
		fmt.Fprintf(w, "%s\t%s\t%s\n", name, s.cfg.Mirrors[name].Root, plan.Count().Behind())
	}
	return w.Flush()
}

func (a *app) mirror(ctx context.Context, name string, dryRun bool) error {
	if !dryRun && !a.tty {
		return usageErr(errors.New("not a terminal; mirror shows its changes for approval (-n previews)"))
	}
	s, err := a.openSession(ctx, dryRun)
	if err != nil {
		return err
	}
	defer s.Close()
	albums, err := catalog.Load(ctx, s.db.Q)
	if err != nil {
		return failureErr(err)
	}
	pl, plan, err := a.planMirror(ctx, s, name, albums)
	if err != nil {
		return err
	}
	if !dryRun {
		if err := pl.Mirror.Root.ClearStaging(); err != nil {
			return failureErr(err)
		}
	}

	counts := plan.Count()
	all := false
	for {
		var b strings.Builder
		plan.Render(&b, pl.Mirror, all)
		fmt.Fprint(a.stdout, b.String()+"\n")
		if dryRun || counts.UpToDate() {
			return a.leftOut(counts)
		}
		key := a.ask([]choice{{"a", "apply"}, {"v", "show every file"}, {"q", "quit"}})
		if key == "v" {
			all = !all
			continue
		}
		if ctx.Err() != nil {
			return failureErr(mirror.ErrInterrupted)
		}
		if key != "a" {
			return nil
		}
		break
	}
	if err := a.mirrorHelpers(pl.Mirror, counts); err != nil {
		return err
	}

	ex := &mirror.Executor{Planner: pl, DB: s.db}
	failed := 0
	for _, d := range plan.Deletes {
		if ctx.Err() != nil {
			break
		}
		if err := ex.Delete(context.WithoutCancel(ctx), d); err != nil {
			failed++
			a.warn("%v", err)
		}
	}
	for _, p := range plan.Albums {
		if ctx.Err() != nil {
			break
		}
		if p.Skip != "" || len(p.Errs) > 0 || !p.HasWork() {
			continue
		}
		if err := ex.Apply(ctx, p); err != nil {
			failed++
			a.warn("%s: %v", p.Album.Path, err)
			if errors.Is(err, mirror.ErrInterrupted) {
				break
			}
		}
	}
	fmt.Fprintf(a.stdout, "%s: %s done\n", name, plural(ex.Done, "file operation", "file operations"))
	if ctx.Err() != nil {
		return failureErr(mirror.ErrInterrupted)
	}
	if failed > 0 {
		return failureErr(errPartial)
	}
	return a.leftOut(counts)
}

// leftOut fails when albums could not be mirrored for an error.
func (a *app) leftOut(c mirror.Counts) error {
	if c.Failed > 0 {
		return failureErr(errPartial)
	}
	return nil
}

// mirrorHelpers checks that the helpers the run needs are on PATH.
func (a *app) mirrorHelpers(m mirror.Mirror, c mirror.Counts) error {
	var need []string
	if c.Encode > 0 {
		need = append(need, "flac")
		if m.Format == config.FormatMP3 {
			need = append(need, "lame")
		}
	}
	if c.Measure > 0 {
		need = append(need, "rsgain")
	}
	for _, h := range need {
		if _, err := exec.LookPath(h); err != nil {
			return usageErr(fmt.Errorf("%s is needed and not on PATH; see turnip doctor", h))
		}
	}
	return nil
}
