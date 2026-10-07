package cli

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/peterbourgon/ff/v4"

	"github.com/belak/turnip/internal/apply"
	"github.com/belak/turnip/internal/catalog"
	"github.com/belak/turnip/internal/importer"
	"github.com/belak/turnip/internal/paths"
)

func (a *app) importCommand(parent *ff.FlagSet) *ff.Command {
	flags := ff.NewFlagSet("import").SetParent(parent)
	var m modeFlags
	m.register(flags)
	return &ff.Command{
		Name:      "import",
		Usage:     "turnip import [--dry-run | --apply] PATH...",
		ShortHelp: "catalog album directories already in the master, in place",
		LongHelp: "Finds album directories under each PATH that are not catalogued and\n" +
			"proposes each one: every file's disposition, the tag and path changes\n" +
			"that make it match house policy, and its cover and sidecars. An\n" +
			"approved album is catalogued, measured, and written in place.\n\n" +
			"PATH must be inside the master root. Without MusicBrainz (a later\n" +
			"build step) every album is imported as-is, which needs a review, so\n" +
			"--apply skips them all.",
		Flags: flags,
		Exec: func(ctx context.Context, args []string) error {
			if len(args) == 0 {
				return usageErr(errors.New("import needs at least one PATH"))
			}
			md, err := a.resolve(m)
			if err != nil {
				return err
			}
			return a.runImport(ctx, md, args)
		},
	}
}

func (a *app) runImport(ctx context.Context, md mode, args []string) error {
	s, err := a.openWriter(ctx, writerOpts{configGate: true, writesMaster: true})
	if err != nil {
		return err
	}
	defer s.Close()

	var dirs []string
	for _, arg := range args {
		abs, err := filepath.Abs(arg)
		if err == nil {
			abs, err = filepath.EvalSymlinks(abs)
		}
		if err != nil {
			return usageErr(fmt.Errorf("%s: %w", arg, err))
		}
		if info, err := os.Stat(abs); err != nil || !info.IsDir() {
			return usageErr(fmt.Errorf("%s: not a directory", arg))
		}
		if _, inside := s.master.Rel(abs); !inside && abs != s.master.Path {
			return usageErr(fmt.Errorf("%s is outside the master root; importing by copy comes with MusicBrainz support", arg))
		}
		dirs = append(dirs, abs)
	}

	albums, err := catalog.Load(ctx, s.db.Q)
	if err != nil {
		return failureErr(err)
	}
	im := &importer.Importer{Root: s.master, Policy: s.policy, Sidecars: s.cfg.Sidecars, Catalog: albums}
	ex := &apply.Executor{Root: s.master, DB: s.db}

	r := &importRun{app: a, mode: md, s: s, im: im, ex: ex, importedDirs: map[string]bool{}}
	known, others := im.Known(), im.Dirs()
	for _, dir := range dirs {
		res := im.Walk(dir)
		for _, err := range res.Errs {
			a.warn("%v", err)
			r.failed++
		}
		for _, n := range res.Nested {
			rel, _ := s.master.Rel(n)
			a.warn("audio below an album directory, not imported: %s", rel)
			r.failed++
		}
		for _, n := range res.Unsupported {
			rel, _ := s.master.Rel(n)
			a.warn("unsupported layout, not imported: %s mixes CD1/Disc 2-style directories with others", rel)
			r.failed++
		}
		for _, sa := range res.Albums {
			if ctx.Err() != nil {
				r.interrupted = true
				break
			}
			c := im.Candidate(ctx, sa, known, others)
			if c == nil {
				r.catalogued++
				continue
			}
			if err := r.album(ctx, c); err != nil {
				return err
			}
			if r.interrupted {
				break
			}
			if r.done(c) {
				// It now lives at its desired directory.
				others[paths.Fold(c.Plan.Dir)] = c.Plan.Dir
				known = im.Known()
			}
		}
	}
	if ctx.Err() != nil {
		r.interrupted = true
	}
	return r.summary()
}

// done reports whether the candidate was imported in this run.
func (r *importRun) done(c *importer.Candidate) bool {
	return r.importedDirs[c.Dir]
}

type importRun struct {
	app  *app
	mode mode
	s    *session
	im   *importer.Importer
	ex   *apply.Executor

	proposed, imported, skipped, blocked, catalogued, failed int
	interrupted                                              bool
	importedDirs                                             map[string]bool
}

func (r *importRun) album(ctx context.Context, c *importer.Candidate) error {
	a := r.app
	r.proposed++
	printCandidate(a.stdout, c)

	if c.Blocked() {
		fmt.Fprintf(a.stdout, "  skipped: blocked\n\n")
		r.blocked++
		return nil
	}
	switch r.mode {
	case dryRun:
		fmt.Fprintln(a.stdout)
		return nil
	case applyMode:
		fmt.Fprintf(a.stdout, "  skipped: no MusicBrainz release ID match; as-is albums need review: turnip import %q\n\n",
			filepath.Join(r.s.master.Path, c.Dir))
		r.skipped++
		return nil
	}

	fmt.Fprintln(a.stdout)
	answer := a.ask(c.Dir+":", []choice{{"i", "import this album"}, {"s", "skip"}}, "s")
	if answer != "i" {
		r.skipped++
		return nil
	}

	fmt.Fprintf(a.stderr, "turnip: importing %s\n", c.Dir)
	err := r.im.Import(ctx, r.s.db, r.ex, c)
	switch {
	case errors.Is(err, apply.ErrInterrupted):
		r.interrupted = true
		a.warn("%s: interrupted; run turnip reconcile to finish it", c.Dir)
		return nil
	case err != nil:
		a.warn("%s: %v", c.Dir, err)
		r.failed++
		return nil
	}
	r.imported++
	r.importedDirs[c.Dir] = true
	fmt.Fprintf(a.stdout, "imported %s\n\n", c.Dir)

	// Later candidates collide with this album's catalogued state.
	albums, err := catalog.Load(ctx, r.s.db.Q)
	if err != nil {
		return failureErr(err)
	}
	r.im.Catalog = albums
	return nil
}

func (r *importRun) summary() error {
	a := r.app
	if r.proposed == 0 && r.failed == 0 && !r.interrupted {
		fmt.Fprintf(a.stdout, "no changes (%d album(s) already catalogued)\n", r.catalogued)
		return nil
	}
	fmt.Fprintf(a.stdout, "%d album(s) proposed: %d imported, %d skipped, %d blocked; %d already catalogued; %d file operations\n",
		r.proposed, r.imported, r.skipped, r.blocked, r.catalogued, r.ex.Done)
	if r.interrupted {
		a.warn("interrupted; remaining albums were not imported")
	}
	if r.failed > 0 || r.blocked > 0 || r.interrupted || (r.skipped > 0 && r.mode == applyMode) {
		return failureErr(errPartial)
	}
	return nil
}

func printCandidate(w interface{ Write([]byte) (int, error) }, c *importer.Candidate) {
	if c.Plan == nil {
		fmt.Fprintf(w, "== %s\n", c.Dir)
		for _, b := range c.AllBlockers() {
			fmt.Fprintf(w, "  blocked   %s\n", b)
		}
		return
	}
	printPlan(w, c.Plan, true)
	fmt.Fprintf(w, "  as-is     no MusicBrainz match yet: every track is imported as an unmatched local track\n")
	switch c.CoverSource {
	case "":
		fmt.Fprintf(w, "  cover     none found (status --art lists albums without art)\n")
	case "embedded art":
	default:
		fmt.Fprintf(w, "  cover     from %s\n", c.CoverSource)
	}
	for _, s := range c.Plan.Sidecars {
		if !s.Move() {
			fmt.Fprintf(w, "  %-9s %s\n", s.Kind, s.Name)
		}
	}
	for _, l := range c.Left {
		fmt.Fprintf(w, "  left      %s: not catalogued, left in place\n", l)
	}
	for _, b := range c.Blockers {
		fmt.Fprintf(w, "  blocked   %s\n", b)
	}
}
